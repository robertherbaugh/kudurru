package listfetcher

import (
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	public "github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/blocking"
	"github.com/robertherbaugh/kudurru/internal/blocking/parser"
	"github.com/robertherbaugh/kudurru/internal/store"
	"github.com/robertherbaugh/kudurru/internal/zonecache"
)

// The snapshot of Rebuild, which the Kubernetes store serves: a failed list is
// 1, a loaded one 0, and a disabled list has no series.
func TestFailedCollector(t *testing.T) {
	html := blocking.LinesSource("source", parser.FormatAuto, []string{"<html>"})
	lists, _ := blocking.Rebuild(nil, []blocking.Spec{
		{Name: "default/good", Mode: blocking.ModeBlock, Sources: []blocking.Source{blocking.LinesSource("source", parser.FormatDomains, []string{"good.example"})}},
		{Name: "default/bad", Mode: blocking.ModeBlock, Sources: []blocking.Source{html}},
		{Name: "service:bad", Mode: blocking.ModeBlock, Sources: []blocking.Source{html}},
	}, blocking.CompileOptions{})
	off := inlineList("off")
	off.Annotations = map[string]string{public.EnabledAnnotation: "false"}
	snap, err := zonecache.Prepare(zonecache.PrepareOptions{Lists: lists, Generation: 1, Now: time.Now()}, []store.Object{inlineList("good"), inlineList("bad"), off}, nil)
	if err != nil {
		t.Fatal(err)
	}
	const want = `
# HELP kudurru_blocklist_failed 1 when the stored version of a BlockList did not load completely on this node, which uses the previous version or what did load.
# TYPE kudurru_blocklist_failed gauge
kudurru_blocklist_failed{list="default/bad"} 1
kudurru_blocklist_failed{list="default/good"} 0
kudurru_blocklist_failed{list="service:bad"} 1
`
	available := true
	serving := NewFailedCollector(func(use func(zonecache.ObjectSet)) {
		if available {
			use(snap.Objects)
		}
	})
	for _, available = range []bool{true, true, false} { // the last: a change is prepared
		if err := testutil.CollectAndCompare(serving, strings.NewReader(want)); err != nil {
			t.Fatal(err)
		}
	}
	if n := testutil.CollectAndCount(NewFailedCollector(func(func(zonecache.ObjectSet)) {})); n != 0 {
		t.Fatalf("%d series from a node that serves nothing", n)
	}
	if n := testutil.CollectAndCount(NewFailedCollector(func(use func(zonecache.ObjectSet)) { use(zonecache.ObjectSet{}) })); n != 0 {
		t.Fatalf("%d series before the first snapshot", n)
	}
}
