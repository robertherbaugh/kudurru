package devicegate

import (
	"fmt"
	"math/rand/v2"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"

	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
)

var start = time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)

func query(addr string, d pipeline.Device, at time.Time) *pipeline.Request {
	return &pipeline.Request{Client: pipeline.Client{Addr: netip.AddrPortFrom(netip.MustParseAddr(addr), 5353), Device: &d}, Received: at}
}

func verified(id string) pipeline.Device {
	return pipeline.Device{Checked: true, Identity: &pipeline.DeviceIdentity{ID: id}}
}

func denied(d pipeline.DeviceDenial) pipeline.Device {
	return pipeline.Device{Checked: true, Denied: d}
}

// series returns every sample of c as "name{result}".
func series(t *testing.T, c prometheus.Collector) map[string]float64 {
	t.Helper()
	reg := prometheus.NewPedanticRegistry()
	if err := reg.Register(c); err != nil {
		t.Fatal(err)
	}
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]float64{}
	for _, f := range families {
		for _, m := range f.Metric {
			out[f.GetName()+labels(m)] = m.GetCounter().GetValue()
		}
	}
	return out
}

func labels(m *dto.Metric) string {
	s := ""
	for _, l := range m.Label {
		s += "{" + l.GetName() + "=" + l.GetValue() + "}"
	}
	return s
}

func TestRefusals(t *testing.T) {
	g := New(Options{QPS: 100, Burst: 1000})
	for d, want := range map[pipeline.DeviceDenial]deviceproto.Refusal{
		pipeline.DeviceUnknown: deviceproto.RefusalUnknown, pipeline.DeviceDisabled: deviceproto.RefusalDisabled,
		pipeline.DevicePending: deviceproto.RefusalPending, pipeline.DeviceExpired: deviceproto.RefusalExpired,
		pipeline.DeviceUnavailable: deviceproto.RefusalUnavailable,
	} {
		if v := g.Check(query("192.0.2.1", denied(d), start), false); v != (Verdict{Refuse, want}) {
			t.Errorf("%v: %+v", d, v)
		}
	}
	// Not looked at, or without a reason: never an anonymous query.
	for name, d := range map[string]pipeline.Device{
		"not checked":               {},
		"not checked with identity": {Identity: &pipeline.DeviceIdentity{ID: "abcdefghij23"}},
		"no reason":                 {Checked: true},
		"a reason from the future":  {Checked: true, Denied: pipeline.DeviceUnavailable + 1},
	} {
		if v := g.Check(query("192.0.2.1", d, start), true); v != (Verdict{Refuse, deviceproto.RefusalUnavailable}) {
			t.Errorf("%s: %+v", name, v)
		}
	}
	want := map[string]float64{
		"kudurru_device_auth_total{result=ok}": 0, "kudurru_device_auth_total{result=unknown}": 1, "kudurru_device_auth_total{result=disabled}": 1,
		"kudurru_device_auth_total{result=pending}": 1, "kudurru_device_auth_total{result=expired}": 1, "kudurru_device_auth_total{result=unavailable}": 5,
		"kudurru_device_rate_limited_total": 0,
	}
	if got := series(t, g.Collector()); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("metrics %v, want %v", got, want)
	}
}

func TestDeviceBucket(t *testing.T) {
	g := New(Options{QPS: 2, Burst: 4})
	allow := func(addr, id string, at time.Time) bool {
		v := g.Check(query(addr, verified(id), at), false)
		if v.Action != Allow && v != (Verdict{Refuse, deviceproto.RefusalRateLimited}) {
			t.Fatalf("verdict %+v", v)
		}
		return v.Action == Allow
	}
	for i := range 4 {
		if !allow("192.0.2.1", "a", start) {
			t.Fatalf("query %d of the burst refused", i)
		}
	}
	if allow("198.51.100.1", "a", start) {
		t.Fatal("another address gave the device another bucket")
	}
	if !allow("192.0.2.1", "b", start) {
		t.Fatal("two devices behind one address share a bucket")
	}
	if allow("192.0.2.1", "a", start.Add(400*time.Millisecond)) || !allow("192.0.2.1", "a", start.Add(500*time.Millisecond)) {
		t.Fatal("the bucket does not refill with 2 per second")
	}
	// An older query neither refills nor moves the clock back.
	if allow("192.0.2.1", "a", start) || allow("192.0.2.1", "a", start.Add(900*time.Millisecond)) || !allow("192.0.2.1", "a", start.Add(time.Second)) {
		t.Fatal("an overtaken query changed the refill")
	}
	// An exempt group takes no token, and a request is charged once.
	if v := g.Check(query("192.0.2.1", verified("a"), start.Add(time.Second)), true); v.Action != Allow {
		t.Fatalf("exempt: %+v", v)
	}
	again := query("192.0.2.1", verified("a"), start.Add(2*time.Second))
	for range 10 {
		if v := g.Check(again, false); v.Action != Allow {
			t.Fatalf("a dependent query was charged: %+v", v)
		}
	}
	if !allow("192.0.2.1", "a", start.Add(2*time.Second)) || allow("192.0.2.1", "a", start.Add(2*time.Second)) {
		t.Fatal("ten checks of one request did not take exactly one token")
	}

	// Live limits: a smaller burst cuts what is left, 0 turns the limit off.
	g.SetLimits(1, 0)
	if !allow("192.0.2.1", "b", start.Add(time.Hour)) || allow("192.0.2.1", "b", start.Add(time.Hour)) {
		t.Fatal("a burst below qps does not count as qps")
	}
	g.SetLimits(0, 1000)
	for range 5000 {
		if !allow("192.0.2.1", "a", start) {
			t.Fatal("qps 0 limits")
		}
	}
	if got := series(t, g.Collector()); got["kudurru_device_rate_limited_total"] != 6 {
		t.Fatalf("metrics %v", got)
	}
}

