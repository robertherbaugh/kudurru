package devicestatus

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/store/localdb"
)

const (
	idA = "aaaaaaaaaaaa"
	idB = "bbbbbbbbbbbb"
)

var (
	start  = time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	inside = netip.MustParseAddr("192.168.1.20")
	public = netip.MustParseAddr("8.8.4.4")
)

// blobs is a BlobStore in memory.
type blobs struct {
	data   map[string][]byte
	writes int
	err    error
}

func (b *blobs) PutBlob(_ context.Context, name string, data []byte) error {
	if b.err != nil {
		return b.err
	}
	if b.data == nil {
		b.data = map[string][]byte{}
	}
	b.data[name] = append([]byte{}, data...)
	b.writes++
	return nil
}

func (b *blobs) GetBlob(_ context.Context, name string) (localdb.Blob, error) {
	data, ok := b.data[name]
	switch {
	case b.err != nil:
		return localdb.Blob{}, b.err
	case !ok:
		return localdb.Blob{}, localdb.ErrNoBlob
	}
	return localdb.Blob{Name: name, Data: data}, nil
}

func report(protection deviceproto.Protection, gaps ...deviceproto.Gap) deviceproto.Status {
	return deviceproto.Status{
		AgentVersion: "1.0.0", OSVersion: "Debian 12", Protection: protection, Reason: deviceproto.ReasonNone,
		Strict: deviceproto.StrictOff, Endpoints: []deviceproto.EndpointStatus{}, Gaps: gaps, Tamper: []deviceproto.Tamper{},
	}
}

func gap(minute int) deviceproto.Gap {
	from := start.Add(time.Duration(minute) * time.Minute)
	return deviceproto.Gap{From: deviceproto.NewTime(from), To: deviceproto.NewTime(from.Add(30 * time.Second)), Reason: deviceproto.ReasonNoNetwork}
}

func only(t *testing.T, r *Registry) Entry {
	t.Helper()
	all := r.Snapshot()
	if len(all) != 1 {
		t.Fatalf("%d entries", len(all))
	}
	return all[0]
}

func TestTouch(t *testing.T) {
	r := New(Options{})
	r.Touch(idA, inside, "doh", start)
	changes := r.changes
	r.Touch(idA, inside, "doh", start.Add(TouchEvery-time.Second))
	if r.changes != changes || !only(t, r).LastSeen.Equal(start) {
		t.Error("a query within TouchEvery changed the entry")
	}
	r.Touch(idA, netip.MustParseAddr("::ffff:192.168.1.21"), "doh3", start.Add(time.Second))
	if e := only(t, r); e.Address != "192.168.1.21" || e.Transport != "doh3" || !e.LastSeen.Equal(start.Add(time.Second)) || !e.OutsideSeen.IsZero() {
		t.Errorf("after a change of the address: %+v", e)
	}
	r.Touch(idA, public, "", start.Add(time.Minute))
	if e := only(t, r); e.Transport != "doh3" || !e.OutsideSeen.Equal(start.Add(time.Minute)) || e.Address != "8.8.4.4" {
		t.Errorf("after a request to the agent API: %+v", e)
	}
	r.Touch(idA, inside, "doh", start.Add(2*time.Minute))
	if e := only(t, r); !e.OutsideSeen.Equal(start.Add(time.Minute)) {
		t.Errorf("the sighting from outside was lost: %+v", e)
	}
	// An enrollment is followed by the first query at once, and that says how it came.
	other := New(Options{})
	other.Touch(idA, inside, "", start)
	other.Touch(idA, inside, "doh", start.Add(time.Millisecond))
	other.Touch(idA, inside, "", start.Add(2*time.Millisecond))
	if e := only(t, other); e.Transport != "doh" {
		t.Errorf("a query right after a request to the agent API: %+v", e)
	}
	// The clock was put back: the entry follows it instead of standing still.
	r.Touch(idA, inside, "doh", start.Add(-time.Hour))
	if e := only(t, r); !e.LastSeen.Equal(start.Add(-time.Hour)) {
		t.Errorf("after the clock was put back: %+v", e)
	}
}

func TestOutside(t *testing.T) {
	for addr, want := range map[string]bool{
		"8.8.4.4": true, "2001:4860:4860::8888": true, "::ffff:8.8.4.4": true,
		"10.0.0.1": false, "192.168.1.1": false, "fd00::1": false, "fe80::1": false, "169.254.1.1": false,
		"127.0.0.1": false, "::1": false, "100.64.0.1": false, "100.127.255.255": false, "::ffff:10.0.0.1": false, "0.0.0.0": false,
	} {
		if got := outside(netip.MustParseAddr(addr)); got != want {
			t.Errorf("outside(%s) = %t", addr, got)
		}
	}
	if outside(netip.Addr{}) {
		t.Error("no address is outside")
	}
}

