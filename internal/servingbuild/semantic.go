package servingbuild

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"time"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	internal "github.com/robertherbaugh/kudurru/api/internalkinds/v1alpha1"
	public "github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/listdata/catalogue"
	"github.com/robertherbaugh/kudurru/internal/listfetcher"
	"github.com/robertherbaugh/kudurru/internal/policy"
	"github.com/robertherbaugh/kudurru/internal/querylog"
	"github.com/robertherbaugh/kudurru/internal/responsepolicy"
	"github.com/robertherbaugh/kudurru/internal/serving"
	"github.com/robertherbaugh/kudurru/internal/servingauth"
	blockingstage "github.com/robertherbaugh/kudurru/internal/stages/blocking"
	cachestage "github.com/robertherbaugh/kudurru/internal/stages/cache"
	"github.com/robertherbaugh/kudurru/internal/stages/control"
	upstreamstage "github.com/robertherbaugh/kudurru/internal/stages/upstream"
	"github.com/robertherbaugh/kudurru/internal/store"
	"github.com/robertherbaugh/kudurru/internal/store/replication"
	"github.com/robertherbaugh/kudurru/internal/store/sqlite"
	"github.com/robertherbaugh/kudurru/internal/upstream"
	"github.com/robertherbaugh/kudurru/internal/zonecache"
)

// CatalogResource binds a prepared catalog to the exact configured source.
// Changing a URL cannot silently adopt bytes loaded for the previous source.
type CatalogResource struct {
	Catalogue *catalogue.Catalogue
	Source    config.BlockingCatalogue
}

type semanticOwners struct {
	migrations          []*internal.MigrationRun
	objects             *zonecache.Snapshot
	settings            *public.Kudurru
	config              *config.Config
	control             *control.View
	policy              *policy.Index
	resolution          *upstreamstage.View
	response            *responsepolicy.Settings
	cache               *cachestage.View
	blocking            *blockingstage.View
	logging             *querylog.Captured
	auth                *servingauth.View
	upstreams           *upstream.Set
	lists               string
	anchor              *sqlite.AnchorPublication
	current             func() bool
	dependenciesCurrent func() bool
	// dnsDependenciesCurrent is dependenciesCurrent restricted to what DNS
	// answers are computed from (Dependencies.DNSCurrent).
	dnsDependenciesCurrent func() bool
	// transferCurrent is current, except that the canonical image may have
	// moved on through transfer-neutral commits only (D419).
	transferCurrent func() bool

	unblockRequests []*public.UnblockRequest
	// devices are the managed devices and their tokens, with what else the devices API
	// reads (DeviceObjects).
	devices DeviceObjects
}

func (s *semanticOwners) release() {
	if s == nil {
		return
	}
	if s.auth != nil {
		s.auth.Release()
	}
	if s.upstreams != nil {
		_ = s.upstreams.Close()
	}
	// A candidate that is not published returns its additional-sink
	// references (D371); nil-safe and idempotent.
	s.logging.Release()
}

type integrationOverlay struct {
	groups []*public.ClientGroup
	grants []policy.MACGrant
}

