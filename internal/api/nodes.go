package api

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/robertherbaugh/kudurru/internal/central"
	"github.com/robertherbaugh/kudurru/internal/cluster/internalapi"
	"github.com/robertherbaugh/kudurru/internal/policy"
	"github.com/robertherbaugh/kudurru/internal/zonecache"
)

// NodeInfo is one node of GET /nodes.
type NodeInfo struct {
	Name    string `json:"name"`
	Address string `json:"address,omitempty"`
	Self    bool   `json:"self"`
	Leader  bool   `json:"leader"`
	// Ready is nil when the node's readiness is unknown.
	Ready    *bool    `json:"ready,omitempty"`
	Unready  []string `json:"unready,omitempty"`
	Version  string   `json:"version,omitempty"`
	State    string   `json:"state,omitempty" doc:"zonecache state: unsynced, fromSnapshot, live."`
	Snapshot string   `json:"snapshotAge,omitempty" doc:"Age of the served local.db snapshot (fromSnapshot only)."`
	Error    string   `json:"error,omitempty" doc:"Error fetching this node's status; readiness is unknown."`
}

type nodesOutput struct{ Body *List[NodeInfo] }

type nodeNameInput struct {
	Name string `path:"name"`
}

// NodeHealth is GET /nodes/{name}/health: the /healthz document of the
// node.
type NodeHealth struct {
	Node   string         `json:"node"`
	Ready  bool           `json:"ready"`
	Health map[string]any `json:"health"`
	Took
}

type nodeHealthOutput struct{ Body *NodeHealth }

// ClusterInfo is GET /cluster.
type ClusterInfo struct {
	ClusterID string `json:"clusterID,omitempty"`
	Driver    string `json:"driver"`
	Epoch     uint64 `json:"epoch"`
	Leader    string `json:"leader,omitempty"`
	Nodes     int    `json:"nodes"`
	// ReadOnly is true in the ha-static shape: objects are file-managed on
	// every node and the API refuses object writes (503 read_only).
	ReadOnly bool `json:"readOnly"`
	// Role is this node's replication role on the SQLite driver. A fenced or
	// conflicted node closes its API and is never read here.
	Role string `json:"role,omitempty" doc:"Replication role of this node on the SQLite driver: standalone, primary or follower. Absent on other drivers."`
	// Primary names the member that holds write authority.
	Primary string `json:"primary,omitempty" doc:"Name of the node that holds write authority (SQLite driver)."`
	// PrimaryRequired is true on an enrolled follower: a mutation that is in
	// neither list below answers 503 primary_required (D368).
	PrimaryRequired bool `json:"primaryRequired" doc:"True on an enrolled SQLite follower: every mutating operation that is in neither forwardedOperations nor localOperations answers 503 primary_required."`
	// ForwardedOperations and LocalOperations are operationIds, set only
	// while PrimaryRequired is true.
	ForwardedOperations []string `json:"forwardedOperations,omitempty" doc:"operationIds that this follower sends to its primary. Set only while primaryRequired is true."`
	LocalOperations     []string `json:"localOperations,omitempty" doc:"operationIds that this follower runs itself, on its own node-local state or by its own role. Set only while primaryRequired is true."`
	Node                string   `json:"node"`
	Took
}

type clusterOutput struct{ Body *ClusterInfo }

// EdgeInfo is GET /edge: live supervisor readiness, backends and VIP states.
type EdgeInfo struct {
	Observation *VIPObservationSnapshot `json:"observation,omitempty"`
	Edge        EdgeComponent           `json:"edge"`
	VIP         EdgeComponent           `json:"vip"`
	Backends    []EdgeBackend           `json:"backends" nullable:"false"`
	VIPs        []EdgeVIP               `json:"vips" nullable:"false"`
	Supervisors []EdgeSupervisorStatus  `json:"supervisors" nullable:"false"`
	Node        string                  `json:"node"`
	Took
}

// EdgeComponent is the state of the dnsdist or keepalived supervisor.
type EdgeComponent struct {
	Enabled bool   `json:"enabled"`
	State   string `json:"state,omitempty"`
	Message string `json:"message,omitempty"`
}

// EdgeBackend is one dnsdist backend.
type EdgeBackend struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	Up      bool   `json:"up"`
	Node    string `json:"node,omitempty"`
}

type edgeOutput struct{ Body *EdgeInfo }

