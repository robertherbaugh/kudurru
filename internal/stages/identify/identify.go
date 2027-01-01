// Package identify is the client identification stage (dev-docs/design-record.md
// §7.1 step 3): it finds the client's ClientGroups and the policy that
// applies to it now, from the policy Index of the current zonecache
// snapshot, and hands both to the later stages.
//
// After this stage:
//
//   - Request.Client.GroupIDs holds the client's groups ("namespace/name",
//     sorted). The slice is shared with the Index: read it, never modify it.
//   - Request.Policy holds the *policy.Decision; read it with
//     policy.FromRequest. It is never nil once an Index exists (a Decision
//     that applies no policy has Applies() == false).
//
// Before the first Index is built (zonecache not yet synced) the stage
// leaves both unset and the query is not filtered.
//
// A query that came with the credential of a managed device (Client.Device,
// dev-docs/device-agent.md 6.2) is verified here, against the same Index that
// then selects its group. A verified device has the one group and the one name
// of its record; the inventory, DHCP leases and reverse names of its address
// are not read, because on a foreign network they describe another machine. A
// credential that is not verified gets neither groups nor a policy, and the
// control stage refuses the query.
package identify

import (
	"context"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/robertherbaugh/kudurru/internal/clientlink"
	"github.com/robertherbaugh/kudurru/internal/inventory"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
	"github.com/robertherbaugh/kudurru/internal/policy"
)

// Source supplies the current policy Index; policy.Source reads it from
// zonecache and policy.Static wraps a fixed one.
type Source interface {
	Index() *policy.Index
}

// Stage implements pipeline.Stage.
type Stage struct {
	src Source
	now func() time.Time
	// Inventory supplies complete immutable snapshots. It is optional for
	// embedders; production always installs the shared inventory holder.
	Inventory interface{ Snapshot() *inventory.Snapshot }
	// Hostnames supplies local DHCP names, sampled once alongside inventory.
	// Alias/dependency requests retain the original client identity.
	Hostnames policy.HostnameResolver
	// FallbackHostnames supplies untrusted asynchronous observations only when
	// neither captured inventory nor local DHCP supplies a client name.
	FallbackHostnames policy.HostnameResolver
	// LeaseMACs supplies this node's live DHCP lease MACs. A lease fills the
	// MAC only when the captured inventory supplied none for the address, and
	// source-bound inventory grants never apply to it (D397).
	LeaseMACs LeaseMACSource
	// Link finds the device behind an IPv6 client, which then gets the names,
	// the MAC and the group of its IPv4 address (D467); nil links nothing.
	Link *clientlink.Linker
	// Capture and CaptureInventory read typed owners from Request.Serving.
	// A captured query never falls back to src or the live inventory holder.
	Capture          func(*pipeline.Request) (*policy.Index, error)
	CaptureInventory func(*pipeline.Request) (*inventory.Snapshot, error)
}

// LeaseMACSource reads committed in-memory DHCP bindings; it must never
// read a store or depend on a leader (dhcpdns.Resolver).
type LeaseMACSource interface {
	LeaseMAC(addr netip.Addr, at time.Time) (string, bool)
}

// New returns the stage. now is the clock for schedules when a request
// has no Received time; nil means time.Now.
func New(src Source, now func() time.Time) *Stage {
	if now == nil {
		now = time.Now
	}
	return &Stage{src: src, now: now}
}

// Name implements pipeline.Stage.
func (s *Stage) Name() string { return "identify" }

// identification pins both membership and policy for the original request.
// Dependent requests inherit this context and never re-identify against a newer
// policy source or a different inventory observation.
type identification struct {
	// membership and index are nil for a device credential that was refused.
	membership *policy.Membership
	index      *policy.Index
	at         time.Time
	once       sync.Once
	decision   *policy.Decision
}

// decide selects the policy once per identification.
func (i *identification) decide() *policy.Decision {
	i.once.Do(func() { i.decision = i.index.Select(i.membership, i.at) })
	return i.decision
}

// Serve implements pipeline.Stage.
func (s *Stage) Serve(req *pipeline.Request, next pipeline.Next) (*pipeline.Response, error) {
	selected, err := s.identify(req)
	if err != nil {
		return nil, err
	}
	if selected != nil {
		// Selection stays at the normal stage: over-limit UDP needs only the
		// bounded membership lookup, never schedule or blocking-policy work.
		req.Policy = selected.decide()
	}
	return next(req)
}

