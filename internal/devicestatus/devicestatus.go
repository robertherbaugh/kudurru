// Package devicestatus keeps what this node knows about managed devices: when it saw
// one last and what its agent reported (dev-docs/device-agent.md 9.1). It stays in
// memory and is saved to local.db now and then; it never enters the object store,
// where every commit prepares the whole serving image. The other nodes read it over
// the internal listener (internalapi.PathDevices).
//
// Everything a device reports is its own claim. Nothing here decides whether a
// device may resolve names. The package never imports internal/license or ee/.
package devicestatus

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/store/localdb"
)

const (
	// BlobName is the blob in local.db.
	BlobName = "devices.status.v1"
	// SaveEvery is how often the caller saves; a crash loses at most this much.
	SaveEvery = 5 * time.Minute
	// TouchEvery is the resolution of Entry.LastSeen: queries that follow sooner cost
	// one map read and change nothing.
	TouchEvery = 10 * time.Second
	// KeepRemoved is how long the entry of a removed device stays.
	KeepRemoved = 24 * time.Hour
	// MaxGaps is the number of gaps kept per device; the oldest go first.
	MaxGaps = 20
	// MaxTamper is the number of tamper events kept per device; the oldest go first.
	MaxTamper = 20
)

// Entry is what one node knows about one device.
type Entry struct {
	// ID is the device ID.
	ID string `json:"id"`
	// LastSeen is the time of the last verified query or request.
	LastSeen time.Time `json:"lastSeen"`
	// Address is where it came from; empty while devices.recordAddress is off.
	Address string `json:"address,omitempty"`
	// Transport is doh or doh3, from the last query; empty when this node has seen
	// only the agent API.
	Transport string `json:"transport,omitempty"`
	// OutsideSeen is the last time the device came from an address that is not
	// private, or reported that it is protected through a public endpoint: the proof
	// that such an endpoint works. The report counts because a proxy or the port
	// forwarding of a container can hide the address. It is kept also while addresses
	// are not recorded; zero for never.
	OutsideSeen time.Time `json:"outsideSeen,omitzero"`
	// ReportedAt is the time of the last report, zero without one.
	ReportedAt time.Time `json:"reportedAt,omitzero"`
	// Report is the last report; nil without one. An agent reports each gap and each
	// tamper event once, so Gaps and Tamper hold those of earlier reports as well,
	// oldest first, up to MaxGaps and MaxTamper.
	Report *deviceproto.Status `json:"report,omitempty"`
}

// Options configures a Registry.
type Options struct {
	// RecordAddress returns the setting devices.recordAddress. While it is false no
	// address is kept, and those already kept are removed at the next Touch, Snapshot
	// or Save. nil means true.
	RecordAddress func() bool
	// Public reports whether the endpoint with this ID is for devices outside of the
	// network. nil means that none is.
	Public func(endpoint string) bool
}

// Registry is the status of all devices on this node. It is safe for concurrent
// use.
type Registry struct {
	record func() bool
	public func(endpoint string) bool

	mu        sync.RWMutex
	entries   map[string]*Entry
	addresses bool   // an entry may have an address
	changes   uint64 // counts every change
	saved     uint64 // changes at the last successful Save
}

// New returns an empty registry.
func New(opts Options) *Registry {
	r := &Registry{record: opts.RecordAddress, public: opts.Public, entries: map[string]*Entry{}}
	if r.record == nil {
		r.record = func() bool { return true }
	}
	return r
}

