package listfetcher

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	public "github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/blocking"
	"github.com/robertherbaugh/kudurru/internal/blocking/matcher"
	"github.com/robertherbaugh/kudurru/internal/blocking/parser"
)

func inlineList(name string, sources ...public.ListSource) *public.BlockList {
	return &public.BlockList{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"}, Spec: public.BlockListSpec{Sources: sources}}
}

// One list that is not a list must not hold back every configuration change
// (#333): the candidate is published, the other lists block, and the bad one
// is empty and reported.
func TestPrepareCompleteServesWithoutAListThatDoesNotCompile(t *testing.T) {
	_, _, opts := completeFixture(t)
	good := inlineList("good", public.ListSource{Inline: []string{"good.example.test"}})
	for name, test := range map[string]struct {
		line   string
		reason error
	}{
		"binary": {"a\x00b.example.test", parser.ErrBinary},
		"HTML":   {"<html>secret-content</html>", parser.ErrHTML},
	} {
		t.Run(name, func(t *testing.T) {
			bad := inlineList("bad", public.ListSource{Inline: []string{test.line}})
			got, err := PrepareComplete(t.Context(), []*public.BlockList{bad, good}, opts)
			if err != nil {
				t.Fatal(err)
			}
			if got.Snapshot.Contains("good.example.test", "default/good")["default/good"] == "" {
				t.Fatal("the good list does not block")
			}
			list := got.Snapshot.List("default/bad")
			if list == nil || list.Stats().Entries != 0 || list.Mode() != blocking.ModeBlock {
				t.Fatalf("the bad list is not an empty block list: %v", list)
			}
			if !slices.Equal(got.Failed, []string{"default/bad"}) {
				t.Fatalf("failed = %v", got.Failed)
			}
			msg, failed := got.Snapshot.Failed("default/bad")
			if !failed || !strings.Contains(msg, test.reason.Error()) || !strings.Contains(msg, "default/bad") || strings.Contains(msg, "secret-content") {
				t.Fatalf("failed = %v, message %q", failed, msg)
			}
			if _, failed := got.Snapshot.Failed("default/good"); failed {
				t.Fatal("the good list is reported as failed")
			}

			empty := inlineList("bad", public.ListSource{Inline: []string{}})
			corrected, err := PrepareComplete(t.Context(), []*public.BlockList{empty, good}, opts)
			if err != nil || corrected.Identity == got.Identity || len(corrected.Failed) != 0 || len(corrected.Snapshot.FailedLists()) != 0 {
				t.Fatalf("an empty list looks like a failed one: %v", err)
			}
		})
	}
}

func TestPrepareCompleteAppliesTheGoodSourcesOfAFailedList(t *testing.T) {
	cache, _, opts := completeFixture(t)
	mixed := inlineList("mixed",
		public.ListSource{Name: "bad", Inline: []string{"<html>"}},
		public.ListSource{Name: "good", Inline: []string{"good.example.test"}})
	got, err := PrepareComplete(t.Context(), []*public.BlockList{mixed}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if got.Snapshot.Contains("good.example.test", "default/mixed") == nil {
		t.Fatal("the good source does not apply")
	}
	if msg, failed := got.Snapshot.Failed("default/mixed"); !failed || !strings.Contains(msg, `source "bad"`) || strings.Contains(msg, `source "good"`) {
		t.Fatalf("failed = %v, message %q", failed, msg)
	}

	// A source without a name is called by its URL: no token in the message.
	const url = "https://user:password@lists.example.test/list?token=secret" //nolint:gosec // invented: the test looks for it in the message
	entry, _, err := cache.Put(url, strings.NewReader("<html>\n"), PutOptions{MaxSize: 1024})
	if err != nil {
		t.Fatal(err)
	}
	remote := inlineList("remote", public.ListSource{URL: url})
	remote.Status.Sources = []public.SourceStatus{{Name: url, Digest: entry.Digest}}
	got, err = PrepareComplete(t.Context(), []*public.BlockList{remote}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if msg, failed := got.Snapshot.Failed("default/remote"); !failed || !strings.Contains(msg, "lists.example.test") || strings.Contains(msg, "secret") || strings.Contains(msg, "password") {
		t.Fatalf("failed = %v, message %q", failed, msg)
	}
}

// A failed text source does not open an RPZ list: the list stays in the
// selection as an external policy, which requires its feed (D390).
func TestPrepareCompleteFailedListKeepsItsRPZPolicy(t *testing.T) {
	_, _, opts := completeFixture(t)
	rpz := public.ListSource{Format: "rpz", RPZ: &public.RPZSource{ZoneName: "rpz.example.test", Primaries: []string{"192.0.2.1:53"}}}
	selected := func(list *public.BlockList) []string {
		t.Helper()
		got, err := PrepareComplete(t.Context(), []*public.BlockList{list}, opts)
		if err != nil {
			t.Fatal(err)
		}
		selection, err := got.Snapshot.Select([]string{"default/feed"}, blocking.SelectOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return selection.BlockLists()
	}
	want := selected(inlineList("feed", rpz))
	got := selected(inlineList("feed", rpz, public.ListSource{Name: "bad", Inline: []string{"<html>"}}))
	if len(want) != 1 || !slices.Equal(got, want) {
		t.Fatalf("selected %v, want %v", got, want)
	}
}

// A list that is too large alone is a failed list. When only the sum of the
// lists is too large, no list is at fault and the candidate is refused
// (TestPrepareCompleteAggregateProgramRefusal).
func TestPrepareCompleteListOverItsOwnProgramLimit(t *testing.T) {
	_, _, opts := completeFixture(t)
	good := inlineList("good", public.ListSource{Inline: []string{"good.example.test"}})
	small := inlineList("a-small", public.ListSource{Format: "regex", Inline: []string{"a.*z"}})
	large := inlineList("large", public.ListSource{Format: "regex", Inline: []string{"a.*z", "b.*y", "c.*x", "d.*w"}})
	bytes := func(list *public.BlockList) int64 {
		t.Helper()
		got, err := PrepareComplete(t.Context(), []*public.BlockList{list}, opts)
		if err != nil {
			t.Fatal(err)
		}
		return got.Snapshot.List(ListName(list.Namespace, list.Name)).ProgramBytes()
	}
	smallBytes, largeBytes := bytes(small), bytes(large)
	if largeBytes <= smallBytes+1 {
		t.Fatalf("small %d, large %d bytes", smallBytes, largeBytes)
	}
	for name, edit := range map[string]func(*CompleteOptions){
		"list limit":      func(o *CompleteOptions) { o.Compile.ProgramBytes = largeBytes - 1 },
		"candidate limit": func(o *CompleteOptions) { o.MaxProgramBytes = largeBytes - 1 },
	} {
		t.Run(name, func(t *testing.T) {
			o := opts
			edit(&o)
			parent := matcher.NewProgramBudget(128 << 20)
			o.Compile.ProgramBudget = parent
			got, err := PrepareComplete(t.Context(), []*public.BlockList{small, large, good}, o)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got.Failed, []string{"default/large"}) || got.Snapshot.Contains("good.example.test", "default/good") == nil ||
				got.Snapshot.Contains("abz", "default/a-small") == nil || got.Snapshot.Contains("bay", "default/large") != nil {
				t.Fatalf("failed = %v", got.Failed)
			}
			if parent.Used() != smallBytes {
				t.Fatalf("%d bytes reserved, want %d", parent.Used(), smallBytes)
			}
		})
	}
	// Each list fits alone: refused, whichever list comes last.
	opts.MaxProgramBytes = largeBytes + smallBytes - 1
	if got, err := PrepareComplete(t.Context(), []*public.BlockList{small, large}, opts); got != nil || !errors.Is(err, matcher.ErrProgramBudget) || !errors.Is(err, ErrIncomplete) {
		t.Fatalf("the sum of the lists: %v, %v", got, err)
	}
}

type failingReader struct{ err error }

func (r failingReader) Read([]byte) (int, error) { return 0, r.err }

// A read error next to a content error is still a read error: contextSpec
// reports it, and compileComplete refuses the candidate.
func TestContextSpecReportsReadErrors(t *testing.T) {
	want := errors.New("disk failed")
	html := blocking.LinesSource("html", parser.FormatAuto, []string{"<html>"})
	for name, open := range map[string]func() (io.ReadCloser, error){
		"open": func() (io.ReadCloser, error) { return nil, want },
		"read": func() (io.ReadCloser, error) { return io.NopCloser(failingReader{want}), nil },
	} {
		var got error
		spec := blocking.Spec{Name: "list", Mode: blocking.ModeBlock, Sources: []blocking.Source{html, {Name: name, Open: open}}}
		if _, err := blocking.Compile(contextSpec(context.Background(), spec, &got), nil, blocking.CompileOptions{}); !errors.Is(err, parser.ErrHTML) || !errors.Is(got, want) {
			t.Errorf("%s: compile error %v, read error %v", name, err, got)
		}
	}
	var got error
	spec := blocking.Spec{Name: "list", Mode: blocking.ModeBlock, Sources: []blocking.Source{html}}
	if _, err := blocking.Compile(contextSpec(context.Background(), spec, &got), nil, blocking.CompileOptions{}); err == nil || got != nil {
		t.Errorf("content error %v reported as read error %v", err, got)
	}
}
