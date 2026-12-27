package api

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"golang.org/x/sync/singleflight"

	"github.com/robertherbaugh/kudurru/internal/audit"
	"github.com/robertherbaugh/kudurru/internal/license"
	"github.com/robertherbaugh/kudurru/internal/store"
)

// KeyLicense is the 402 of a write the license does not cover.
const KeyLicense = "license_required"

// KeyLicenseSourceLocked is the 409 of PUT /license on a node that reads its key
// from a source that wins over the key file in its data directory.
const KeyLicenseSourceLocked = "license_source_locked"

// LicenseSource is the node's license (*license.Manager).
type LicenseSource interface {
	Status() license.Status
	CheckNodes(n int) error
	CheckPolicyCreate(defaultNamespace, namespace, name string, n int) error
}

// LicenseInstaller stores the license key of this node (PUT /license,
// dev-docs/device-agent.md 8.1).
//
// InstallLicenseKey checks key exactly as `kudurru license verify` does
// (license.Manager.Evaluate) and refuses a key that does not verify, is not valid
// yet or is expired past its grace period. It then writes <node.dataDir>/license.key
// with mode 0600 through a temporary file and a rename, and makes the license
// manager read its sources again, so that no restart is needed. The result is the
// status that the node has afterwards. Other nodes are not changed: every node of a
// SQLite cluster has a key of its own.
//
// Its errors are *Error: 400 invalid for a refused key; 409 license_source_locked
// (LicenseSourceLocked) when a source of higher priority is in use; 501
// (LicenseNoKeyFile) when the node has no writable data directory of its own. No
// error, log line or audit event contains the key or a part of it. The route writes
// the audit event.
type LicenseInstaller interface {
	InstallLicenseKey(ctx context.Context, key string) (license.Status, error)
}

// LicenseSourceLocked is the 409 of PUT /license; source is the name of the source
// in use (license.Source.Name), which never contains the key.
func LicenseSourceLocked(source string) *Error {
	return newError(http.StatusConflict, KeyLicenseSourceLocked, "this node reads its license key from "+source+", which wins over a key stored here",
		"change the key there, or remove it there and start the node again")
}

// LicenseNoKeyFile is the 501 of PUT /license on a node that cannot keep a key.
func LicenseNoKeyFile() *Error {
	return newError(http.StatusNotImplemented, KeyNotImplemented, "this node cannot store a license key",
		"set KUDURRU_LICENSE_KEY or KUDURRU_LICENSE_KEY_FILE on every node; the Helm chart reads it from the Secret that license.existingSecret names")
}

// LicenseKeyRequest is PUT /license.
type LicenseKeyRequest struct {
	Key string `json:"key" writeOnly:"true" doc:"The license key as text. No answer, log line or audit event contains it."`
}

