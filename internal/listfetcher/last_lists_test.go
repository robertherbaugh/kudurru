package listfetcher

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	public "github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/blocking"
	"github.com/robertherbaugh/kudurru/internal/blocking/matcher"
)

// node prepares candidates with the memory of one process.
type node struct {
	t    *testing.T
	opts CompleteOptions
	// parent sees what each candidate reserves.
	parent *matcher.ProgramBudget
}

func newNode(t *testing.T) *node {
	_, _, opts := completeFixture(t)
	opts.Last = &LastLists{}
	return &node{t: t, opts: opts}
}

func (n *node) prepare(lists ...*public.BlockList) *PreparedLists {
	n.t.Helper()
	n.parent = matcher.NewProgramBudget(128 << 20)
	n.opts.Compile.ProgramBudget = n.parent
	got, err := PrepareComplete(n.t.Context(), lists, n.opts)
	if err != nil {
		n.t.Fatal(err)
	}
	var reserved int64
	for _, l := range got.Snapshot.Lists() {
		reserved += l.ProgramBytes()
	}
	if n.parent.Used() != reserved {
		n.t.Fatalf("%d bytes reserved, the lists use %d", n.parent.Used(), reserved)
	}
	return got
}

// regexes is a list of count expressions that all match "<name>-<i>-x", created
// at second created.
func regexes(name string, created, count int) *public.BlockList {
	lines := make([]string, count)
	for i := range lines {
		lines[i] = fmt.Sprintf("%s-%d-.*x", name, i)
	}
	list := inlineList(name, public.ListSource{Name: "source", Format: "regex", Inline: lines})
	list.UID, list.CreationTimestamp = types.UID(name), metav1.Unix(int64(created), 0)
	return list
}

func blocks(p *PreparedLists, list, domain string) bool {
	return p.Snapshot.Contains(domain, "default/"+list) != nil
}

func TestPrepareCompleteKeepsThePreviousVersion(t *testing.T) {
	n := newNode(t)
	version := func(lines ...string) *public.BlockList {
		list := inlineList("list", public.ListSource{Name: "source", Inline: lines})
		list.UID = "first"
		return list
	}
	good := n.prepare(version("old.example.test"))
	if len(good.Failed) != 0 {
		t.Fatal(good.Failed)
	}
	bad := n.prepare(version("<html>"))
	for range 2 { // also for each later candidate, which does not compile it again
		if msg := bad.Snapshot.LoadErrors()["default/list"]; !blocks(bad, "list", "old.example.test") || !slices.Equal(bad.Failed, []string{"default/list"}) ||
			!strings.Contains(msg, "HTML") || !strings.HasSuffix(msg, blocking.PreviousInUse) || bad.Identity == good.Identity {
			t.Fatalf("failed = %v, message %q", bad.Failed, msg)
		}
		again := n.prepare(version("<html>"))
		if again.Identity != bad.Identity {
			t.Fatal("the same objects and versions have another identity")
		}
		bad = again
	}
	// One bad source keeps the whole version: a change applies completely, or
	// not at all.
	mixed := version("<html>")
	mixed.Spec.Sources = append(mixed.Spec.Sources, public.ListSource{Name: "more", Inline: []string{"more.example.test"}})
	if got := n.prepare(mixed); !blocks(got, "list", "old.example.test") || blocks(got, "list", "more.example.test") {
		t.Fatal("a change with a bad source applied in part")
	}
	if got := n.prepare(version("new.example.test")); len(got.Failed) != 0 || blocks(got, "list", "old.example.test") || !blocks(got, "list", "new.example.test") {
		t.Fatal("the corrected list does not apply")
	}

	// No previous version: another object with the same name, the other mode, a
	// list that was disabled or deleted, and a restart.
	recreated := version("<html>")
	recreated.UID = "second"
	allow := version("<html>")
	allow.Spec.Mode = public.ListMode(blocking.ModeAllow)
	for name, list := range map[string]*public.BlockList{"created again": recreated, "other mode": allow} {
		n := newNode(t)
		n.prepare(version("old.example.test"))
		if got := n.prepare(list); got.Snapshot.List("default/list").Stats().Entries != 0 || strings.HasSuffix(got.Snapshot.LoadErrors()["default/list"], blocking.PreviousInUse) {
			t.Errorf("%s: has a previous version", name)
		}
	}
	disabled := version("old.example.test")
	disabled.Annotations = map[string]string{public.EnabledAnnotation: "false"}
	n.prepare(disabled)
	if got := n.prepare(version("<html>")); got.Snapshot.List("default/list").Stats().Entries != 0 {
		t.Error("a list that was disabled has a previous version")
	}
	if got := newNode(t).prepare(version("<html>")); got.Snapshot.List("default/list").Stats().Entries != 0 {
		t.Error("a new process has a previous version")
	}
}

// A refused candidate changes nothing that a later one uses.
func TestPrepareCompleteRefusalKeepsTheLastLists(t *testing.T) {
	n := newNode(t)
	n.prepare(regexes("a", 1, 1))
	cut := n.opts.Last.cut.Load()
	corrupt := inlineList("z", public.ListSource{Name: "source", Format: "unsupported", Inline: []string{"x"}})
	if _, err := PrepareComplete(t.Context(), []*public.BlockList{regexes("a", 1, 2), corrupt}, n.opts); err == nil {
		t.Fatal("not refused")
	}
	if n.opts.Last.cut.Load() != cut {
		t.Fatal("a refused candidate changed the last lists")
	}
}

