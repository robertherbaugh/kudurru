package sqlitelog_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/netip"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/internal/central/centraltest"
	"github.com/robertherbaugh/kudurru/internal/central/pgquerylog"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
	"github.com/robertherbaugh/kudurru/internal/querylog"
	"github.com/robertherbaugh/kudurru/internal/querylog/sqlitelog"
)

// TestDeviceInCentralDatabase: the readers merge the rows of an enrolled
// device in the central database as on a node: for the cluster, and for one
// node without the other's addresses, groups or times
// (dev-docs/device-agent.md 9.2).
func TestDeviceInCentralDatabase(t *testing.T) {
	db := centraltest.New(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	now := time.Now().UTC().Truncate(time.Minute)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	ship := func(node string, evs ...*querylog.Event) {
		t.Helper()
		w, err := sqlitelog.Open(ctx, sqlitelog.Options{Path: filepath.Join(t.TempDir(), sqlitelog.FileName), Node: node, RawRetention: 24 * time.Hour, Logger: logger})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = w.Close() })
		for i, ev := range evs {
			ev.ID, ev.Node = uint64(i+1), node
			ev.Proto, ev.QType, ev.QClass, ev.ReplyType, ev.Policy, ev.Name = pipeline.ProtoDoH, 1, 1, querylog.ReplyIP, "home/kids", "a.example."
		}
		if err := w.Write(evs); err != nil {
			t.Fatal(err)
		}
		if err := w.Maintain(ctx); err != nil {
			t.Fatal(err)
		}
		if err := w.Flush(ctx); err != nil {
			t.Fatal(err)
		}
		s := &pgquerylog.Shipper{DB: db, Local: w, Node: node, Facts: true, Interval: 20 * time.Millisecond, RollupInterval: 20 * time.Millisecond, Logger: logger}
		w.SetShippedThrough(s.ShippedThrough)
		done := make(chan struct{})
		run, stop := context.WithCancel(ctx)
		go func() { defer close(done); _ = s.Run(run) }()
		t.Cleanup(func() { stop(); <-done })
	}
	ev := func(ago time.Duration, addr, name, group string, st pipeline.Status) *querylog.Event {
		return &querylog.Event{Time: now.Add(-ago), Latency: time.Millisecond, Client: netip.MustParseAddr(addr), ClientName: name, ClientGroup: group, Status: st}
	}
	const dana, sam = "device:danas-laptop", "device:sams-laptop"
	ship("node-a",
		ev(20*time.Minute, "192.0.2.10", dana, "home/kids", pipeline.StatusForwarded), ev(19*time.Minute, "192.0.2.10", dana, "home/kids", pipeline.StatusCached),
		ev(18*time.Minute, "192.0.2.10", sam, "default/default", pipeline.StatusForwarded), ev(18*time.Minute, "192.0.2.10", "", "", pipeline.StatusForwarded))
	ship("node-b",
		ev(10*time.Minute, "198.51.100.7", dana, "home/teens", pipeline.StatusForwarded), ev(9*time.Minute, "2001:db8::7", dana, "home/teens", pipeline.StatusBlockedList),
		ev(9*time.Minute, "198.51.100.7", "", "", pipeline.StatusForwarded), ev(9*time.Minute, "198.51.100.7", "", "", pipeline.StatusForwarded))

	r := sqlitelog.NewCentralReader(db.SQL, sqlitelog.CentralOptions{RawRetention: 24 * time.Hour})
	win := sqlitelog.Window{From: now.Add(-time.Hour), Until: now.Add(time.Minute)}
	deadline := time.Now().Add(20 * time.Second)
	for {
		sum, err := r.Summary(ctx, sqlitelog.SummaryQuery{Window: win})
		page, qerr := r.Queries(ctx, sqlitelog.QueryFilter{Limit: 100})
		if err == nil && qerr == nil && sum.Queries.Total == 8 && len(page.Queries) == 8 {
			if sum.Clients.Active != 4 || sum.Clients.Total != 4 {
				t.Errorf("active %d, known %d, want 4 and 4", sum.Clients.Active, sum.Clients.Total)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the nodes did not ship: %+v, %v", sum, errors.Join(err, qerr))
		}
		time.Sleep(20 * time.Millisecond)
	}

	type row struct {
		key, name, group string
		total, blocked   int64
		ago              time.Duration
	}
	clients := func(r *sqlitelog.Reader) []row {
		t.Helper()
		top, err := r.TopClients(ctx, sqlitelog.TopQuery{Window: win})
		if err != nil {
			t.Fatal(err)
		}
		var out []row
		for _, it := range top.Items {
			var ago time.Duration
			if it.LastSeen != nil {
				ago = now.Sub(*it.LastSeen)
			}
			out = append(out, row{it.Key, it.Name, it.Group, it.Total, it.Blocked, ago})
		}
		return out
	}
	if got, want := clients(r), []row{
		{dana, "", "home/teens", 4, 1, 9 * time.Minute}, {"198.51.100.7", "", "", 2, 0, 9 * time.Minute},
		{sam, "", "default/default", 1, 0, 18 * time.Minute}, {"192.0.2.10", "", "", 1, 0, 18 * time.Minute},
	}; !sameRows(got, want) {
		t.Errorf("the cluster's clients\n%v, want\n%v", got, want)
	}
	if got, want := clients(r.ForNode("node-a")), []row{
		{dana, "", "home/kids", 2, 0, 19 * time.Minute}, {sam, "", "default/default", 1, 0, 18 * time.Minute}, {"192.0.2.10", "", "", 1, 0, 18 * time.Minute},
	}; !sameRows(got, want) {
		t.Errorf("the clients of node-a\n%v, want\n%v", got, want)
	}
	if got, want := clients(r.ForNode("node-b")), []row{
		{"198.51.100.7", "", "", 2, 0, 9 * time.Minute}, {dana, "", "home/teens", 2, 1, 9 * time.Minute},
	}; !sameRows(got, want) {
		t.Errorf("the clients of node-b\n%v, want\n%v", got, want)
	}

	shard, err := r.SummaryShard(ctx, sqlitelog.SummaryQuery{Window: win})
	if err != nil {
		t.Fatal(err)
	}
	for what, d := range map[string]*sqlitelog.Distinct{"active": &shard.ActiveClients, "known": &shard.KnownClients} {
		if n, _ := d.Count(); n != 4 {
			t.Errorf("%s clients of the shard: %d, want 4", what, n)
		}
	}
	series, err := r.ClientTimeseries(ctx, sqlitelog.ClientTimeseriesQuery{Window: win, Step: time.Minute, N: 1})
	if err != nil {
		t.Fatal(err)
	}
	var sums [2]int64
	for _, p := range series.Points {
		sums[0], sums[1] = sums[0]+p.Counts[0], sums[1]+p.Counts[1]
	}
	if series.Clients[0].Key != dana || sums != [2]int64{4, 4} {
		t.Errorf("series of %+v with %v queries", series.Clients, sums)
	}
	st, err := r.PolicyStats(ctx, "home/kids", win, 1)
	if err != nil || !reflect.DeepEqual(st.TopClients, []sqlitelog.PolicyClient{{Key: dana, Count: 4}}) {
		t.Errorf("top client of the policy %+v, %v", st, err)
	}
	seen, err := r.ClientsSeenByGroup(ctx, win.From)
	if err != nil || seen["home/kids"] != 1 || seen["home/teens"] != 1 || seen["default/default"] != 1 {
		t.Errorf("seen by group %v, %v", seen, err)
	}
}

// sameRows compares without the order of rows with equal totals, which
// follows the dictionary ids.
func sameRows[T comparable](got, want []T) bool {
	if len(got) != len(want) {
		return false
	}
	count := map[T]int{}
	for i := range got {
		count[got[i]]++
		count[want[i]]--
	}
	for _, n := range count {
		if n != 0 {
			return false
		}
	}
	return true
}
