package dnsdist

import (
	"os"
	"testing"
	"time"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/ee/edge"
	"github.com/robertherbaugh/kudurru/internal/stages/control"
)

// The packet cache of a real dnsdist keeps queries with RD=0 and RD=1 apart: with
// control.nonRecursiveQueries: refuse, RD=0 does not get the cached answer of RD=1,
// and RD=1 does not get the cached refusal of RD=0 (#322).
func TestNonRecursiveQueriesLive(t *testing.T) {
	if os.Getenv("KUDURRU_EDGE_LIVE") != "1" {
		t.Skip("set KUDURRU_EDGE_LIVE=1 and KUDURRU_EDGE_LIVE_WORKDIR for the pinned dnsdist acceptance")
	}
	parent := os.Getenv("KUDURRU_EDGE_LIVE_WORKDIR")
	if parent == "" {
		t.Fatal("KUDURRU_EDGE_LIVE_WORKDIR is required")
	}
	for _, renderer := range []Renderer{YAMLRenderer{}, LuaRenderer{}} {
		t.Run(renderer.Name(), func(t *testing.T) {
			b := startDeviceBackend(t)
			view, err := control.NewView(control.Options{RefuseNonRecursive: true})
			if err != nil {
				t.Fatal(err)
			}
			if err := b.control.Replace(view); err != nil {
				t.Fatal(err)
			}
			e := b.startEdge(t, parent, renderer, edge.DeviceMode(""), edge.ClientIDs{})
			ask := func(name string, rd bool) *dns.Msg {
				t.Helper()
				q := question(name, dns.TypeA)
				q.RecursionDesired = rd
				m, _, err := (&dns.Client{Timeout: 3 * time.Second}).Exchange(q, e.do53)
				if err != nil {
					t.Fatal(err)
				}
				return m
			}
			for name, order := range map[string][]bool{
				"recursive-first.example.": {true, true, false, false, true},
				"refused-first.example.":   {false, false, true, true, false},
			} {
				for i, rd := range order {
					m := ask(name, rd)
					if rd && (m.Rcode != dns.RcodeSuccess || len(m.Answer) != 1) || !rd && (m.Rcode != dns.RcodeRefused || len(m.Answer) != 0) {
						t.Errorf("%s, query %d with RD=%v: %v", name, i, rd, m)
					}
				}
				// Without a hit in the cache, this test shows nothing.
				if n := len(b.clients(name)); n != 1 {
					t.Errorf("%s: the backend answered %d queries, want 1 and the rest from the cache", name, n)
				}
			}
		})
	}
}
