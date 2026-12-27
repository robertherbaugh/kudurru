package sqlitelog

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/internal/pipeline"
	"github.com/robertherbaugh/kudurru/internal/querylog"
)

func device(name string) evOpt { return withClientName(querylog.DeviceNamePrefix + name) }

func blockedAd() evOpt {
	return func(e *querylog.Event) { withStatus(pipeline.StatusBlockedList)(e); withList("oisd", "||x^")(e) }
}

// devicesSeeded is one day of two enrolled devices and two other clients:
// danas-laptop from three addresses (one IPv6) over a derived day, derived
// hours and the current minute, sams-laptop from an address danas-laptop
// used too, and that address itself as a client without enrollment.
func devicesSeeded(t *testing.T, mutate ...func(*Options)) *Writer {
	t.Helper()
	w, fc := newWriter(t, t0.Add(-3*time.Hour), mutate...)
	at := func(h, m, s int) time.Time { return time.Date(2026, 10, 11, h, m, s, 0, time.UTC) }
	yesterday := t0.Add(-26 * time.Hour)
	evs := []*querylog.Event{
		event(yesterday, "192.0.2.10", "a.example", device("danas-laptop"), withGroup("home/kids")),
		event(at(9, 10, 0), "192.0.2.10", "a.example", device("sams-laptop"), withGroup("default/default")),
		event(at(9, 10, 1), "192.0.2.10", "a.example"),
		event(at(9, 10, 2), "192.0.2.10", "b.example"),
		event(at(10, 20, 0), "198.51.100.7", "ads.example", device("danas-laptop"), blockedAd(), withGroup("home/kids")),
		event(at(10, 20, 1), "198.51.100.7", "a.example", device("danas-laptop"), withGroup("home/kids")),
		event(at(11, 40, 0), "192.0.2.20", "a.example", withClientName("tablet"), withGroup("home/kids")),
		event(at(12, 0, 10), "2001:db8::7", "a.example", device("danas-laptop"), withGroup("home/teens")),
	}
	for i, ev := range evs {
		ev.ID, ev.Policy = uint64(i+1), "home/kids"
		if ev.Time.After(fc.Now()) {
			fc.SetTime(ev.Time)
			if err := w.Maintain(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		mustWrite(t, w, ev)
	}
	fc.SetTime(at(12, 0, 30))
	if err := w.Maintain(context.Background()); err != nil {
		t.Fatal(err)
	}
	return w
}

// TestDeviceIsOneClient: two addresses of one device are one client and two
// devices behind one address are two, in every ranking, count and series
// (dev-docs/device-agent.md 9.2).
func TestDeviceIsOneClient(t *testing.T) {
	r, ctx := devicesSeeded(t).Reader(), context.Background()

	top, err := r.TopClients(ctx, TopQuery{Window: allTime})
	if err != nil {
		t.Fatal(err)
	}
	if got := keys(top.Items); !reflect.DeepEqual(got, []string{"device:danas-laptop=3", "192.0.2.10=2", "device:sams-laptop=1", "192.0.2.20=1"}) {
		t.Fatalf("top clients %v", got)
	}
	dana := top.Items[0]
	if dana.Total != 4 || dana.Blocked != 1 || dana.Name != "" || dana.Group != "home/teens" || dana.LastSeen == nil || !dana.LastSeen.Equal(time.Date(2026, 10, 11, 12, 0, 10, 0, time.UTC)) {
		t.Errorf("the roaming device %+v, last seen %v", dana, dana.LastSeen)
	}
	if tablet := top.Items[3]; tablet.Name != "tablet" || tablet.Group != "home/kids" {
		t.Errorf("another client %+v", tablet)
	}
	if top, err = r.TopClients(ctx, TopQuery{Window: allTime, Blocked: true}); err != nil || !reflect.DeepEqual(keys(top.Items), []string{"device:danas-laptop=1"}) {
		t.Errorf("top blocked clients %+v, %v", top, err)
	}

	sum, err := r.Summary(ctx, SummaryQuery{Window: allTime})
	if err != nil {
		t.Fatal(err)
	}
	if sum.Clients.Active != 4 || sum.Clients.Total != 4 {
		t.Errorf("active %d, known %d, want 4 and 4", sum.Clients.Active, sum.Clients.Total)
	}

	series, err := r.ClientTimeseries(ctx, ClientTimeseriesQuery{Window: Window{From: t0.Add(-3 * time.Hour), Until: t0.Add(time.Minute)}, Step: time.Hour, N: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(series.Clients, []ClientKey{{Key: "device:danas-laptop"}, {Key: "other"}}) {
		t.Fatalf("series of %+v", series.Clients)
	}
	for i, want := range [][]int64{{0, 3}, {2, 0}, {0, 1}, {1, 0}} {
		if !reflect.DeepEqual(series.Points[i].Counts, want) {
			t.Errorf("hour %d: %v, want %v", i, series.Points[i].Counts, want)
		}
	}

	st, err := r.PolicyStats(ctx, "home/kids", allTime, 10)
	if err != nil {
		t.Fatal(err)
	}
	if want := []PolicyClient{{Key: "device:danas-laptop", Count: 4}, {Key: "192.0.2.10", Count: 2}, {Key: "192.0.2.20", Name: "tablet", Count: 1}, {Key: "device:sams-laptop", Count: 1}}; !reflect.DeepEqual(st.TopClients, want) {
		t.Errorf("top clients of the policy %+v", st.TopClients)
	}

	seen, err := r.ClientsSeenByGroup(ctx, allTime.From)
	if err != nil || !reflect.DeepEqual(seen, map[string]int{"home/kids": 2, "home/teens": 1, "default/default": 1}) {
		t.Errorf("seen by group %v, %v", seen, err)
	}
}

// TestDeviceAcrossNodes: the shards of two nodes that each saw the device
// from another address count it once.
func TestDeviceAcrossNodes(t *testing.T) {
	var active, known Distinct
	for _, ip := range []string{"192.0.2.10", "198.51.100.7"} {
		w, _ := newWriter(t, t0)
		mustWrite(t, w, event(t0, ip, "a.example", device("danas-laptop")), event(t0, "192.0.2.20", "a.example", device("sams-laptop")), event(t0, ip, "a.example"))
		sh, err := w.Reader().SummaryShard(context.Background(), SummaryQuery{Window: Window{From: t0.Add(-time.Hour), Until: t0.Add(time.Minute)}})
		if err != nil {
			t.Fatal(err)
		}
		if sh.Clients.Active != 3 || sh.Clients.Total != 3 {
			t.Errorf("one node: active %d, known %d, want 3 and 3", sh.Clients.Active, sh.Clients.Total)
		}
		active.Merge(sh.ActiveClients)
		known.Merge(sh.KnownClients)
	}
	// Two devices, and the two addresses as clients of their own.
	for what, d := range map[string]*Distinct{"active": &active, "known": &known} {
		if n, approx := d.Count(); n != 4 || approx {
			t.Errorf("%s: %d clients over both nodes, want 4", what, n)
		}
	}
}

// TestDeviceBeyondTheCutOff: a device that has more addresses than the
// ranking has places is ranked by all of its queries.
func TestDeviceBeyondTheCutOff(t *testing.T) {
	w, _ := newWriter(t, t0)
	var evs []*querylog.Event
	for i := range 40 {
		evs = append(evs, event(t0, fmt.Sprintf("192.0.2.%d", i+1), "a.example", device("danas-laptop")))
		if i < 30 {
			evs = append(evs, event(t0, "198.51.100.1", "a.example"), event(t0, "198.51.100.2", "a.example"))
		}
	}
	mustWrite(t, w, evs...)
	win := Window{From: t0.Add(-time.Hour), Until: t0.Add(time.Minute)}
	top, err := w.Reader().TopClients(context.Background(), TopQuery{Window: win, N: 2})
	if err != nil || !reflect.DeepEqual(keys(top.Items), []string{"device:danas-laptop=40", "198.51.100.1=30"}) {
		t.Fatalf("top 2: %v, %v", keys(top.Items), err)
	}
}

// TestDevicePseudonymsInTheLog: under the pseudonym mode a device stays one
// client although neither its name nor its address is stored.
func TestDevicePseudonymsInTheLog(t *testing.T) {
	p, err := querylog.NewPrivacy(querylog.PrivacyOptions{Mode: querylog.PrivacyAnonymizeClient, Pseudonym: true})
	if err != nil {
		t.Fatal(err)
	}
	w, _ := newWriter(t, t0, func(o *Options) { o.Privacy = querylog.PrivacyAnonymizeClient })
	for _, ev := range []*querylog.Event{
		event(t0, "192.0.2.10", "a.example", device("danas-laptop")), event(t0, "198.51.100.7", "a.example", device("danas-laptop")),
		event(t0, "192.0.2.10", "a.example", device("sams-laptop")),
	} {
		if !p.Apply(ev) {
			t.Fatal("not logged")
		}
		mustWrite(t, w, ev)
	}
	top, err := w.Reader().TopClients(context.Background(), TopQuery{Window: Window{From: t0.Add(-time.Hour), Until: t0.Add(time.Minute)}})
	if err != nil || len(top.Items) != 2 || top.Items[0].Count != 2 || top.Items[1].Count != 1 {
		t.Fatalf("clients %+v, %v", top.Items, err)
	}
}

// BenchmarkClientsByDevice measures what looking for devices costs: the
// dictionary of a server with 50,000 clients, without and with enrolled
// ones (go test -bench ClientsByDevice ./internal/querylog/sqlitelog).
func BenchmarkClientsByDevice(b *testing.B) {
	for _, devices := range []int{0, 1000} {
		w, _ := newWriter(b, t0)
		const n = 50_000
		evs := make([]*querylog.Event, 0, 1000)
		for i := range n {
			ev := event(t0, fmt.Sprintf("10.%d.%d.%d", i>>16, i>>8&255, i&255), "a.example")
			if i < devices*3 {
				device(fmt.Sprintf("laptop-%d", i%devices))(ev)
			}
			if evs = append(evs, ev); len(evs) == cap(evs) {
				mustWrite(b, w, evs...)
				evs = evs[:0]
			}
		}
		if err := w.Flush(context.Background()); err != nil {
			b.Fatal(err)
		}
		win := Window{From: t0.Add(-time.Hour), Until: t0.Add(time.Minute)}
		b.Run(fmt.Sprintf("devices=%d", devices), func(b *testing.B) {
			for range b.N {
				if _, err := w.Reader().TopClients(context.Background(), TopQuery{Window: win}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
