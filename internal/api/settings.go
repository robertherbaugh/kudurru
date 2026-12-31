package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/knadh/koanf/providers/confmap"
	"github.com/knadh/koanf/v2"

	"github.com/robertherbaugh/kudurru/internal/audit"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/license"
	"github.com/robertherbaugh/kudurru/internal/settings"
)

// AuthControlReloadCapability explicitly identifies a mounted complete auth
// lifecycle. A canonical settings reader/writer alone does not imply support.
type AuthControlReloadCapability interface {
	AuthControlsHotReload() bool
}

func (s *Server) authControlsHotReload() bool {
	capability, ok := s.opts.CanonicalSettings.(AuthControlReloadCapability)
	return ok && capability.AuthControlsHotReload()
}

// Redacted replaces writeOnly values in settings responses.
const Redacted = "<redacted>"

// SettingKey is one row of GET /settings/_schema (the config metadata
// table, internal/config.Schema).
type SettingKey struct {
	Path            string `json:"path"`
	Type            string `json:"type"`
	Scope           string `json:"scope" enum:"node,cluster"`
	Default         any    `json:"default"`
	Help            string `json:"help"`
	HostOnly        bool   `json:"hostOnly"`
	EnvLocked       bool   `json:"envLocked"`
	RestartRequired bool   `json:"restartRequired"`
	WriteOnly       bool   `json:"writeOnly"`
	// ReadOnly reports that this server has no supported durable writer for
	// the key's scope, independently of the caller's permissions.
	ReadOnly bool `json:"readOnly,omitempty"`
	// Label is the human name ("Default block response"); Group the UI
	// section ("Blocking").
	Label string `json:"label,omitempty"`
	Group string `json:"group,omitempty"`
	SettingConstraints
	// Value is the effective value (Redacted for writeOnly keys).
	Value     any    `json:"value"`
	ManagedBy string `json:"managedBy,omitempty" enum:"gitops,ui"`
}

// SettingConstraints is the typed-control metadata of a key or a nested
// value: PATCH /settings rejects values outside it (400 invalid).
type SettingConstraints struct {
	// Enum is the closed set of a string value.
	Enum []SettingOption `json:"enum,omitempty"`
	// Min and Max bound an int value (inclusive).
	Min *int `json:"min,omitempty"`
	Max *int `json:"max,omitempty"`
	// Presets are suggested values (durations, byte sizes).
	Presets []string `json:"presets,omitempty"`
	// Format is the syntax of a string value; empty values are not checked.
	Format string `json:"format,omitempty" enum:"ip,ipv4,ipv6,cidr,hostport,url,domain,upstream,email,date-time"`
	// Ref is the kind of object the value names.
	Ref string `json:"ref,omitempty" enum:"upstreamGroup,clientGroup,blockList,policy,zone"`
	// Items is the element shape of a list or string[]; Keys and Values
	// the key and value shapes of a map.
	Items  *SettingShape `json:"items,omitempty"`
	Keys   *SettingShape `json:"keys,omitempty"`
	Values *SettingShape `json:"values,omitempty"`
	// Fields are the members of an object.
	Fields []SettingField `json:"fields,omitempty"`
}

// SettingOption is one value of a closed set.
type SettingOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Help  string `json:"help,omitempty"`
}

// SettingShape describes a value nested in a key (a list element, a map
// key or value, an object member).
type SettingShape struct {
	Help string `json:"help,omitempty"`
	Type string `json:"type" enum:"string,int,bool,duration,bytes,string[],list,map,object"`
	// Default is what an omitted or empty value means.
	Default any `json:"default,omitempty"`
	SettingConstraints
}

// SettingField is one member of an object shape.
type SettingField struct {
	Name  string `json:"name"`
	Label string `json:"label,omitempty"`
	Help  string `json:"help,omitempty"`
	// Required members must be present and non-empty.
	Required bool `json:"required,omitempty"`
	SettingShape
}