// RateLimitExempt identifies an otherwise rate-limited UDP client early. The
// normal identify position reuses this exact result; no GroupIDs supplied by a
// transport or caller are trusted to grant an exemption.
func (s *Stage) RateLimitExempt(req *pipeline.Request) (bool, error) {
	selected, err := s.identify(req)
	if err != nil || selected == nil {
		return false, err
	}
	return selected.membership.RateLimitExempt(), nil
}

// DeviceVerified verifies the device credential of req early, for the ingress stage,
// and reports whether it is valid; false for a request without one. It fills
// Client.Device against the same captured index that the normal identify position
// then reuses, so one query never mixes two generations.
func (s *Stage) DeviceVerified(req *pipeline.Request) (bool, error) {
	if req.Client.Device == nil {
		return false, nil
	}
	if _, err := s.identify(req); err != nil {
		return false, err
	}
	return req.Client.Device.Verified(), nil
}

// Decide returns the policy decision of req for consumers outside the stage
// order: the log observer, for queries the ingress stage answered itself, and
// the dnstap listeners. It reuses the decision or the identification req
// already has and never sets req.Policy. It returns nil while no policy Index
// is available, or when the serving capture of req fails.
func (s *Stage) Decide(req *pipeline.Request) *policy.Decision {
	if d := policy.FromRequest(req); d != nil {
		return d
	}
	selected, err := s.identify(req)
	if err != nil || selected == nil {
		return nil
	}
	return selected.decide()
}

func (s *Stage) identify(req *pipeline.Request) (*identification, error) {
	if req.Serving != nil && s.Capture == nil {
		return nil, pipeline.ErrServingCapture
	}
	if req.Ctx != nil {
		if selected, ok := req.Ctx.Value(s).(*identification); ok {
			if selected.index == nil {
				return nil, nil // a refused credential stays refused
			}
			req.Client.GroupIDs = selected.membership.GroupIDs
			return selected, nil
		}
	}
	at := req.Received
	if at.IsZero() {
		at = s.now()
	}
	if req.Client.Device != nil {
		return s.identifyDevice(req, at)
	}
	var link clientlink.Link
	if (s.Inventory != nil || s.CaptureInventory != nil || s.Hostnames != nil || s.FallbackHostnames != nil || s.LeaseMACs != nil || s.Link != nil || req.Serving != nil) && !req.Client.IdentityCaptured {
		snapshot, err := s.inventory(req)
		if err != nil {
			return nil, err
		}
		addr := req.Client.Addr.Addr()
		link = s.Link.Link(addr, snapshot, at)
		// Keep even a known-empty lookup pinned across CNAME/prefetch requests.
		req.Client.IdentityCaptured = true
		req.Client.MACs, req.Client.Names, req.Client.Tags = nil, nil, nil
		req.Client.InventorySource = ""
		c := snapshot.Lookup(addr, at)
		if c == nil {
			c = linkedDevice(link, snapshot, at)
		}
		if c != nil {
			req.Client.MACs, req.Client.Names, req.Client.Tags = c.MACs, c.Names(), c.Tags
			req.Client.InventorySource = c.Source
		} else if link.MAC != "" {
			req.Client.MACs = []string{link.MAC}
		}
		if s.Hostnames != nil {
			names := append([]string(nil), req.Client.Names...)
			req.Client.Names = append(names, linkedNames(s.Hostnames, addr, link)...)
		}
		if len(req.Client.Names) == 0 && s.FallbackHostnames != nil {
			req.Client.Names = linkedNames(s.FallbackHostnames, addr, link)
		}
	} else if s.Link != nil {
		// An earlier call captured the identity but found no index to match.
		snapshot, err := s.inventory(req)
		if err != nil {
			return nil, err
		}
		link = s.Link.Link(req.Client.Addr.Addr(), snapshot, at)
	}
	ix, err := s.index(req)
	if err != nil || ix == nil {
		return nil, err
	}
	// The lease fill runs once, with the first identification of the
	// request, and only when the captured index has a ClientGroup mac
	// matcher: a query no mac matcher can select never reads the lease
	// snapshots (D397). An earlier call that captured the identity but
	// returned without an identification (no index yet, or a failed index
	// capture) leaves the fill to the call that identifies; once identified,
	// later calls reuse that identification and never fill again.
	if s.LeaseMACs != nil && req.Client.IdentityCaptured && len(req.Client.MACs) == 0 && ix.MatchesMACs() {
		if mac, ok := s.LeaseMACs.LeaseMAC(req.Client.Addr.Addr(), at); ok {
			req.Client.MACs = []string{mac}
			// Private grants are bound to the source that observed the
			// MAC; a lease MAC is matched only by ClientGroup mac matchers.
			req.Client.InventorySource = ""
		}
	}
	link = s.Link.Resolve(link, ix.LinkCandidates(req.Client.Addr.Addr()), at)
	m := ix.IdentifyLinked(req.Client, link.IPv4, at)
	return s.pin(req, &identification{membership: m, index: ix, at: at}), nil
}