func prepareSemantic(ctx context.Context, candidate serving.Candidate, opts Options, deps Dependencies, now time.Time, overlays ...integrationOverlay) (_ *semanticOwners, err error) {
	var overlay integrationOverlay
	if len(overlays) > 0 {
		overlay = overlays[0]
	}
	groups := overlay.groups
	owners := &semanticOwners{}
	defer func() {
		if err != nil {
			owners.release()
		}
	}()
	cut, err := servingauth.CaptureImage(ctx, candidate.Image, opts.Schema.auth())
	if err != nil {
		return nil, err
	}
	owners.auth, err = servingauth.Prepare(ctx, cut, deps.Auth)
	if err != nil {
		return nil, err
	}
	owners.settings, err = owners.auth.Settings()
	if err != nil {
		return nil, err
	}
	document := map[string]any{}
	for key, raw := range owners.settings.Spec.Settings {
		var value any
		if err := json.Unmarshal(raw.Raw, &value); err != nil {
			return nil, err
		}
		document[key] = value
	}
	owners.config, _, err = config.ApplyClusterDocument(deps.Host, document)
	if err != nil {
		return nil, err
	}
	owners.anchor, err = prepareAnchorInput(ctx, candidate, owners.config, opts.AnchorStore)
	if err != nil {
		return nil, err
	}
	owners.logging = &querylog.Captured{}
	if opts.PrepareLogging != nil {
		owners.logging, err = opts.PrepareLogging(ctx, owners.config.Querylog)
		if err != nil || owners.logging == nil {
			return nil, serving.ErrDependency
		}
	}
	owners.control, err = control.ViewFromConfig(owners.config.Control)
	if err != nil {
		return nil, err
	}
	if deps.Catalog.Catalogue == nil || !reflect.DeepEqual(deps.Catalog.Source, owners.config.Blocking.Catalogue) {
		return nil, serving.ErrDependency
	}
	// The DNS object projection is intentionally smaller than the complete
	// image used by auth and runtime. All are still bound to the same Base.
	kinds := zonecache.DefaultKinds()
	var objects []store.Object
	var lists []*public.BlockList
	var policyGroups []*public.ClientGroup
	var devices []*devicev1.Device
	var deviceTokens []*devicev1.DeviceToken
	for _, raw := range candidate.Image.Payload.Objects {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		object, err := opts.Schema.decode(raw)
		if err != nil {
			return nil, err
		}
		if run, ok := object.(*internal.MigrationRun); ok {
			owners.migrations = append(owners.migrations, run)
		}
		if request, ok := object.(*public.UnblockRequest); ok {
			owners.unblockRequests = append(owners.unblockRequests, request)
		}
		if group, ok := object.(*public.ClientGroup); ok {
			policyGroups = append(policyGroups, group)
		}
		if device, ok := object.(*devicev1.Device); ok {
			devices = append(devices, device)
		}
		if token, ok := object.(*devicev1.DeviceToken); ok {
			deviceTokens = append(deviceTokens, token)
		}
		if group, ok := object.(*public.ClientGroup); ok && groups != nil {
			for _, replacement := range groups {
				if replacement.Name == group.Name && replacement.Namespace == group.Namespace {
					object = replacement
					break
				}
			}
		}
		if slices.Contains(kinds, store.KindOf(object)) {
			objects = append(objects, object)
		}
		if list, ok := object.(*public.BlockList); ok {
			lists = append(lists, list)
		}
	}
	compiled, err := listfetcher.PrepareComplete(ctx, lists, listfetcher.CompleteOptions{Cache: opts.Lists, Catalogue: deps.Catalog.Catalogue, Last: opts.lastLists})
	if err != nil {
		return nil, err
	}
	owners.lists = compiled.Identity
	owners.objects, err = zonecache.Prepare(zonecache.PrepareOptions{Kinds: kinds, Lists: compiled.Snapshot, Generation: candidate.Image.Revision, Now: now}, objects, nil)
	if err != nil {
		return nil, err
	}
	set := owners.objects.Objects
	owners.devices = DeviceObjects{Config: owners.config, ClusterID: candidate.Image.Term.ClusterID, Devices: devices, Tokens: deviceTokens, Groups: policyGroups}
	owners.policy = policy.Build(policy.Input{ClientGroups: policyGroups, Devices: deviceSet(owners.config, candidate.Image.Term.ClusterID, opts.DevicePins, devices), MACGrants: overlay.grants, Policies: set.Policies(), BlockLists: set.BlockLists(), Lists: compiled.Snapshot, Generation: candidate.Image.Revision}, policy.Options{DefaultNamespace: opts.Namespace, Services: deps.Catalog.Catalogue, Inventory: true})
	// A complete publication owns its recursive resolver as well as its routes.
	// Reusing the legacy mutable resolver would ignore captured recursion settings
	// and let a reload change an older request's trust and root-hint configuration.
	upstreamOptions := opts.Upstreams
	upstreamOptions.Recursor = nil
	upstreamOptions.RecursiveDomain = [32]byte{}
	upstreamConfig := upstream.ConfigFrom(owners.config.Upstreams)
	if owners.anchor != nil {
		// Canonical configuration retains explicit bootstrap seeds. Only this
		// resolver receives effective keys from the actual committed owner.
		upstreamConfig.Recursion.TrustAnchors = owners.anchor.Projection().DS()
		upstreamOptions.RecursiveDomain = owners.anchor.Input().CacheDomain()
		upstreamOptions.RequireRecursiveMutations = true
	}
	owners.upstreams, err = upstream.New(upstreamConfig, upstreamOptions)
	if err != nil {
		return nil, err
	}
	validator, err := owners.config.DNSSEC.Validator(nil)
	if err != nil {
		return nil, err
	}
	// A concrete store-issued token is checked against memory-only authority.
	// Even A -> B -> A receives a fresh cache/resolver incarnation. Late fills
	// cannot become eligible merely because configuration bytes match again.
	owners.dependenciesCurrent = func() bool {
		return deps.Current() && (owners.anchor == nil || owners.anchor.Input().Current())
	}
	dnsDeps := deps.DNSCurrent
	if dnsDeps == nil {
		dnsDeps = deps.Current
	}
	owners.dnsDependenciesCurrent = func() bool {
		return dnsDeps() && (owners.anchor == nil || owners.anchor.Input().Current())
	}
	current := func() bool {
		authority, blocked := opts.Authority()
		return !blocked && candidate.Token.Matches(authority) && owners.dependenciesCurrent()
	}
	owners.current = current
	// A zone transfer, and its refusal, is computed from nothing that a
	// NOTIFY acknowledgment, a primary zone's status projection or the
	// receipt realignment after it changes. Those commits leave this
	// candidate's transfer answers current; every other commit, and every
	// dependency of current, still retires them (D419).
	owners.transferCurrent = func() bool {
		authority, blocked := opts.Authority()
		if blocked || !owners.dependenciesCurrent() {
			return false
		}
		return candidate.Token.Matches(authority) || (opts.TransferNeutral != nil && opts.TransferNeutral(candidate.Token, authority))
	}
	owners.resolution, err = upstreamstage.NewView(owners.upstreams, validator, owners.config.DNSSEC.Enabled, current)
	if err != nil {
		return nil, err
	}
	owners.response, err = owners.config.Response.Compile()
	if err != nil {
		return nil, err
	}
	if owners.anchor != nil {
		owners.cache, err = cachestage.NewManagedView(cachestage.SettingsFrom(owners.config.Cache), owners.config.Cache.MaxEntries == 0, current, owners.anchor.Input().CacheDomain())
	} else {
		owners.cache, err = cachestage.NewView(cachestage.SettingsFrom(owners.config.Cache), owners.config.Cache.MaxEntries == 0, current)
	}
	if err != nil {
		return nil, err
	}
	var disabledUntil time.Time
	if status := owners.settings.Status.Blocking; status.Disabled {
		disabledUntil = blockingstage.Forever
		if status.DisabledUntil != nil {
			disabledUntil = status.DisabledUntil.Time
		}
	}
	owners.blocking, err = blockingstage.NewView(blockingstage.OptionsFromConfig(owners.config), disabledUntil, deps.Catalog.Catalogue)
	if err != nil {
		return nil, err
	}
	return owners, ctx.Err()
}

// deviceSet joins the devices of one image with the settings of the same image, so
// that a new credential, its group and its config tag are published together
// (dev-docs/device-agent.md 6.2, 5.9.3).
func deviceSet(cfg *config.Config, clusterID string, pins func() []string, devices []*devicev1.Device) policy.DeviceSet {
	in := deviceproto.SeedInput{Instance: cfg.Devices.Instance, Endpoints: cfg.DeviceEndpoints(), Logging: cfg.DeviceLogging()}
	if in.Instance == "" {
		in.Instance = clusterID
	}
	if pins != nil {
		in.Pins = pins()
	}
	return policy.DeviceSet{Enabled: cfg.Devices.Enabled, Seed: deviceproto.Seed(in), RecordAddress: cfg.Devices.RecordAddress, Devices: devices}
}

func componentIdentity(base replication.Generation, dependency, owner string) string {
	raw := fmt.Sprintf("servingbuild/v1\x00%s\x00%s\x00%s", base.Digest, dependency, owner)
	digest := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(digest[:])
}