// TestRecordAddress: with devices.recordAddress off nothing keeps an address, also
// not one from before, while the time of the last sighting from outside stays.
func TestRecordAddress(t *testing.T) {
	record := true
	r := New(Options{RecordAddress: func() bool { return record }})
	r.Touch(idA, public, "doh", start)
	r.Touch(idB, inside, "doh", start)
	record = false
	r.Touch(idB, inside, "doh", start.Add(time.Second))
	for _, e := range r.Snapshot() {
		if e.Address != "" {
			t.Errorf("%s still has an address", e.ID)
		}
	}
	if e := r.Snapshot()[0]; !e.OutsideSeen.Equal(start) {
		t.Errorf("outsideSeen = %v", e.OutsideSeen)
	}
	// Without an address the resolution still holds.
	changes := r.changes
	r.Touch(idB, public, "doh", start.Add(2*time.Second))
	if r.changes != changes {
		t.Error("a query within TouchEvery changed the entry")
	}
	record = true
	r.Touch(idA, public, "doh", start.Add(time.Minute))
	record = false
	store := &blobs{}
	if err := r.Save(context.Background(), store); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(store.data[BlobName]), "8.8.4.4") {
		t.Errorf("the address was saved: %s", store.data[BlobName])
	}
}

func TestReport(t *testing.T) {
	r := New(Options{})
	r.Report(idA, report(deviceproto.ProtectionProtected, gap(1), gap(2)), start)
	r.Report(idA, report(deviceproto.ProtectionProtected, gap(1), gap(2)), start.Add(time.Minute)) // sent again
	r.Report(idA, report(deviceproto.ProtectionBlocked, gap(3)), start.Add(2*time.Minute))
	e := only(t, r)
	if !reflect.DeepEqual(e.Report.Gaps, []deviceproto.Gap{gap(1), gap(2), gap(3)}) {
		t.Errorf("gaps %+v", e.Report.Gaps)
	}
	if e.Report.Protection != deviceproto.ProtectionBlocked || !e.ReportedAt.Equal(start.Add(2*time.Minute)) || !e.LastSeen.Equal(e.ReportedAt) {
		t.Errorf("entry %+v", e)
	}
	for i := range 40 {
		r.Report(idA, report(deviceproto.ProtectionProtected, gap(10+i)), start.Add(time.Hour))
	}
	if gaps := only(t, r).Report.Gaps; len(gaps) != MaxGaps || gaps[0] != gap(30) || gaps[MaxGaps-1] != gap(49) {
		t.Errorf("%d gaps, from %+v", len(gaps), gaps[0])
	}
	// The newest report counts by arrival, also after the clock was put back.
	r.Report(idA, report(deviceproto.ProtectionPaused), start)
	if e := only(t, r); e.Report.Protection != deviceproto.ProtectionPaused || !e.ReportedAt.Equal(start) {
		t.Errorf("after the clock was put back: %+v", e)
	}
	// A caller cannot reach into the registry.
	only(t, r).Report.Gaps[0] = gap(0)
	if only(t, r).Report.Gaps[0] == gap(0) {
		t.Error("Snapshot shares its lists with the registry")
	}
}

func TestTamper(t *testing.T) {
	event := func(minute int, kind deviceproto.TamperKind) deviceproto.Tamper {
		return deviceproto.Tamper{At: deviceproto.NewTime(start.Add(time.Duration(minute) * time.Minute)), Kind: kind}
	}
	a, b := report(deviceproto.ProtectionProtected), report(deviceproto.ProtectionProtected)
	a.Tamper = []deviceproto.Tamper{event(1, deviceproto.TamperDNSSettingsChanged), event(2, deviceproto.TamperDNSSettingsChanged)}
	b.Tamper = []deviceproto.Tamper{event(0, deviceproto.TamperDNSSettingsChanged), event(2, deviceproto.TamperDNSSettingsChanged)}
	merged := Entry{ID: idA, Report: &a, ReportedAt: start}.Merge(Entry{ID: idA, Report: &b, ReportedAt: start.Add(time.Second)})
	if len(merged.Report.Tamper) != 3 || merged.Report.Tamper[0] != event(0, deviceproto.TamperDNSSettingsChanged) {
		t.Errorf("tamper %+v", merged.Report.Tamper)
	}
}

func TestMerge(t *testing.T) {
	first, second := report(deviceproto.ProtectionProtected, gap(1)), report(deviceproto.ProtectionUnprotected, gap(2))
	a := Entry{ID: idA, LastSeen: start, Address: "192.168.1.20", Transport: "doh", OutsideSeen: start.Add(-time.Hour), ReportedAt: start.Add(time.Minute), Report: &first}
	b := Entry{ID: idA, LastSeen: start.Add(time.Second), Address: "10.0.0.1", OutsideSeen: start.Add(-time.Minute), ReportedAt: start, Report: &second}
	want := Entry{ID: idA, LastSeen: b.LastSeen, Address: "10.0.0.1", Transport: "doh", OutsideSeen: b.OutsideSeen, ReportedAt: a.ReportedAt}
	for _, got := range []Entry{a.Merge(b), b.Merge(a)} {
		if got.Report.Protection != deviceproto.ProtectionProtected || !reflect.DeepEqual(got.Report.Gaps, []deviceproto.Gap{gap(1), gap(2)}) {
			t.Errorf("report %+v", got.Report)
		}
		got.Report = nil
		if got != want {
			t.Errorf("got %+v, want %+v", got, want)
		}
	}
	if len(first.Gaps) != 1 || len(second.Gaps) != 1 {
		t.Error("Merge changed its arguments")
	}
	b.Report, b.ReportedAt = nil, time.Time{}
	if got := b.Merge(a); got.Report == nil || !got.ReportedAt.Equal(a.ReportedAt) {
		t.Errorf("a node without a report hides that of another: %+v", got)
	}
	if got := b.Merge(b); got.Report != nil {
		t.Errorf("a report out of nothing: %+v", got)
	}
}