func settingConstraints(s config.Shape) SettingConstraints {
	out := SettingConstraints{Min: s.Min, Max: s.Max, Presets: s.Presets, Format: string(s.Format), Ref: string(s.Ref),
		Items: settingShape(s.Items), Keys: settingShape(s.Keys), Values: settingShape(s.Values)}
	for _, o := range s.Enum {
		out.Enum = append(out.Enum, SettingOption{Value: o.Value, Label: o.Label, Help: o.Help})
	}
	for _, f := range s.Fields {
		help := f.Help
		if help == "" {
			help = f.Shape.Help
		}
		out.Fields = append(out.Fields, SettingField{Name: f.Name, Label: f.Label, Help: help, Required: f.Required, SettingShape: *settingShape(&f.Shape)})
	}
	return out
}

func settingShape(s *config.Shape) *SettingShape {
	if s == nil {
		return nil
	}
	return &SettingShape{Type: string(s.Type), Help: s.Help, Default: s.Default, SettingConstraints: settingConstraints(*s)}
}

type schemaOutput struct{ Body *List[SettingKey] }

// SettingsBody is GET|PATCH /settings and /node/config: the keys of one
// scope as a nested document (writeOnly values redacted).
type SettingsBody struct {
	Scope     string                      `json:"scope" enum:"node,cluster"`
	Node      string                      `json:"node"`
	Settings  map[string]any              `json:"settings"`
	Sections  map[string]settings.Section `json:"sections,omitempty"`
	Conflicts []string                    `json:"conflicts,omitempty"`
	// Changed lists the dotted keys a PATCH changed; RestartRequired the
	// ones that only apply after a restart.
	Changed         []string `json:"changed,omitempty"`
	RestartRequired []string `json:"restartRequired,omitempty"`
	// Persisted acknowledges a durable write in the scope's own storage. Node
	// preferences are local to this node; logger format still requires restart.
	Persisted *bool `json:"persisted,omitempty"`
	Took
}

type settingsOutput struct{ Body *SettingsBody }

type patchSettingsInput struct {
	Scope   string `query:"scope" doc:"Cluster settings only. Node settings use PATCH /node/config and require a supported durable node writer."`
	IfMatch string `header:"If-Match" doc:"Reviewed upstreams section revision from GET /settings. Send this header for safe concurrent upstream edits; stale revisions return 412. Optional for backward compatibility: omitting it uses the server's current snapshot, so client edits can overwrite newer values. Ignored for patches that do not touch upstreams."`
	Body    map[string]any
}

type patchNodeConfigInput struct{ Body map[string]any }

func (s *Server) registerSettings() {
	s.registerSettingsOwnership()
	register(s, operation(http.MethodGet, "/settings", "getSettings", "Cluster-scope settings (redacted)", "settings"),
		perm{resource: "settings", verb: "read"}, func(ctx context.Context, _ *struct{}) (*settingsOutput, error) {
			if s.opts.CanonicalSettings == nil && s.opts.SettingsOwnership != nil {
				if _, err := s.opts.SettingsOwnership.Refresh(ctx); err != nil {
					return nil, newError(http.StatusServiceUnavailable, KeyUnavailable, "settings sources are unavailable", "retry when the settings source is reachable")
				}
			}
			cfg, err := s.clusterSettings(ctx)
			if err != nil {
				return nil, storeError(err)
			}
			return s.settingsBody(cfg, config.ScopeCluster, nil, nil), nil
		})
	// Both PATCH routes answer 501 read_only for a node-scope change on a server
	// without a durable node configuration writer (the Kubernetes driver).
	patchSettings := operation(http.MethodPatch, "/settings", "patchSettings", "Change cluster-scope settings (JSON merge patch)", "settings")
	addErrorResponses(&patchSettings, http.StatusNotImplemented)
	register(s, patchSettings,
		perm{resource: "settings", verb: "write"}, func(ctx context.Context, in *patchSettingsInput) (*settingsOutput, error) {
			switch in.Scope {
			case "", string(config.ScopeCluster):
				return s.patchSettingsExpected(ctx, config.ScopeCluster, in.Body, in.IfMatch)
			case string(config.ScopeNode):
				if s.opts.NodeConfigCommand == nil {
					return nil, nodeConfigReadOnly()
				}
				return nil, errInvalid("node-scope settings use PATCH /api/v1/node/config")
			default:
				return nil, errInvalid("scope: must be cluster; node settings use PATCH /api/v1/node/config")
			}
		})
	register(s, operation(http.MethodGet, "/node/config", "getNodeConfig", "This node's host-local settings (redacted)", "settings"),
		perm{resource: "settings", verb: "read"}, func(context.Context, *struct{}) (*settingsOutput, error) {
			return s.settingsBody(s.config(), config.ScopeNode, nil, nil), nil
		})
	patchNodeConfig := operation(http.MethodPatch, "/node/config", "patchNodeConfig", "Change this node's settings (hostOnly keys refused)", "settings")
	addErrorResponses(&patchNodeConfig, http.StatusNotImplemented)
	register(s, patchNodeConfig,
		perm{resource: "node", verb: "config"}, func(ctx context.Context, in *patchNodeConfigInput) (*settingsOutput, error) {
			return s.patchSettings(ctx, config.ScopeNode, in.Body)
		})
	register(s, operation(http.MethodGet, "/settings/_schema", "settingsSchema", "The settings metadata table", "settings"),
		perm{resource: "settings", verb: "read"}, s.settingsSchema)
}