// inventory returns the inventory of the request's captured view, or the live
// one of an embedder without views.
func (s *Stage) inventory(req *pipeline.Request) (*inventory.Snapshot, error) {
	switch {
	case s.CaptureInventory != nil:
		return s.CaptureInventory(req)
	case req.Serving != nil:
		return nil, pipeline.ErrServingCapture
	case s.Inventory != nil:
		return s.Inventory.Snapshot(), nil
	}
	return nil, nil
}

// linkedDevice returns the inventory device of the linked addresses when they
// all name the same one and it has the MAC of the client, else nil.
func linkedDevice(link clientlink.Link, snapshot *inventory.Snapshot, at time.Time) *inventory.Client {
	var found *inventory.Client
	for i, a := range link.IPv4 {
		c := snapshot.Lookup(a, at)
		if c == nil || i > 0 && c != found || !slices.Contains(c.MACs, link.MAC) {
			return nil
		}
		found = c
	}
	return found
}

// linkedNames returns the names of addr, else those of its one linked address.
func linkedNames(names policy.HostnameResolver, addr netip.Addr, link clientlink.Link) []string {
	if out := names.Hostnames(addr); len(out) > 0 || len(link.IPv4) != 1 {
		return out
	}
	return names.Hostnames(link.IPv4[0])
}

// index returns the policy index of req: the captured one of its serving cut, else the
// present one; nil without an error before the first build.
func (s *Stage) index(req *pipeline.Request) (ix *policy.Index, err error) {
	switch {
	case s.Capture != nil:
		if ix, err = s.Capture(req); err != nil {
			return nil, err
		}
	case req.Serving != nil:
		return nil, pipeline.ErrServingCapture
	case s.src != nil:
		ix = s.src.Index()
	}
	if ix == nil && req.Serving != nil {
		return nil, pipeline.ErrServingCapture
	}
	return ix, nil
}

// pin hands selected to the request and to every later call for it.
func (s *Stage) pin(req *pipeline.Request, selected *identification) *identification {
	if selected.membership != nil {
		req.Client.GroupIDs = selected.membership.GroupIDs
	}
	ctx := req.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	req.Ctx = context.WithValue(ctx, s, selected)
	return selected
}

// identifyDevice verifies the credential of req and identifies its device; nil when
// the credential is refused (Client.Device.Denied says why).
//
// A Device that was checked before came with a request that lost its identification
// (a new context), or from the API, where an administrator asks as a device and shows
// no credential. It is resolved again, so that nobody keeps an identity which the
// captured index has no longer, and in a copy, because the other requests that share
// it may be running.
func (s *Stage) identifyDevice(req *pipeline.Request, at time.Time) (*identification, error) {
	c := &req.Client
	c.IdentityCaptured = true
	c.MACs, c.Names, c.Tags, c.GroupIDs, c.ClientID, c.InventorySource = nil, nil, nil, nil, "", ""
	ix, err := s.index(req)
	if err != nil {
		return nil, err
	}
	d := c.Device
	if d.Checked {
		again := *d
		d, c.Device = &again, &again
	}
	switch {
	case d.Cred.Form != 0 || !d.Checked:
		d.Identity, d.Denied = ix.VerifyDevice(d.Cred, at)
	case d.Identity != nil:
		if again, ok := ix.DeviceByID(d.Identity.ID); ok {
			d.Identity = again
		} else {
			d.Identity, d.Denied = nil, pipeline.DeviceUnknown
		}
	}
	d.Checked = true
	if !d.Verified() {
		s.pin(req, &identification{at: at})
		return nil, nil
	}
	c.Names = d.Identity.ClientNames
	return s.pin(req, &identification{membership: ix.IdentifyAt(*c, at), index: ix, at: at}), nil
}