// licenseAudit is what the audit event of PUT /license says about the key.
type licenseAudit struct {
	ID        string     `json:"id"`
	Plan      string     `json:"plan"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
}

// LicenseInfo is GET /license: the effective license of this node and how
// many nodes and devices the cluster has against its limits.
type LicenseInfo struct {
	license.Status
	// NodesInUse is how many nodes the cluster has now.
	NodesInUse int `json:"nodesInUse"`
	// DefaultNamespace is the namespace of the server's seeded defaults: the
	// one Policy there may be without a key is "default" in it. It is
	// "default" in Docker and the release namespace in Kubernetes.
	DefaultNamespace string `json:"defaultNamespace" doc:"Namespace of the seeded defaults; without a key the only Policy that can be created is default in it."`
	// OverLimit is true while the cluster is larger than the license
	// allows; configuration writes through the API answer 402 meanwhile.
	// DNS service is never affected.
	OverLimit bool `json:"overLimit"`
	// DevicesInUse is how many managed devices count against Status.Devices: the
	// active and the disabled ones.
	DevicesInUse int `json:"devicesInUse"`
	// DevicesOverLimit is true while more devices are enrolled than the license
	// covers. They all keep working and no write is refused for it; only
	// another device cannot be enrolled.
	DevicesOverLimit bool `json:"devicesOverLimit"`
	Took
}

type licenseOutput struct{ Body *LicenseInfo }

type licenseKeyInput struct{ Body LicenseKeyRequest }

// maxLicenseKeyBytes bounds the body of PUT /license; a key has about 500 bytes.
const maxLicenseKeyBytes = 16 << 10

func (s *Server) registerLicense() {
	register(s, operation(http.MethodGet, "/license", "getLicense", "License state, node limit and licensed features of this node", "cluster"),
		perm{resource: "settings", verb: "read"}, s.getLicense)
	put := operation(http.MethodPut, "/license", "putLicense", "Store a license key on this node and use it at once", "cluster")
	put.Description = "Checks the key, writes it to license.key in the node's data directory and applies it without a restart. Every node of a SQLite cluster keeps its own key: repeat the request on each. Answers 409 license_source_locked when the node takes its key from a flag or the environment, and 501 where the node keeps no files of its own. The key appears in no answer, log or audit event."
	put.MaxBodyBytes = maxLicenseKeyBytes
	addErrorResponses(&put, http.StatusNotImplemented)
	p := perm{resource: "settings", verb: "write"}
	s.declare(&put, p)
	put.Middlewares = append(put.Middlewares, s.licenseFileMW)
	huma.Register(s.api, put, s.putLicense)
}

// licenseFileMW answers 501 before the body is read on a node that cannot keep a
// key: without an installer, and with file-managed nodes, whose key is distributed
// like their other files.
func (s *Server) licenseFileMW(ctx huma.Context, next func(huma.Context)) {
	if s.opts.LicenseInstaller == nil || s.staticMode() {
		s.writeHumaError(ctx, LicenseNoKeyFile())
		return
	}
	next(ctx)
}

func (s *Server) putLicense(ctx context.Context, in *licenseKeyInput) (*licenseOutput, error) {
	key := strings.TrimSpace(in.Body.Key)
	if key == "" {
		return nil, errInvalid("key: a license key is required")
	}
	st, err := s.opts.LicenseInstaller.InstallLicenseKey(ctx, key)
	res := audit.Resource{Kind: "License", Name: st.ID}
	if err != nil {
		s.recordAction(ctx, "license.install", audit.Resource{Kind: "License"}, err, nil, nil)
		return nil, err
	}
	s.recordAction(ctx, "license.install", res, nil, nil, licenseAudit{ID: st.ID, Plan: string(st.Plan), ExpiresAt: st.ExpiresAt})
	return s.getLicense(ctx, nil)
}

func (s *Server) getLicense(ctx context.Context, _ *struct{}) (*licenseOutput, error) {
	var st license.Status
	if s.opts.License != nil {
		st = s.opts.License.Status()
	} else {
		st = license.Unrestricted().Status()
	}
	n, devices := s.nodeCount(ctx), 0
	if s.opts.DevicesInUse != nil {
		devices = s.opts.DevicesInUse()
	}
	return &licenseOutput{Body: &LicenseInfo{
		Status: st, NodesInUse: n, DefaultNamespace: s.opts.DefaultNamespace, OverLimit: n > st.Nodes,
		DevicesInUse: devices, DevicesOverLimit: devices > st.Devices,
	}}, nil
}

// nodeCountTTL is how long the node count is reused by the license gate, and
// nodeFailTTL how long a failed lookup is remembered (the gate fails open
// meanwhile, without asking membership again).
const (
	nodeCountTTL = 10 * time.Second
	nodeFailTTL  = 5 * time.Second
	// nodeLookupTimeout bounds the one shared membership lookup.
	nodeLookupTimeout = 3 * time.Second
)

type nodeCounter struct {
	mu     sync.Mutex
	at     time.Time
	n      int
	have   bool
	failed bool
	// group collapses concurrent lookups into one membership call.
	group singleflight.Group
}

// requireFeature answers 402 license_required when f is not licensed. A
// server without Options.License does not gate.
func (s *Server) requireFeature(f license.Feature, what string) error {
	if s.opts.License == nil || s.opts.License.Status().Allows(f) {
		return nil
	}
	return newError(http.StatusPaymentRequired, KeyLicense, what+" needs a license key",
		"add a license key (a free personal key covers 3 nodes; see https://kudurru.io/license); DNS keeps working meanwhile")
}

// nodeCount returns the number of cluster nodes, 0 when membership fails
// (the gate fails open: a membership outage never blocks an operator). The
// answer is cached, a failure for a few seconds, and concurrent callers share
// one membership call that no caller's cancellation can cut short, so a slow
// or dead membership source costs each write nothing beyond that one call. The
// lock is never held across the call.
func (s *Server) nodeCount(ctx context.Context) int {
	c := &s.nodes
	c.mu.Lock()
	ttl := nodeCountTTL
	if c.failed {
		ttl = nodeFailTTL
	}
	if c.have && s.opts.Now().Sub(c.at) < ttl {
		n := c.n
		c.mu.Unlock()
		return n
	}
	c.mu.Unlock()

	v, _, _ := c.group.Do("peers", func() (any, error) {
		lookup, cancel := context.WithTimeout(context.WithoutCancel(ctx), nodeLookupTimeout)
		defer cancel()
		peers, err := s.opts.Membership.Peers(lookup)
		n := len(peers)
		if err != nil {
			n = 0
		}
		c.mu.Lock()
		c.n, c.at, c.have, c.failed = n, s.opts.Now(), true, err != nil
		c.mu.Unlock()
		return n, nil
	})
	n, _ := v.(int)
	return n
}

// licenseExempt are the write routes that stay open when the cluster is
// over its node limit: signing in, asking a question, and the operational
// controls (pause blocking, flush the cache, act on a logged query, block an
// abusive client at the edge).
var licenseExempt = []string{"/auth/", "/dns/query", "/dns/blocking", "/cache/flush", "/queries/", "/edge/blocks"}

// licenseExemptExact are single operations that stay open as well, by method and
// exact path; "*" stands for one path segment (dev-docs/device-agent.md 10.3). A
// cluster over its node limit is also what a lapsed key looks like, and its
// administrator must still be able to cut off a stolen laptop and to store a new
// key. PATCH /devices/{id}, POST /devices/batch and POST /devices/tokens check the
// node limit themselves for everything but that (api.Devices). Approving a device is
// not exempt.
var licenseExemptExact = []string{
	"PUT /license",
	"DELETE /devices/*",
	"DELETE /devices/own/*",
	"DELETE /devices/tokens/*",
	"PATCH /devices/*",
	"POST /devices/batch",
	"POST /devices/tokens",
}

// licenseMW answers 402 to configuration writes while the cluster is larger
// than the license allows. It only narrows the management plane: reads, the
// login, the operational controls and, above all, DNS answering are never
// blocked. It does nothing without Options.License.
func (s *Server) licenseMW(next http.Handler) http.Handler {
	if s.opts.License == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		rel, ok := strings.CutPrefix(r.URL.Path, BasePath)
		escaped, _ := strings.CutPrefix(r.URL.EscapedPath(), BasePath)
		if !ok || exempt(r.Method, rel, escaped) {
			next.ServeHTTP(w, r)
			return
		}
		if err := s.opts.License.CheckNodes(s.nodeCount(r.Context())); err != nil {
			writeError(w, r, newError(http.StatusPaymentRequired, KeyLicense, err.Error(),
				"remove nodes, or add a license key (a free personal key covers 3 nodes; see https://kudurru.io/license); DNS keeps working meanwhile"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// checkPolicyLimit refuses to create a Policy the license does not allow.
// Without a valid key only the default policy exists: the API creates no
// Policy but "default" in the server's default namespace (the one the bootstrap
// seeds: default/default in Docker, <release namespace>/default in
// Kubernetes), and that only
// while no Policy exists, so deleting it lets it be made again and nothing
// else. Every Policy in the store counts, whoever made it. Existing policies
// are never touched: a lapsed key only stops new ones.
//
// The limit is best effort, by design: it guards the management plane (the
// API of this process; writeObject serializes the check with the create so two
// concurrent creates cannot both pass) and never the data path. Policies made
// another way are not stopped by it (they count once they exist): through
// kubectl or GitOps in the kube driver, in object files, by the bootstrap, or
// through another replica's API at the same moment. LICENSING.md says so.
func (s *Server) checkPolicyLimit(ctx context.Context, namespace, name string) error {
	if s.opts.License == nil || s.opts.License.Status().PolicyLimit == 0 {
		return nil
	}
	n := 0
	for cont := ""; ; {
		page, err := s.opts.Store.List(ctx, store.Kind("Policy"), store.ListOptions{Limit: 500, Continue: cont})
		if err != nil {
			return storeError(err)
		}
		n += len(page.Items)
		if cont = page.Continue; cont == "" {
			break
		}
	}
	if err := s.opts.License.CheckPolicyCreate(s.opts.DefaultNamespace, namespace, name, n); err != nil {
		return newError(http.StatusPaymentRequired, KeyLicense, err.Error(),
			"without a valid license key only the default policy ("+s.opts.DefaultNamespace+"/"+license.CommunityPolicyName+") exists: change it instead, or add a license key (a free personal key lifts the limit; see https://kudurru.io/license); existing policies keep working")
	}
	return nil
}

// exempt reports whether a write stays open over the node limit. rel is the path below
// BasePath and escaped the same as the client sent it. The single operations compare with
// the escaped path, on which the mux chooses the route: a %2F must not make one operation
// look like another. None of their parameters ever needs an escape.
func exempt(method, rel, escaped string) bool {
	for _, p := range licenseExempt {
		if strings.HasPrefix(rel, p) {
			return true
		}
	}
	return slices.ContainsFunc(licenseExemptExact, func(p string) bool {
		m, pattern, _ := strings.Cut(p, " ")
		if m != method {
			return false
		}
		prefix, parameter := strings.CutSuffix(pattern, "*")
		if !parameter {
			return escaped == pattern
		}
		last, ok := strings.CutPrefix(escaped, prefix)
		return ok && last != "" && !strings.ContainsAny(last, "/%")
	})
}