// flatSettings renders cfg as dotted schema path → value, using the JSON
// form of the config structs (whose tags equal the koanf keys).
func flatSettings(cfg *config.Config) map[string]any {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return map[string]any{}
	}
	var tree map[string]any
	if err := json.Unmarshal(raw, &tree); err != nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(config.Schema))
	for _, k := range config.Schema {
		if v, ok := lookupPath(tree, k.Path); ok {
			out[k.Path] = v
		} else {
			out[k.Path] = k.Default
		}
	}
	return out
}

func lookupPath(tree map[string]any, p string) (any, bool) {
	var cur any = tree
	for _, seg := range strings.Split(p, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		cur, ok = m[seg]
		if !ok {
			return nil, false
		}
	}
	return cur, true
}

func setPath(tree map[string]any, p string, v any) {
	segs := strings.Split(p, ".")
	cur := tree
	for _, seg := range segs[:len(segs)-1] {
		next, ok := cur[seg].(map[string]any)
		if !ok {
			next = map[string]any{}
			cur[seg] = next
		}
		cur = next
	}
	cur[segs[len(segs)-1]] = v
}

// settingsBody renders the keys of one scope.
func (s *Server) settingsBody(cfg *config.Config, scope config.Scope, changed, restart []string) *settingsOutput {
	var ownership settings.Status
	if s.opts.CanonicalSettings == nil && scope == config.ScopeCluster && s.opts.SettingsOwnership != nil {
		cfg, ownership = s.opts.SettingsOwnership.Snapshot()
	}
	flat := flatSettings(cfg)
	tree := map[string]any{}
	for _, k := range config.Schema {
		if k.Scope != scope {
			continue
		}
		v := flat[k.Path]
		if k.WriteOnly {
			v = Redacted
		}
		setPath(tree, k.Path, v)
	}
	body := &SettingsBody{Scope: string(scope), Node: s.opts.NodeName, Settings: tree, Changed: changed, RestartRequired: restart}
	if scope == config.ScopeCluster && s.opts.CanonicalSettings == nil && s.opts.SettingsOwnership != nil {
		body.Sections, body.Conflicts = ownership.Sections, ownership.Conflicts
	}
	return &settingsOutput{Body: body}
}

func (s *Server) clusterSettings(ctx context.Context) (*config.Config, error) {
	if s.opts.CanonicalSettings != nil {
		cfg, err := s.opts.CanonicalSettings.Settings(ctx)
		if err != nil {
			return nil, err
		}
		if cfg == nil {
			return nil, errUnavailable("complete settings image unavailable")
		}
		return cfg, nil
	}
	return s.config(), nil
}