// Touch notes a verified query or a verified request to the agent API. transport is
// pipeline.Proto.String of the query (doh or doh3) and empty for the agent API,
// which leaves an earlier value. It is called for every query of a device and must
// stay cheap: within TouchEvery of the last change it changes nothing, unless the
// address or the transport changed.
func (r *Registry) Touch(id string, addr netip.Addr, transport string, now time.Time) {
	record := r.record()
	address := ""
	if record && addr.IsValid() {
		address = addr.Unmap().WithZone("").String()
	}
	r.mu.RLock()
	e := r.entries[id]
	fresh := e != nil && e.Address == address && (transport == "" || e.Transport == transport) && !now.Before(e.LastSeen) && now.Sub(e.LastSeen) < TouchEvery
	r.mu.RUnlock()
	if fresh {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !record {
		r.dropAddresses()
	}
	e = r.entry(id)
	e.LastSeen, e.Address = now.UTC(), address
	r.addresses = r.addresses || address != ""
	if transport != "" {
		e.Transport = transport
	}
	if outside(addr) {
		e.OutsideSeen = e.LastSeen
	}
	r.changes++
}

// Report stores a report that was validated and is of the device id. The caller has
// applied the limit of deviceproto.StatusSpacingSeconds.
func (r *Registry) Report(id string, report deviceproto.Status, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.entry(id)
	at := now.UTC()
	// The report that arrives last counts, also after the clock was put back.
	e.Report, e.ReportedAt = join(e.Report, &report), at
	if e.LastSeen.Before(at) {
		e.LastSeen = at
	}
	if report.Protection == deviceproto.ProtectionProtected && r.public != nil && r.public(report.Endpoint) {
		e.OutsideSeen = at
	}
	r.changes++
}

// entry returns the entry of a device and creates it. The caller holds mu.
func (r *Registry) entry(id string) *Entry {
	e := r.entries[id]
	if e == nil {
		e = &Entry{ID: id}
		r.entries[id] = e
	}
	return e
}

// dropAddresses removes every address, after devices.recordAddress was turned off.
// The caller holds mu.
func (r *Registry) dropAddresses() {
	if !r.addresses {
		return
	}
	for _, e := range r.entries {
		e.Address = ""
	}
	r.addresses = false
	r.changes++
}

// Snapshot returns a copy of all entries in the order of their ID.
func (r *Registry) Snapshot() []Entry {
	entries, _ := r.snapshot()
	return entries
}

func (r *Registry) snapshot() ([]Entry, uint64) {
	record := r.record()
	r.mu.Lock()
	defer r.mu.Unlock()
	if !record {
		r.dropAddresses()
	}
	out := make([]Entry, 0, len(r.entries))
	for _, e := range r.entries {
		out = append(out, e.clone())
	}
	slices.SortFunc(out, func(a, b Entry) int { return strings.Compare(a.ID, b.ID) })
	return out, r.changes
}

// Forget removes the entry of a device at once, after it was revoked on this node.
func (r *Registry) Forget(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.entries[id]; ok {
		delete(r.entries, id)
		r.changes++
	}
}

// Prune removes the entries whose device known does not have and that were last seen
// more than KeepRemoved ago. known must not call the registry.
func (r *Registry) Prune(known func(id string) bool, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, e := range r.entries {
		if now.Sub(e.LastSeen) > KeepRemoved && !known(id) {
			delete(r.entries, id)
			r.changes++
		}
	}
}

// document is the content of the blob.
type document struct {
	Devices []Entry `json:"devices"`
}

// Load reads the saved entries at start and merges them with those that Touch and
// Report added meanwhile. A missing blob is no error; a blob that cannot be read is
// one, and leaves the registry as it is.
func (r *Registry) Load(ctx context.Context, blobs localdb.BlobStore) error {
	blob, err := blobs.GetBlob(ctx, BlobName)
	if errors.Is(err, localdb.ErrNoBlob) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("devicestatus: read the saved status: %w", err)
	}
	var doc document
	if err := json.Unmarshal(blob.Data, &doc); err != nil {
		return fmt.Errorf("devicestatus: the saved status is damaged: %w", err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, saved := range doc.Devices {
		if !devicecred.ValidID(saved.ID) {
			continue
		}
		if e := r.entries[saved.ID]; e != nil {
			saved = saved.Merge(*e)
		}
		saved = saved.clone()
		r.entries[saved.ID] = &saved
		r.addresses = r.addresses || saved.Address != ""
	}
	r.changes++
	return nil
}

// Save writes all entries when something changed since the last successful Save. The
// caller runs it every SaveEvery and once at shutdown.
func (r *Registry) Save(ctx context.Context, blobs localdb.BlobStore) error {
	entries, changes := r.snapshot()
	r.mu.RLock()
	unchanged := changes == r.saved
	r.mu.RUnlock()
	if unchanged {
		return nil
	}
	data, err := json.Marshal(document{Devices: entries})
	if err != nil {
		return fmt.Errorf("devicestatus: encode the status: %w", err)
	}
	if err := blobs.PutBlob(ctx, BlobName, data); err != nil {
		return fmt.Errorf("devicestatus: save the status: %w", err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.saved = max(r.saved, changes)
	return nil
}

// Merge combines what two nodes, or one node at two times, know about the same
// device: the newest sighting with its address and transport, the newest report, and
// the gaps and tamper events of both, because an agent sends each of them once and to
// one node. Neither argument is changed; the result shares nothing with them that
// anybody modifies.
func (e Entry) Merge(other Entry) Entry {
	out, older := e, other
	if other.LastSeen.After(e.LastSeen) {
		out, older = other, e
	}
	if out.Transport == "" {
		out.Transport = older.Transport
	}
	if older.OutsideSeen.After(out.OutsideSeen) {
		out.OutsideSeen = older.OutsideSeen
	}
	newest, second := e, other
	if other.Report != nil && (e.Report == nil || other.ReportedAt.After(e.ReportedAt)) {
		newest, second = other, e
	}
	out.ReportedAt, out.Report = newest.ReportedAt, nil
	if newest.Report != nil {
		out.Report = join(second.Report, newest.Report)
	}
	return out
}

// join returns a copy of the newer report that also has the gaps and tamper events
// of the older one, which may be nil.
func join(older, newer *deviceproto.Status) *deviceproto.Status {
	report := *newer
	report.Endpoints = append([]deviceproto.EndpointStatus{}, report.Endpoints...)
	var gaps []deviceproto.Gap
	var tamper []deviceproto.Tamper
	if older != nil {
		gaps, tamper = older.Gaps, older.Tamper
	}
	report.Gaps = last(MaxGaps, func(a, b deviceproto.Gap) int {
		return cmp.Or(a.From.Time().Compare(b.From.Time()), a.To.Time().Compare(b.To.Time()), cmp.Compare(a.Reason, b.Reason))
	}, gaps, report.Gaps)
	report.Tamper = last(MaxTamper, func(a, b deviceproto.Tamper) int {
		return cmp.Or(a.At.Time().Compare(b.At.Time()), cmp.Compare(a.Kind, b.Kind))
	}, tamper, report.Tamper)
	return &report
}

// last joins two lists in the order of compare, each entry once: a report whose
// answer was lost is sent again. Only the newest limit entries stay.
func last[T any](limit int, compare func(a, b T) int, a, b []T) []T {
	all := append(append([]T{}, a...), b...)
	slices.SortStableFunc(all, compare)
	all = slices.CompactFunc(all, func(a, b T) bool { return compare(a, b) == 0 })
	return all[max(len(all)-limit, 0):]
}

// clone detaches the report, and gives empty lists instead of nil ones.
func (e Entry) clone() Entry {
	if e.Report != nil {
		e.Report = join(nil, e.Report)
	}
	return e
}

// shared is the range that carriers and VPNs such as Tailscale use between their
// customers (RFC 6598). A device that arrives from there came through a VPN and does
// not prove that the public endpoint works.
var shared = netip.MustParsePrefix("100.64.0.0/10")

// outside reports whether an address is not private.
func outside(addr netip.Addr) bool {
	addr = addr.Unmap()
	return addr.IsValid() && addr.IsGlobalUnicast() && !addr.IsPrivate() && !shared.Contains(addr)
}