func TestSaveAndLoad(t *testing.T) {
	ctx, store := context.Background(), &blobs{}
	r := New(Options{})
	if err := r.Load(ctx, store); err != nil {
		t.Fatalf("a missing blob: %v", err)
	}
	r.Touch(idA, public, "doh", start)
	r.Report(idA, report(deviceproto.ProtectionProtected, gap(1)), start)
	store.err = errors.New("disk full")
	if err := r.Save(ctx, store); !errors.Is(err, store.err) {
		t.Fatalf("Save hides the error: %v", err)
	}
	store.err = nil
	for range 3 {
		if err := r.Save(ctx, store); err != nil {
			t.Fatal(err)
		}
	}
	if store.writes != 1 {
		t.Errorf("%d writes, want 1: once after the failure, none without a change", store.writes)
	}

	// The next process has seen the device before Load ran.
	next := New(Options{})
	next.Touch(idA, inside, "doh3", start.Add(time.Hour))
	next.Report(idA, report(deviceproto.ProtectionUnprotected, gap(2)), start.Add(time.Hour))
	next.Touch(idB, inside, "doh", start)
	if err := next.Load(ctx, store); err != nil {
		t.Fatal(err)
	}
	all := next.Snapshot()
	if len(all) != 2 || all[0].ID != idA || all[0].Address != inside.String() || !all[0].OutsideSeen.Equal(start) ||
		all[0].Report.Protection != deviceproto.ProtectionUnprotected || len(all[0].Report.Gaps) != 2 {
		t.Errorf("after Load: %+v", all)
	}
	if err := next.Save(ctx, store); err != nil || store.writes != 2 {
		t.Errorf("%d writes, %v", store.writes, err)
	}

	store.data[BlobName] = []byte(`{"devices":[{"id":"../../x"},{"id":"` + idB + `"}]}`)
	odd := New(Options{})
	if err := odd.Load(ctx, store); err != nil || len(odd.Snapshot()) != 1 {
		t.Errorf("a malformed ID: %v, %+v", err, odd.Snapshot())
	}
	store.data[BlobName] = []byte(`{"devices":[{`)
	if err := next.Load(ctx, store); err == nil || len(next.Snapshot()) != 2 {
		t.Errorf("a damaged blob: %v, %d entries", err, len(next.Snapshot()))
	}
}

func TestForgetAndPrune(t *testing.T) {
	r := New(Options{})
	r.Touch(idA, inside, "doh", start)
	r.Touch(idB, inside, "doh", start)
	r.Forget(idB)
	r.Forget(idB)
	if only(t, r).ID != idA {
		t.Fatal("Forget removed the wrong entry")
	}
	r.Touch(idB, inside, "doh", start)
	known := func(id string) bool { return id == idA }
	r.Prune(known, start.Add(KeepRemoved))
	if len(r.Snapshot()) != 2 {
		t.Error("an entry went before KeepRemoved")
	}
	r.Prune(known, start.Add(KeepRemoved+time.Second))
	if only(t, r).ID != idA {
		t.Error("Prune removed a device that exists")
	}
}

func TestConcurrentUse(t *testing.T) {
	r, store := New(Options{}), &blobs{}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			id := fmt.Sprintf("%012s", strings.Repeat("a", i+1))
			id = strings.ReplaceAll(id, " ", "b")
			for n := range 200 {
				now := start.Add(time.Duration(n) * time.Minute)
				r.Touch(id, inside, "doh", now)
				r.Report(id, report(deviceproto.ProtectionProtected, gap(n)), now)
				_ = r.Snapshot()
			}
		})
	}
	wg.Go(func() {
		for range 50 {
			if err := r.Save(context.Background(), store); err != nil {
				t.Error(err)
			}
		}
	})
	wg.Wait()
	if len(r.Snapshot()) != 8 {
		t.Errorf("%d entries", len(r.Snapshot()))
	}
}

// BenchmarkTouch is a query within TouchEvery of the last change; Touch runs for
// every query of a device.
func BenchmarkTouch(b *testing.B) {
	r := New(Options{})
	r.Touch(idA, inside, "doh", start)
	b.ReportAllocs()
	for b.Loop() {
		r.Touch(idA, inside, "doh", start.Add(time.Second))
	}
}