func (s *Server) settingsSchema(ctx context.Context, _ *struct{}) (*schemaOutput, error) {
	cfg, err := s.clusterSettings(ctx)
	if err != nil {
		return nil, storeError(err)
	}
	flat := flatSettings(cfg)
	items := make([]SettingKey, 0, len(config.Schema))
	// On an enrolled follower a key is read-only exactly when its PATCH route
	// answers primary_required.
	followerCluster, followerNode := s.followerRefuses(ctx, "patchSettings"), s.followerRefuses(ctx, "patchNodeConfig")
	for _, k := range config.Schema {
		v := flat[k.Path]
		if k.WriteOnly {
			v = Redacted
		}
		help := k.Help
		if s.authControlsHotReload() {
			switch k.Path {
			case "auth.session.idleTimeout":
				help = "Idle deadline assigned to new dashboard sign-ins; at least 1m. Existing durable sign-ins keep their exact original deadline; requests do not renew it."
			case "auth.session.lifetime":
				help = "Absolute lifetime assigned to new dashboard sign-ins; at least auth.session.idleTimeout. Changes do not extend or shorten existing durable sign-ins."
			}
		}
		items = append(items, SettingKey{
			Path: k.Path, Type: string(k.Type), Scope: string(k.Scope), Default: k.Default, Help: help,
			HostOnly: k.HostOnly, EnvLocked: slices.Contains(cfg.EnvLocked, k.Path), RestartRequired: config.RequiresRestart(k, s.authControlsHotReload()),
			ReadOnly: k.Scope == config.ScopeCluster && (s.staticMode() || followerCluster) ||
				k.Scope == config.ScopeNode && (s.opts.NodeConfigCommand == nil || s.opts.Reload == nil || followerNode),
			WriteOnly: k.WriteOnly, Label: k.Label, Group: k.Group, SettingConstraints: settingConstraints(k.Shape()), Value: v,
		})
	}
	if s.opts.CanonicalSettings == nil && s.opts.SettingsOwnership != nil {
		status := s.opts.SettingsOwnership.Status()
		for i := range items {
			if items[i].Scope == string(config.ScopeCluster) {
				section, _, _ := strings.Cut(items[i].Path, ".")
				items[i].ManagedBy = status.Sections[section].Owner
			}
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Path < items[j].Path })
	return &schemaOutput{Body: newList(items, "")}, nil
}

// patchPaths flattens a merge patch into schema paths. A path is a leaf
// when the schema names it; objects above a leaf recurse.
func patchPaths(prefix string, patch map[string]any, out map[string]any) error {
	for k, v := range patch {
		p := k
		if prefix != "" {
			p = prefix + "." + k
		}
		if _, ok := config.Lookup(p); ok {
			out[p] = v
			continue
		}
		sub, ok := v.(map[string]any)
		if !ok || !hasSchemaPrefix(p+".") {
			return errInvalid("%s: unknown settings key", p)
		}
		if err := patchPaths(p, sub, out); err != nil {
			return err
		}
	}
	return nil
}

func hasSchemaPrefix(prefix string) bool {
	for _, k := range config.Schema {
		if strings.HasPrefix(k.Path, prefix) {
			return true
		}
	}
	return false
}

// patchSettings applies a JSON merge patch over the keys of one scope:
// unknown keys and keys of the other scope are 400 invalid, hostOnly keys
// 400 host_only, env-locked keys 409 env_locked; the result is decoded and
// validated like the file (400 invalid with the key). Node writes require
// the durable NodeConfigCommand; cluster writes use their settings writer.
func (s *Server) patchSettings(ctx context.Context, scope config.Scope, patch map[string]any) (*settingsOutput, error) {
	return s.patchSettingsExpected(ctx, scope, patch, "")
}