func TestFailuresOfASource(t *testing.T) {
	g := New(Options{QPS: 100, Burst: 100})
	fail := func(addr string, at time.Time) Action {
		return g.Check(query(addr, denied(pipeline.DeviceUnknown), at), false).Action
	}
	for i := range FailuresPerMinute {
		if a := fail("::ffff:192.0.2.1", start.Add(time.Duration(i)*time.Second)); a != Refuse {
			t.Fatalf("failure %d: %v", i+1, a)
		}
	}
	if fail("192.0.2.1", start.Add(59*time.Second)) != Drop {
		t.Fatal("failure 31 in the same minute was answered")
	}
	if fail("192.0.2.2", start) != Refuse {
		t.Fatal("another address pays for it")
	}
	// Neither a valid device nor an unavailable registry on that address is affected.
	for range 100 {
		if v := g.Check(query("192.0.2.1", verified("a"), start.Add(59*time.Second)), false); v.Action != Allow {
			t.Fatalf("a valid device on the same address: %+v", v)
		}
		if v := g.Check(query("203.0.113.9", denied(pipeline.DeviceUnavailable), start), false); v.Action != Refuse {
			t.Fatalf("unavailable was counted as a failure: %+v", v)
		}
	}
	if fail("192.0.2.1", start.Add(time.Minute)) != Refuse {
		t.Fatal("the next minute did not start again")
	}
	// One IPv6 client owns its whole /64.
	for i := range FailuresPerMinute + 1 {
		want := Refuse
		if i == FailuresPerMinute {
			want = Drop
		}
		if a := fail(fmt.Sprintf("2001:db8::%x", i+1), start); a != want {
			t.Fatalf("IPv6 failure %d: %v", i+1, a)
		}
	}
	if fail("2001:db8:0:1::1", start) != Refuse {
		t.Fatal("another /64 pays for it")
	}
	// Checking one request again does not count twice.
	r := query("198.51.100.7", denied(pipeline.DeviceUnknown), start)
	for range 2 * FailuresPerMinute {
		if v := g.Check(r, false); v != (Verdict{Refuse, deviceproto.RefusalUnknown}) {
			t.Fatalf("second look at one request: %+v", v)
		}
	}
}

func TestTablesAreBounded(t *testing.T) {
	g := New(Options{QPS: 1, Burst: 1})
	for i := range MaxEntries + 1000 {
		g.Check(query("192.0.2.1", verified(fmt.Sprint(i)), start), false)
		a := netip.AddrFrom4([4]byte{10, byte(i >> 16), byte(i >> 8), byte(i)}) //nolint:gosec // G115: the low bytes are wanted
		g.Check(query(a.String(), denied(pipeline.DeviceUnknown), start), false)
	}
	if d, f := g.devices.len(), g.failures.len(); d != MaxEntries || f != MaxEntries {
		t.Fatalf("%d devices and %d sources, want %d", d, f, MaxEntries)
	}

	// The entry that was not used for the longest time makes room.
	small := newTable[string, int](2)
	add := func(k string) (n int) {
		small.update(k, func(v *int, _ bool) { *v++; n = *v })
		return n
	}
	add("a")
	add("b")
	add("a")
	add("c") // evicts b
	if add("a") != 3 || add("b") != 1 || add("c") != 1 || small.len() != 2 {
		t.Fatal("the wrong entry was evicted")
	}
}

// The gate is one object for all queries of the process.
func TestConcurrentChecks(t *testing.T) {
	g := New(Options{QPS: 1, Burst: 500})
	var wg sync.WaitGroup
	var mu sync.Mutex
	allowed := 0
	for w := range 8 {
		wg.Go(func() {
			r := rand.New(rand.NewPCG(uint64(w), 1)) //nolint:gosec // G115,G404: a test load
			for range 200 {
				if g.Check(query("192.0.2.1", verified("a"), start), false).Action == Allow {
					mu.Lock()
					allowed++
					mu.Unlock()
				}
				g.Check(query(fmt.Sprintf("10.0.0.%d", r.IntN(250)), denied(pipeline.DeviceUnknown), start), false)
				if r.IntN(50) == 0 {
					g.SetLimits(1, 500)
				}
			}
		})
	}
	wg.Wait()
	if allowed != 500 {
		t.Fatalf("%d of 1600 queries allowed, want the burst of 500", allowed)
	}
}

// Nothing of a device or credential reaches a metric.
func TestMetricsNameNoDevice(t *testing.T) {
	g := New(Options{QPS: 1, Burst: 1})
	for range 3 {
		g.Check(query("192.0.2.1", verified("k7q2mfa5xw3c"), start), false)
	}
	for name := range series(t, g.Collector()) {
		if strings.Contains(name, "k7q2mfa5xw3c") {
			t.Fatalf("series %s names the device", name)
		}
	}
}

func BenchmarkCheck(b *testing.B) {
	g := New(Options{QPS: 100, Burst: 1000})
	r := query("192.0.2.1", verified("k7q2mfa5xw3c"), start)
	b.ReportAllocs()
	for b.Loop() {
		r.Client.Device.Charged = false
		g.Check(r, false)
	}
}
