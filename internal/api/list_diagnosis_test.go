package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/internal/blocking"
	"github.com/robertherbaugh/kudurru/internal/blocking/parser"
	"github.com/robertherbaugh/kudurru/internal/policy"
	"github.com/robertherbaugh/kudurru/internal/zonecache"
)

// With the Kubernetes store too, Diagnosis names each list that did not load,
// also when no policy uses it, or when its previous version stays in use.
func TestListLoadErrorDiagnosis(t *testing.T) {
	spec := func(name, line string) blocking.Spec {
		return blocking.Spec{Name: name, Mode: blocking.ModeBlock, Sources: []blocking.Source{blocking.LinesSource("source", parser.FormatAuto, []string{line})}}
	}
	lists, _ := blocking.Rebuild(nil, []blocking.Spec{spec("default/changed", "a.example"), spec("default/good", "b.example")}, blocking.CompileOptions{})
	lists, _ = blocking.Rebuild(lists, []blocking.Spec{spec("default/changed", "<html>"), spec("default/good", "b.example"), spec("default/new", "<html>")}, blocking.CompileOptions{})

	h := newHarness(t)
	cache, err := zonecache.New(h.st, zonecache.Options{Debounce: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	cache.SetLists(lists)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = cache.Start(ctx) }()
	<-cache.Initialized()

	h = newHarness(t, func(o *Options) { o.Cache = cache })
	var out struct {
		Items []DiagnosisMessage `json:"items"`
	}
	h.do(http.MethodGet, "/api/v1/info/messages", "viewer", nil).want(http.StatusOK).json(&out)
	got := map[string]string{}
	for _, m := range out.Items {
		if m.Reason == policy.ReasonLoadFailed {
			got[m.Object] = m.Message
		}
	}
	if len(got) != 2 || !strings.HasSuffix(got["BlockList/default/changed"], blocking.PreviousInUse) || got["BlockList/default/new"] == "" || strings.HasSuffix(got["BlockList/default/new"], blocking.PreviousInUse) {
		t.Fatalf("diagnoses %v", got)
	}
}