func TestPrepareCompleteSharesTheProgramLimit(t *testing.T) {
	unlimited := newNode(t).prepare(regexes("a", 1, 10), regexes("a-large", 1, 25))
	ten, large := unlimited.Snapshot.List("default/a").ProgramBytes(), unlimited.Snapshot.List("default/a-large").ProgramBytes()
	limited := func(t *testing.T, limit int64) *node {
		t.Helper()
		n := newNode(t)
		n.opts.MaxProgramBytes = limit
		return n
	}
	check := func(t *testing.T, got *PreparedLists, failed ...string) {
		t.Helper()
		if !slices.Equal(got.Failed, failed) {
			t.Fatalf("failed = %v, want %v: %v", got.Failed, failed, got.Snapshot.LoadErrors())
		}
	}
	domains := inlineList("domains", public.ListSource{Inline: []string{"domain.example.test"}})
	domains.CreationTimestamp = metav1.Unix(99, 0)

	t.Run("alone", func(t *testing.T) {
		got := limited(t, large-1).prepare(regexes("a-large", 1, 25), regexes("b", 2, 10), domains)
		check(t, got, "default/a-large")
		if !blocks(got, "b", "b-0-x") || !blocks(got, "domains", "domain.example.test") || got.Snapshot.List("default/a-large").Stats().Entries != 0 {
			t.Fatal("the list that does not fit affects the others")
		}
	})
	t.Run("the oldest first, not by name", func(t *testing.T) {
		got := limited(t, 2*ten+ten/2).prepare(regexes("a", 3, 10), regexes("b", 1, 10), regexes("c", 2, 10), domains)
		check(t, got, "default/a")
		if !blocks(got, "b", "b-0-x") || !blocks(got, "c", "c-0-x") || !blocks(got, "domains", "domain.example.test") {
			t.Fatal("the lists that fit do not apply")
		}
	})
	t.Run("a new list does not displace one in use", func(t *testing.T) {
		n := limited(t, 2*ten+ten/2)
		check(t, n.prepare(regexes("b", 5, 10), regexes("c", 6, 10)))
		got := n.prepare(regexes("a", 1, 10), regexes("b", 5, 10), regexes("c", 6, 10))
		check(t, got, "default/a")
		// It applies when there is space.
		check(t, n.prepare(regexes("a", 1, 10), regexes("c", 6, 10)))
	})
	t.Run("a change does not displace a list in use, and keeps its version", func(t *testing.T) {
		n := limited(t, 2*ten+ten/2)
		check(t, n.prepare(regexes("a", 1, 10), regexes("b", 2, 10)))
		got := n.prepare(regexes("a", 1, 25), regexes("b", 2, 10), domains)
		check(t, got, "default/a")
		if !blocks(got, "a", "a-0-x") || blocks(got, "a", "a-20-x") || !blocks(got, "b", "b-0-x") || !blocks(got, "domains", "domain.example.test") {
			t.Fatal("not the previous version, or another list lost its space")
		}
		if msg := got.Snapshot.LoadErrors()["default/a"]; !strings.Contains(msg, "do not fit") || !strings.HasSuffix(msg, blocking.PreviousInUse) {
			t.Fatalf("message %q", msg)
		}
		// Without the other list the change fits, although it did not change.
		got = n.prepare(regexes("a", 1, 25), domains)
		check(t, got)
		if !blocks(got, "a", "a-20-x") {
			t.Fatal("the change does not apply when there is space")
		}
	})
	t.Run("a bad source keeps its version next to a list that does not fit", func(t *testing.T) {
		n := limited(t, 2*ten+ten/2)
		z := regexes("z", 2, 10)
		check(t, n.prepare(regexes("b", 1, 10), z))
		bad := regexes("z", 2, 1)
		bad.Spec.Sources[0].Inline = []string{"<html>"}
		bad.Spec.Sources[0].Format = ""
		got := n.prepare(regexes("a", 0, 10), regexes("b", 1, 10), bad)
		check(t, got, "default/a", "default/z")
		if !blocks(got, "z", "z-0-x") || !blocks(got, "b", "b-0-x") {
			t.Fatal("the new list took the space of the previous version")
		}
	})
}

// Many lists that do not fit must not use up the time of the preparation (30
// seconds), and must not keep out a list without expressions.
func TestPrepareCompleteLimitsTheWorkForListsThatDoNotFit(t *testing.T) {
	n := newNode(t)
	lines := make([]string, 1000)
	for i := range lines {
		lines[i] = fmt.Sprintf(`([a-z0-9]{1,30}\.){1,8}x%d`, i)
	}
	var lists []*public.BlockList
	for i := range 200 {
		list := inlineList(fmt.Sprintf("large-%03d", i), public.ListSource{Format: "regex", Inline: lines})
		list.CreationTimestamp = metav1.Unix(int64(i), 0)
		lists = append(lists, list)
	}
	domains := inlineList("domains", public.ListSource{Inline: []string{"domain.example.test"}})
	domains.CreationTimestamp = metav1.Unix(1000, 0)
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	start := time.Now()
	got, err := PrepareComplete(ctx, append(lists, domains), n.opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Failed) != len(lists)-1 || !blocks(got, "domains", "domain.example.test") {
		t.Fatalf("%d lists failed", len(got.Failed))
	}
	t.Logf("%d lists that do not fit: %s", len(got.Failed), time.Since(start))
}