func (s *Server) patchSettingsExpected(ctx context.Context, scope config.Scope, patch map[string]any, ifMatch string) (*settingsOutput, error) {
	if scope == config.ScopeNode && s.opts.NodeConfigCommand != nil && s.opts.Reload == nil {
		return nil, errUnavailable("current local node command unavailable")
	}
	if len(patch) == 0 {
		return nil, errInvalid("body: an object with the keys to change is required")
	}
	// nosemgrep: iterate-over-empty-map -- patchPaths fills changes
	changes := map[string]any{}
	if err := patchPaths("", patch, changes); err != nil {
		return nil, err
	}
	cur := s.config()
	expected := ""
	canonical := scope == config.ScopeCluster && s.opts.CanonicalSettings != nil
	// An enrolled follower sends a canonical cluster patch to its primary,
	// which validates and merges it again in its own transaction (D368).
	if canonical && s.opts.SettingsForward != nil {
		body, handled, err := s.opts.SettingsForward(ctx, ForwardedSettings{Patch: patch, IfMatch: ifMatch})
		if handled {
			if err != nil {
				return nil, storeError(err)
			}
			if body == nil || body.Scope != string(config.ScopeCluster) {
				return nil, errUnavailable("primary returned an invalid settings result")
			}
			body.Node = s.opts.NodeName
			return &settingsOutput{Body: body}, nil
		}
	}
	if canonical {
		var err error
		cur, err = s.clusterSettings(ctx)
		if err != nil {
			return nil, storeError(err)
		}
	} else if s.opts.SettingsOwnership != nil {
		var status settings.Status
		cur, status = s.opts.SettingsOwnership.Snapshot()
		expected = status.Sections["upstreams"].Revision
	}
	var paths []string
	for p := range changes {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	if ifMatch != "" && slices.ContainsFunc(paths, func(path string) bool { return strings.HasPrefix(path, "upstreams.") }) && strings.Trim(ifMatch, "\"") != expected {
		return nil, ownershipError(settings.ErrConflict)
	}
	if !canonical {
		for _, path := range paths {
			if strings.HasPrefix(path, "branding.") && (s.opts.License == nil || !s.opts.License.Status().Allows(license.FeatureBranding)) {
				return nil, brandingLicenseRequired()
			}
		}
	}
	var nodeReset []string
	if scope == config.ScopeNode && s.opts.NodeConfigCommand != nil {
		for _, path := range paths {
			if changes[path] == nil {
				nodeReset = append(nodeReset, path)
			}
		}
	}
	next, restart, err := prepareSettingsValues(cur, scope, changes, paths, canonical, nodeReset...)
	restart = config.RestartKeys(restart, s.authControlsHotReload())
	if err != nil {
		return nil, err
	}
	if scope == config.ScopeNode && s.opts.NodeConfigCommand == nil {
		err := nodeConfigReadOnly()
		s.recordAction(ctx, "node.config", audit.Resource{Kind: "settings", Name: string(scope)}, err, nil, nil)
		return nil, err
	}
	if scope == config.ScopeNode {
		receipt, err := s.opts.NodeConfigCommand(ctx, next, paths, nodeReset...)
		if err != nil {
			s.recordAction(ctx, "node.config", audit.Resource{Kind: "settings", Name: string(scope)}, err, nil, nil)
			return nil, storeError(err)
		}
		if receipt.Before == nil || receipt.After == nil {
			return nil, errUnavailable("local node command receipt unavailable")
		}
		before, after := map[string]any{}, map[string]any{}
		old, actual := flatSettings(receipt.Before), flatSettings(receipt.After)
		for _, p := range paths {
			before[p], after[p] = old[p], actual[p]
			if k, _ := config.Lookup(p); k.WriteOnly {
				before[p], after[p] = Redacted, Redacted
			}
		}
		s.recordAction(ctx, "node.config", audit.Resource{Kind: "settings", Name: string(scope)}, nil, before, after)
		out := s.settingsBody(receipt.After, scope, paths, restart)
		persisted := receipt.Persisted
		out.Body.Persisted = &persisted
		return out, nil
	}
	if !canonical && changesEndpoints(paths) && s.opts.Store != nil {
		// The canonical command checks this in its own transaction.
		if err := s.checkStoredNetworks(ctx, next); err != nil {
			return nil, err
		}
	}
	// A raw dnstap sink sends what querylog.privacy hides (D372): a change
	// of querylog.sinks or of querylog.exclude.* that leaves one in place
	// needs querylog.raw on top of settings.write, and is audited as
	// querylog.raw. Removing every raw sink needs only settings.write.
	rawSinks := config.RawQuerylogChange(paths, next.Querylog)
	if rawSinks {
		if err := s.require(ctx, "querylog", "raw", clusterScope, ""); err != nil {
			return nil, err
		}
	}
	auditRaw := func(err error) {
		if rawSinks {
			s.recordAction(ctx, "querylog.raw", audit.Resource{Kind: "querylog", Name: "raw"}, err,
				map[string]any{"rawSinks": config.RawQuerylogSinks(cur.Querylog)}, map[string]any{"rawSinks": config.RawQuerylogSinks(next.Querylog)})
		}
	}
	before := map[string]any{}
	after := map[string]any{}
	old := flatSettings(cur)
	for _, p := range paths {
		k, _ := config.Lookup(p)
		before[p], after[p] = old[p], flatSettings(next)[p]
		if k.WriteOnly {
			before[p], after[p] = Redacted, Redacted
		}
	}
	persisted := false
	writer := s.opts.Settings
	if canonical {
		writer = s.opts.CanonicalSettings
	}
	managed := !canonical && s.opts.SettingsOwnership != nil && scope == config.ScopeCluster
	if managed {
		err := s.opts.SettingsOwnership.Write(ctx, expected, next, paths)
		s.recordAction(ctx, "settings.write", audit.Resource{Kind: "settings", Name: string(scope)}, err, before, after)
		auditRaw(err)
		if err != nil {
			return nil, ownershipError(err)
		}
		persisted = true
	} else if writer != nil && scope == config.ScopeCluster {
		if err := writer.WriteSettings(ctx, next, paths); err != nil {
			s.recordAction(ctx, "settings.write", audit.Resource{Kind: "settings", Name: string(scope)}, err, before, after)
			auditRaw(err)
			return nil, storeError(err)
		}
		persisted = true
	}
	if !canonical && !managed && s.opts.Reload != nil {
		next.SettingsFile = cur.SettingsFile
		next.Node.Name = cur.Node.Name
		s.opts.Reload.Set(next)
	} else if !canonical && !managed {
		s.cfgMu.Lock()
		s.cfg = next
		s.cfgMu.Unlock()
	}
	if !managed {
		s.recordAction(ctx, "settings.write", audit.Resource{Kind: "settings", Name: string(scope)}, nil, before, after)
		auditRaw(nil)
	}
	out := s.settingsBody(next, scope, paths, restart)
	out.Body.Persisted = &persisted
	return out, nil
}

func nodeConfigReadOnly() *Error {
	return newError(http.StatusNotImplemented, KeyReadOnly, "node configuration is read-only on this server", "change the node configuration file or environment")
}

// prepareSettingsValues is shared by ordinary patches and transaction-local
// imports so scope, locks, resets, map merges, and value validation stay identical.
func prepareSettingsValues(cur *config.Config, scope config.Scope, changes map[string]any, paths []string, canonical bool, nodeReset ...string) (*config.Config, []string, error) {
	restart, err := validateSettingsPaths(cur, scope, paths, canonical, nodeReset...)
	if err != nil {
		return nil, nil, err
	}
	flat := flatSettings(cur)
	for p, v := range changes {
		k, _ := config.Lookup(p)
		switch {
		case v == nil:
			v = k.Default
		case k.Type == config.TypeMap:
			// JSON merge patch (RFC 7386) inside map-valued keys.
			if pm, ok := v.(map[string]any); ok {
				v = mergePatch(flat[p], pm)
			}
		}
		flat[p] = v
	}
	next, err := decodeSettings(flat)
	if err != nil {
		return nil, nil, err
	}
	next.EnvLocked, next.Source = cur.EnvLocked, cur.Source
	config.CopyNodeLogSource(next, cur)
	return next, restart, nil
}

func validateSettingsPaths(cur *config.Config, scope config.Scope, paths []string, canonical bool, nodeReset ...string) ([]string, error) {
	var restart []string
	for _, p := range paths {
		k, _ := config.Lookup(p)
		switch {
		case k.HostOnly:
			return nil, newError(http.StatusBadRequest, KeyHostOnly, p+" is hostOnly and can only be set in the config file or environment on the host",
				"edit kudurru.yaml or KUDURRU_* on the node")
		case k.Scope != scope && scope == config.ScopeCluster:
			return nil, errInvalid("%s: a node-scope key; use PATCH /api/v1/node/config", p)
		case k.Scope != scope:
			return nil, errInvalid("%s: a cluster-scope key; use PATCH /api/v1/settings", p)
		case canonical && !config.PublicClusterKey(k):
			return nil, errInvalid("%s: not a public cluster settings key", p)
		case slices.Contains(cur.EnvLocked, p) && !slices.Contains(nodeReset, p):
			return nil, newError(http.StatusConflict, KeyEnvLocked, p+" is set by the environment and read-only here", "unset KUDURRU_* for it on the node")
		case config.NodeLogLocked(cur, p) && !slices.Contains(nodeReset, p):
			return nil, newError(http.StatusConflict, KeyHostLocked, p+" is declared in the node file and read-only here", "remove the host log leaf to delegate it to the node API")
		}
		if k.RestartRequired {
			restart = append(restart, p)
		}
	}
	return restart, nil
}

// decodeSettings decodes a flat key map into a validated Config.
func decodeSettings(flat map[string]any) (*config.Config, error) {
	k := koanf.New(".")
	if err := k.Load(confmap.Provider(flat, "."), nil); err != nil {
		return nil, errInvalid("settings: %v", err)
	}
	var cfg config.Config
	if err := k.Unmarshal("", &cfg); err != nil {
		return nil, errInvalid("settings: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		return nil, settingsInvalid(err)
	}
	return &cfg, nil
}

// settingsInvalid is the 400 invalid of a settings value that fails
// validation: the message names every key, Fields lists the paths that
// violate their metadata and Hint the allowed values when one closed set
// was missed.
func settingsInvalid(err error) *Error {
	e := errInvalid("settings: %v", err)
	fes := config.FieldErrors(err)
	for _, fe := range fes {
		if !slices.Contains(e.Body.Fields, fe.Path) {
			e.Body.Fields = append(e.Body.Fields, fe.Path)
		}
	}
	if len(fes) == 1 && len(fes[0].Allowed) > 0 {
		e.Body.Hint = fes[0].Path + " must be one of: " + strings.Join(fes[0].Allowed, ", ")
	}
	return e
}

// ErrSettingsManaged is the error a SettingsWriter returns when the
// cluster settings are not owned by this process (409 managed_by): in
// Kubernetes they are the kudurru-settings ConfigMap, so a PATCH would be
// overwritten by the next Helm upgrade and never reach the other pods.
func ErrSettingsManaged(owner, hint string) error {
	return newError(http.StatusConflict, KeyManagedBy, "cluster settings are managed by "+owner+"; change them there", hint)
}

// SettingsFunc adapts a function to SettingsWriter.
type SettingsFunc func(ctx context.Context, next *config.Config, changed []string) error

// WriteSettings implements SettingsWriter.
func (f SettingsFunc) WriteSettings(ctx context.Context, next *config.Config, changed []string) error {
	return f(ctx, next, changed)
}

// mergePatch applies an RFC 7386 merge patch to cur.
func mergePatch(cur any, patch map[string]any) any {
	base, ok := cur.(map[string]any)
	out := map[string]any{}
	if ok {
		for k, v := range base {
			out[k] = v
		}
	}
	for k, v := range patch {
		switch pv := v.(type) {
		case nil:
			delete(out, k)
		case map[string]any:
			out[k] = mergePatch(out[k], pv)
		default:
			out[k] = v
		}
	}
	return out
}

// toJSON renders v for comparisons and logs.
func toJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

func ownershipError(err error) error {
	switch {
	case errors.Is(err, settings.ErrManaged):
		return newError(http.StatusConflict, KeyManagedBy, err.Error(), "change config.settings or adopt the upstreams section")
	case errors.Is(err, settings.ErrConflict):
		return newError(http.StatusPreconditionFailed, KeyPrecondition, err.Error(), "reload settings and review the new revision")
	case errors.Is(err, settings.ErrEnvironment):
		return newError(http.StatusConflict, KeyEnvLocked, err.Error(), "remove upstream environment overrides on every node")
	case errors.Is(err, settings.ErrHandoff):
		return newError(http.StatusConflict, KeyManagedBy, err.Error(), "commit and apply the exported Helm values before releasing ownership")
	case errors.Is(err, settings.ErrUnsupported), errors.Is(err, settings.ErrInvalid):
		return errInvalid("settings ownership: %v", err)
	default:
		return storeError(err)
	}
}
