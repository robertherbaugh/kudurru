package blocking

import (
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/blocking"
	"github.com/robertherbaugh/kudurru/internal/blocking/parser"
	"github.com/robertherbaugh/kudurru/internal/pipeline"
	"github.com/robertherbaugh/kudurru/internal/policy"
)

// swapIndex is a SyncedIndexSource whose Index a test replaces, as the
// policy view does after a change.
type swapIndex struct {
	ix       atomic.Pointer[policy.Index]
	unsynced atomic.Bool
}

func (s *swapIndex) Index() *policy.Index { return s.ix.Load() }

func (s *swapIndex) SyncedIndex() (*policy.Index, bool) { return s.ix.Load(), !s.unsynced.Load() }

// readyIndex builds the index of one policy that references the given lists,
// with the compiled lists of specs.
func readyIndex(t *testing.T, refs []string, specs ...blocking.Spec) *policy.Index {
	t.Helper()
	snap, _ := blocking.Rebuild(nil, specs, blocking.CompileOptions{})
	var bls []*v1alpha1.BlockList
	for _, r := range refs {
		bls = append(bls, bl(r, "block", urlSource))
	}
	return policy.Build(policy.Input{
		ClientGroups: []*v1alpha1.ClientGroup{cg("default", v1alpha1.ClientMatcher{CIDR: "0.0.0.0/0"})},
		Policies:     []*v1alpha1.Policy{{ObjectMeta: meta("default"), Spec: v1alpha1.PolicySpec{ClientGroupRefs: []string{"default"}, BlockListRefs: refs}}},
		BlockLists:   bls,
		Lists:        snap,
	}, policy.Options{})
}

func listSpec(name, body string) blocking.Spec {
	return blocking.Spec{Name: ns + "/" + name, Mode: blocking.ModeBlock, Sources: []blocking.Source{blocking.BytesSource("s", parser.FormatAuto, []byte(body))}}
}

// The incident of #332: a referenced list with a binary source never
// compiles. With allowDegraded off, it held readiness on every node until it
// was removed, and the edges and VIPs stopped all DNS.
func TestReadyIgnoresFailedList(t *testing.T) {
	ix := readyIndex(t, []string{"ads", "bad"}, listSpec("ads", "||ads.example^\n"), listSpec("bad", "PK\x03\x04\x00binary"))
	if nl := ix.NotLoaded(); len(nl) != 0 {
		t.Errorf("a failed list is not loading: NotLoaded = %v", nl)
	}
	if f := ix.Failed(); len(f) != 1 || f[0] != ns+"/bad" {
		t.Errorf("Failed = %v", f)
	}
	var diag bool
	for _, d := range ix.Diagnoses() {
		if d.Reason == policy.ReasonLoadFailed && strings.Contains(d.Message, `"bad"`) && strings.Contains(d.Message, "binary") {
			diag = true
		}
	}
	if !diag {
		t.Errorf("no LoadFailed diagnosis: %v", ix.Diagnoses())
	}
	strict, _ := New(Options{Index: policy.Static{Idx: ix}})
	ok, notes := strict.Ready()
	if !ok || len(notes) != 1 || !strings.Contains(notes[0], ns+"/bad") || !strings.Contains(notes[0], "failed") {
		t.Errorf("a failed list must not hold readiness: %v %v", ok, notes)
	}
	// The other list still applies.
	c := pipeline.Client{Addr: netip.MustParseAddrPort("10.0.0.1:5353")}
	if d := ix.SelectPolicy(c, time.Now()); !d.Selection.Evaluate("x.ads.example.").Blocked() {
		t.Error("the loaded list no longer blocks")
	}
}

// allowDegraded: false protects the start only. A list that a change adds
// later loads while the node stays ready.
func TestReadyOnlyAtStart(t *testing.T) {
	src := &swapIndex{}
	src.unsynced.Store(true)
	s, _ := New(Options{Index: src})
	if ok, _ := s.Ready(); ok {
		t.Error("no index yet: not ready")
	}
	// The empty index of the snapshot before the store synced references no
	// list. It is ready, but does not end the protection of the start.
	src.ix.Store(readyIndex(t, nil))
	if ok, why := s.Ready(); !ok || len(why) != 0 {
		t.Errorf("empty unsynced index: %v %v", ok, why)
	}
	src.unsynced.Store(false)
	src.ix.Store(readyIndex(t, []string{"ads"}))
	if ok, why := s.Ready(); ok || len(why) != 1 || !strings.Contains(why[0], ns+"/ads") {
		t.Errorf("start, list loading: %v %v", ok, why)
	}
	src.ix.Store(readyIndex(t, []string{"ads"}, listSpec("ads", "||ads.example^\n")))
	if ok, why := s.Ready(); !ok || len(why) != 0 {
		t.Errorf("all lists loaded: %v %v", ok, why)
	}
	src.ix.Store(readyIndex(t, []string{"ads", "new"}, listSpec("ads", "||ads.example^\n")))
	if ok, why := s.Ready(); !ok || len(why) != 1 || !strings.Contains(why[0], ns+"/new") {
		t.Errorf("a list added after the start: %v %v", ok, why)
	}
	// A new stage (a restart) waits again.
	again, _ := New(Options{Index: src})
	if ok, _ := again.Ready(); ok {
		t.Error("after a restart, a loading list holds readiness again")
	}
}
