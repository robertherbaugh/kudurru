package servinghttp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	publicv1 "github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/auth"
	"github.com/robertherbaugh/kudurru/internal/rbac"
	"github.com/robertherbaugh/kudurru/internal/serving"
	"github.com/robertherbaugh/kudurru/internal/servingauth"
	"github.com/robertherbaugh/kudurru/internal/store"
	"github.com/robertherbaugh/kudurru/internal/store/sqlite"
)

// The agent API gets the lease of a request and no identity, whatever the request brings.
func TestCaptureMiddlewareGivesTheLeaseAndNoIdentity(t *testing.T) {
	f := newFixture(t)
	var held context.Context
	calls := 0
	h := f.adapter.CaptureMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		held = r.Context()
		if _, err := Component[*servingauth.View](held, "auth"); err != nil {
			t.Error("no lease", err)
		}
		if _, err := Credential(held); err == nil {
			t.Error("a request that nobody authenticated has a credential")
		}
		if _, ok := auth.PrincipalFrom(held); ok {
			t.Error("a request that nobody authenticated has a principal")
		}
		if _, err := f.adapter.Authorize(held, rbac.Principal{}, rbac.Attributes{Resource: "devices", Verb: "read", Scope: rbac.Scope{Kind: rbac.ScopeCluster}}); err == nil {
			t.Error("a request that nobody authenticated was authorized")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	// The request of the fixture has the cookie of an administrator.
	for _, r := range []*http.Request{f.request(http.MethodPost), httptest.NewRequest(http.MethodGet, "/kudurru-agent/v1/hello", nil)} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusNoContent {
			t.Fatal(w.Code)
		}
		if _, err := Component[*servingauth.View](held, "auth"); err == nil {
			t.Error("the lease outlived its request")
		}
	}
	if calls != 2 {
		t.Fatalf("%d calls", calls)
	}
}

// A commit that is not published yet neither holds the request up nor leaves it without a
// lease: it gets the last good publication, as a DNS query does.
func TestCaptureMiddlewareTakesTheLastGoodPublication(t *testing.T) {
	f := newFixture(t)
	f.adapter.options.CaptureWait = time.Minute
	f.pause.Store(true)
	f.command(t, func(ctx context.Context, tx *sqlite.CommandTx) error {
		_, err := tx.Apply(ctx, &publicv1.BlockList{ObjectMeta: metav1.ObjectMeta{Name: "new", Namespace: "default"}, Spec: publicv1.BlockListSpec{Mode: "block", Sources: []publicv1.ListSource{{Inline: []string{"blocked.example"}}}}}, store.ApplyOptions{Manager: store.ManagerSystem})
		return err
	})
	var seen error
	h := f.adapter.CaptureMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, seen = SourceToken(r.Context())
		w.WriteHeader(http.StatusNoContent)
	}))
	w := httptest.NewRecorder()
	start := time.Now()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/kudurru-agent/v1/config", nil))
	if w.Code != http.StatusNoContent || seen != nil || time.Since(start) > 30*time.Second {
		t.Fatal(w.Code, seen, time.Since(start))
	}
}

// Without any publication the handler runs and finds no lease.
func TestCaptureMiddlewareRunsWithoutALease(t *testing.T) {
	f := newFixture(t)
	f.adapter.options.Publisher.Close()
	var seen error
	h := f.adapter.CaptureMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, seen = SourceToken(r.Context())
		w.WriteHeader(http.StatusNotFound)
	}))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/kudurru-agent/v1/hello", nil))
	if w.Code != http.StatusNotFound || !errors.Is(seen, serving.ErrReleased) {
		t.Fatal(w.Code, seen)
	}
}