// DiagnosisMessage is one entry of GET /info/messages: a configuration or
// runtime problem the UI badges (§10 item 8).
type DiagnosisMessage struct {
	Severity string `json:"severity" enum:"error,warning,info"`
	// Source names the producer: objects, policy, blocklists, zonecache,
	// health.
	Source  string `json:"source"`
	Reason  string `json:"reason"`
	Object  string `json:"object,omitempty"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
	Node    string `json:"node"`
}

type messagesOutput struct{ Body *List[DiagnosisMessage] }

func (s *Server) registerNodes() {
	s.registerClusterEnrollment()
	s.registerVIPEvents()
	s.registerEdgeBlocks()
	cl := perm{resource: "cluster", verb: "read"}
	register(s, operation(http.MethodGet, "/nodes", "listNodes", "Nodes of the cluster", "cluster"), cl, s.listNodes)
	register(s, operation(http.MethodGet, "/nodes/{name}/health", "nodeHealth", "Readiness detail of one node", "cluster"), cl, s.nodeHealth)
	register(s, operation(http.MethodGet, "/cluster", "getCluster", "Store, leader and shape", "cluster"), cl, s.getCluster)
	register(s, operation(http.MethodGet, "/edge", "getEdge", "dnsdist backends and VIP owners", "cluster"), perm{resource: "edge", verb: "read"}, s.getEdge)
	register(s, operation(http.MethodGet, "/info/messages", "infoMessages", "Diagnosis messages (objects, policies, lists, readiness)", "cluster"),
		perm{resource: "settings", verb: "read"}, s.infoMessages)
}

// zoneState names the zonecache state.
func (s *Server) zoneState() (string, string) {
	if s.opts.Cache == nil {
		return "", ""
	}
	return s.opts.Cache.State().String(), s.opts.Cache.Snapshot().SnapshotAge(s.opts.Now())
}

func (s *Server) listNodes(ctx context.Context, _ *struct{}) (*nodesOutput, error) {
	peers, err := s.opts.Membership.Peers(ctx)
	if err != nil {
		return nil, errUnavailable("membership: %v", err)
	}
	leader, _ := s.opts.Membership.Leader(ctx)
	items := make([]NodeInfo, len(peers))
	var wg sync.WaitGroup
	for i, p := range peers {
		n := NodeInfo{Name: p.Name, Address: p.Address, Self: p.Self || p.Name == s.opts.NodeName, Leader: leader.Name == p.Name && leader.Name != ""}
		if n.Self {
			ready, unready := s.ready()
			n.Ready, n.Unready = &ready, unready
			n.Version = s.opts.Version.Version
			n.State, n.Snapshot = s.zoneState()
		}
		items[i] = n
		if !n.Self && s.opts.InternalClient != nil {
			wg.Add(1)
			go func() {
				defer wg.Done()
				peerCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
				defer cancel()
				status, err := s.opts.InternalClient.Status(peerCtx, p.Address)
				if err != nil {
					items[i].Error = peerStatusError(err)
					s.log.WarnContext(ctx, "peer status unavailable", "node", p.Name, "address", p.Address, "error", err)
					return
				}
				if status.Node != p.Name {
					items[i].Error = "peer status: node identity mismatch"
					return
				}
				items[i].Ready, items[i].Unready = status.Ready, status.Unready
				items[i].Version, items[i].State, items[i].Snapshot = status.Version, status.State, status.Snapshot
			}()
		}
	}
	wg.Wait()
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return &nodesOutput{Body: newList(items, "")}, nil
}

func peerStatusError(err error) string {
	var netErr net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &netErr) && netErr.Timeout():
		return "peer status: timeout"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "peer status: connection refused"
	default:
		return "peer status: unavailable"
	}
}

func (s *Server) ready() (bool, []string) {
	if s.opts.Health == nil {
		return true, nil
	}
	return s.opts.Health.Ready()
}

func (s *Server) nodeHealth(ctx context.Context, in *nodeNameInput) (*nodeHealthOutput, error) {
	if in.Name == s.opts.NodeName {
		var handler http.Handler
		if s.opts.Health != nil {
			handler = s.opts.Health.Handler()
		}
		out, err := internalapi.LocalHealth(ctx, s.opts.NodeName, handler)
		if err != nil {
			return nil, errUnavailable("node health: unavailable")
		}
		return &nodeHealthOutput{Body: &NodeHealth{Node: out.Node, Ready: out.Ready, Health: out.Health}}, nil
	}
	peerCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	peers, err := s.opts.Membership.Peers(peerCtx)
	if err != nil {
		return nil, errUnavailable("node health: membership unavailable")
	}
	for _, p := range peers {
		if p.Name != in.Name {
			continue
		}
		if p.Self {
			return nil, errUnavailable("peer health: unavailable")
		}
		if s.opts.InternalClient == nil || p.Address == "" {
			// A deployment limit: this node has no internal credentials, or
			// the peer announces no internal address.
			return nil, newError(http.StatusServiceUnavailable, KeyUnavailable, "peer health: unavailable",
				peerTransportHint+"; or read GET "+BasePath+"/nodes/{name}/health on that node itself")
		}
		out, err := s.opts.InternalClient.Health(peerCtx, p.Address, p.Name)
		if err != nil {
			return nil, newError(http.StatusServiceUnavailable, KeyUnavailable, peerHealthError(err), peerHealthHint)
		}
		return &nodeHealthOutput{Body: &NodeHealth{Node: out.Node, Ready: out.Ready, Health: out.Health}}, nil
	}
	return nil, errNotFound("node " + in.Name)
}

// peerHealthHint explains a peer health read that reached the peer's
// address and failed: the peer is down, slow, refuses this node's internal
// credential, or runs a version without the health route.
const peerHealthHint = "check that the peer is running, reachable on its internal address, shares this node's internal credentials and runs the same kudurru version; or read GET " + BasePath + "/nodes/{name}/health on that node itself"

func peerHealthError(err error) string {
	var netErr net.Error
	switch {
	case errors.Is(err, context.Canceled):
		return "peer health: canceled"
	case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &netErr) && netErr.Timeout():
		return "peer health: timeout"
	case errors.Is(err, internalapi.ErrHealthUnsupported):
		return "peer health: unsupported"
	case errors.Is(err, internalapi.ErrHealthInvalid), errors.Is(err, internalapi.ErrHealthTooLarge), errors.Is(err, internalapi.ErrHealthIdentity):
		return "peer health: invalid response"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "peer health: connection refused"
	default:
		return "peer health: unavailable"
	}
}

func (s *Server) getCluster(ctx context.Context, _ *struct{}) (*clusterOutput, error) {
	info := s.opts.Store.Info()
	out := &ClusterInfo{ClusterID: info.ClusterID, Driver: info.Driver, Epoch: info.Epoch, Leader: info.Leader, Node: s.opts.NodeName, Nodes: 1}
	if l, err := s.opts.Membership.Leader(ctx); err == nil && l.Name != "" {
		out.Leader = l.Name
	}
	if peers, err := s.opts.Membership.Peers(ctx); err == nil {
		out.Nodes = len(peers)
	}
	out.ReadOnly = s.staticMode()
	out.Role, out.Primary = info.Role, info.Leader
	if info.Role == "" {
		out.Primary = ""
	}
	// The request's own source decides what its mutations would answer, so
	// the capability names exactly that source.
	if role := s.clusterRole(ctx); role.Follower {
		out.Role, out.Primary, out.PrimaryRequired = "follower", role.Primary, true
		if role.Primary != "" {
			out.Leader = role.Primary
		}
		out.ForwardedOperations = s.followerOperationIDs(FollowerForwarded)
		out.LocalOperations = s.followerOperationIDs(FollowerLocal)
	}
	return &clusterOutput{Body: out}, nil
}

func (s *Server) infoMessages(ctx context.Context, _ *struct{}) (*messagesOutput, error) {
	if s.opts.InfoMessageReads != nil || s.opts.ObjectReads != nil || s.opts.ZoneReads != nil || s.opts.CanonicalSettings != nil {
		return s.capturedInfoMessages(ctx)
	}
	var out []DiagnosisMessage
	add := func(m DiagnosisMessage) {
		m.Node = s.opts.NodeName
		out = append(out, m)
	}
	if s.opts.Objects != nil {
		for _, d := range s.opts.Objects.Diagnoses() {
			src := d.Source
			if d.Document > 0 {
				src = d.String()
				src = src[:strings.Index(src, ":")]
			}
			add(DiagnosisMessage{Severity: string(d.Severity), Source: "objects", Reason: string(d.Reason), Object: d.Object,
				Message: src + ": " + d.Message, Hint: d.Hint})
		}
	}
	if s.opts.Policy != nil {
		if ix := s.opts.Policy.Index(); ix != nil {
			for _, d := range ix.Diagnoses() {
				sev := "warning"
				if d.Reason == policy.ReasonDisabled {
					sev = "info" // a reference to an object switched off on purpose
				}
				add(DiagnosisMessage{Severity: sev, Source: "policy", Reason: d.Reason, Object: d.Kind + "/" + d.Object, Message: d.Message})
			}
		}
	}
	if s.opts.Lists != nil {
		if ok, msgs := s.opts.Lists.Ready(); !ok || len(msgs) > 0 {
			sev := "warning"
			if !ok {
				sev = "error"
			}
			for _, m := range msgs {
				add(DiagnosisMessage{Severity: sev, Source: "blocklists", Reason: "ListsNotLoaded", Message: m})
			}
		}
	}
	if s.opts.Cache != nil {
		for _, c := range s.opts.Cache.Degraded() {
			add(DiagnosisMessage{Severity: "warning", Source: "zonecache", Reason: c.Reason, Object: c.Builder, Message: c.String()})
		}
		snap := s.opts.Cache.Snapshot()
		if snap != nil {
			loadErrors := snap.Objects.Lists().LoadErrors()
			for _, name := range slices.Sorted(maps.Keys(loadErrors)) {
				add(DiagnosisMessage{Severity: "warning", Source: "blocklists", Reason: policy.ReasonLoadFailed, Object: "BlockList/" + name, Message: loadErrors[name], Hint: policy.LoadFailedHint})
			}
		}
		if snap != nil && snap.State == zonecache.FromSnapshot {
			msg := "serving from the local.db snapshot while the store is unreachable"
			if snap.Stale {
				msg = "serving a stale local.db snapshot; names in primary and secondary zones answer SERVFAIL"
			}
			add(DiagnosisMessage{Severity: "warning", Source: "zonecache", Reason: "ServingFromSnapshot", Message: msg})
		}
	}
	if s.opts.Secondaries != nil {
		for _, st := range s.opts.Secondaries.Statuses() {
			runtime := secondaryRuntime(s.opts.NodeName, st, true)
			if runtime.Message == "" {
				continue
			}
			severity := "warning"
			if !st.Available {
				severity = "error"
			}
			if runtime.State == "pending" {
				severity = "info"
			}
			add(DiagnosisMessage{Severity: severity, Source: "secondary", Reason: runtime.Reason, Object: "DNSZone/" + st.Zone,
				Message: runtime.Message, Hint: "This node's served serial and expiry are available in the zone's secondary status."})
		}
	}
	if s.opts.Stubs != nil {
		for _, st := range s.opts.Stubs.Statuses() {
			runtime := stubRuntime(s.opts.NodeName, st, true)
			if runtime.Message == "" {
				continue
			}
			severity := "warning"
			if !st.Available {
				severity = "error"
			}
			if runtime.State == "pending" {
				severity = "info"
			}
			add(DiagnosisMessage{Severity: severity, Source: "stub", Reason: runtime.Reason, Object: "DNSZone/" + st.Zone,
				Message: runtime.Message, Hint: "This node's discovered authorities and expiry are available in the zone's stub status."})
		}
	}
	_ = s.rpzFeedMessages(func(m DiagnosisMessage) error { add(m); return nil })
	if s.opts.Objects != nil && s.opts.Objects.APIReadOnly() {
		add(DiagnosisMessage{Severity: "info", Source: "cluster", Reason: "ReadOnly", Message: "objects are read-only through the API (ha-static)",
			Hint: "edit objects.d on every node"})
	}
	if s.opts.DeviceMessages != nil {
		for _, m := range s.opts.DeviceMessages(ctx) {
			add(m)
		}
	}
	if m, ok := s.updateMessage(); ok {
		add(m)
	}
	if s.opts.Central != nil {
		if m, ok := centralMessage(s.opts.Central.State(), s.opts.Now()); ok {
			add(m)
		}
	}
	if ok, unready := s.ready(); !ok {
		for _, u := range unready {
			add(DiagnosisMessage{Severity: "error", Source: "health", Reason: "NotReady", Message: u})
		}
	}
	if m, ok := s.auditLogMessage(ctx); ok {
		add(m)
	}
	return &messagesOutput{Body: newList(out, "")}, nil
}

// infoOperationalMessages samples process observations. These do not attest to
// the policy, lists, or routes installed in the original request's serving cut.
func (s *Server) infoOperationalMessages(ctx context.Context, now time.Time, add func(DiagnosisMessage) error) error {
	if m, ok := s.auditLogMessage(ctx); ok {
		if err := add(m); err != nil {
			return err
		}
	}
	if s.opts.Objects != nil {
		for _, d := range s.opts.Objects.Diagnoses() {
			const prefix = "Current object loader: "
			if len(d.Source) > maxInfoMessageText-len(prefix)-2 || len(d.Message) > maxInfoMessageText-len(prefix)-2-len(d.Source) || len(d.Object) > 512 || len(d.Hint) > 8<<10 {
				return errUnavailable("object loader diagnosis exceeds bounds")
			}
			message := prefix + d.Source + ": " + d.Message
			if err := add(DiagnosisMessage{Severity: string(d.Severity), Source: "objects", Reason: string(d.Reason), Object: d.Object, Message: message, Hint: d.Hint}); err != nil {
				return err
			}
		}
		if s.opts.Objects.APIReadOnly() {
			if err := add(DiagnosisMessage{Severity: "info", Source: "cluster", Reason: "ReadOnly", Message: "objects are read-only through the API (ha-static)", Hint: "edit objects.d on every node"}); err != nil {
				return err
			}
		}
	}
	if err := s.rpzFeedMessages(add); err != nil {
		return err
	}
	if s.opts.DeviceMessages != nil {
		for _, m := range s.opts.DeviceMessages(ctx) {
			if err := add(m); err != nil {
				return err
			}
		}
	}
	if m, ok := s.updateMessage(); ok {
		if err := add(m); err != nil {
			return err
		}
	}
	if s.opts.Central != nil {
		st := s.opts.Central.State()
		if len(st.LastError) > maxInfoMessageText-len("the central database is unreachable: ") {
			return errUnavailable("central diagnosis exceeds bounds")
		}
		if m, ok := centralMessage(st, now); ok {
			if err := add(m); err != nil {
				return err
			}
		}
	}
	if ok, unready := s.ready(); !ok {
		for _, u := range unready {
			if len(u) > maxInfoMessageText-len("Current node readiness: ") {
				return errUnavailable("node health diagnosis exceeds bounds")
			}
			if err := add(DiagnosisMessage{Severity: "error", Source: "health", Reason: "NotReady", Message: "Current node readiness: " + u}); err != nil {
				return err
			}
		}
	}
	return nil
}

// updateMessage says that a newer release exists. The dashboard links the
// object Release/<tag> to the release on GitHub.
func (s *Server) updateMessage() (DiagnosisMessage, bool) {
	if s.opts.UpdateAvailable == nil {
		return DiagnosisMessage{}, false
	}
	tag, ok := s.opts.UpdateAvailable()
	if !ok {
		return DiagnosisMessage{}, false
	}
	return DiagnosisMessage{Severity: "info", Source: "updates", Reason: "UpdateAvailable", Object: "Release/" + tag,
		Message: fmt.Sprintf("kudurru %s is available; this node runs %s", tag, s.opts.Version.Version),
		Hint:    "Read the release notes and make a backup before you upgrade. To stop this check, turn off updateCheck.enabled."}, true
}

// centralUnreachableAfter is how long the central database may be away
// before /info/messages says so (a restart of the database is not news).
const centralUnreachableAfter = time.Minute

// centralMessage is the diagnosis of the central database: an error when a
// newer kudurru migrated it past what this binary can use, a warning when
// it has been unreachable for a minute, a note while its schema is
// migrated. DNS never depends on it, so it is
// never a readiness failure.
func centralMessage(st central.State, now time.Time) (DiagnosisMessage, bool) {
	switch {
	case st.Incompatible:
		return DiagnosisMessage{Severity: "error", Source: "central", Reason: "CentralIncompatible",
			Message: fmt.Sprintf("the central database was migrated by a newer kudurru (schema %d, needs schema %d or newer); this node does not use it", st.SchemaVersion, st.CompatVersion),
			Hint:    "upgrade this node; it keeps its audit events and query log locally until then"}, true
	case st.Migrating:
		return DiagnosisMessage{Severity: "info", Source: "central", Reason: "CentralMigrating",
			Message: "the tables of the central database are being changed for this version; this can need many minutes in a large database",
			Hint:    "do not restart the nodes: a restart starts the work again; this node keeps its audit events and query log locally and sends them afterwards"}, true
	case !st.Ready && now.Sub(st.Since) >= centralUnreachableAfter:
		return DiagnosisMessage{Severity: "warning", Source: "central", Reason: "CentralUnreachable",
			Message: "the central database is unreachable: " + st.LastError,
			Hint:    "this node keeps its audit events and query log locally and sends them when the database is back; cluster-wide views are out of date until then"}, true
	}
	return DiagnosisMessage{}, false
}
