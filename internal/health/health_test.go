package health

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestReadinessSources(t *testing.T) {
	c := New(map[string]any{"version": "test"})
	c.Set("store", false, "syncing")
	ok, bad := c.Ready()
	if ok || len(bad) != 1 || bad[0] != "store" {
		t.Fatalf("expected store unready, got ok=%v bad=%v", ok, bad)
	}
	c.Set("store", true, "")
	ready := false
	c.Register("dns", func() (bool, []string) {
		if ready {
			return true, nil
		}
		return false, []string{"doq:127.0.0.1:853"}
	})
	if ok, bad := c.Ready(); ok || bad[0] != "dns(doq:127.0.0.1:853)" {
		t.Fatalf("dynamic source should block readiness: ok=%v bad=%v", ok, bad)
	}
	rec := httptest.NewRecorder()
	c.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("/healthz should be 503 while unready, got %d", rec.Code)
	}
	var body struct {
		Status     string               `json:"status"`
		Components map[string]Component `json:"components"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Status != "not-ready" || body.Components["dns"].Ready || body.Components["dns"].Message != "doq:127.0.0.1:853" || !body.Components["store"].Ready {
		t.Fatalf("unexpected body: %s", rec.Body.String())
	}
	ready = true
	rec = httptest.NewRecorder()
	c.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz/ready", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/healthz/ready should be 200 once every source is ready, got %d: %s", rec.Code, rec.Body.String())
	}
	// The notes of a ready RegisterNoted source follow "ready"; those of
	// other sources do not, because they can contain source URLs (#332).
	c.Register("blocklists", func() (bool, []string) { return true, []string{"failed: https://user:secret@lists.example/x"} })
	c.RegisterNoted("blocking", func() (bool, []string) {
		return true, []string{"blocking: list default/bad failed to load and is not applied"}
	})
	rec = httptest.NewRecorder()
	c.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz/ready", nil))
	if want := "ready\nblocking: list default/bad failed to load and is not applied\n"; rec.Code != http.StatusOK || rec.Body.String() != want {
		t.Fatalf("/healthz/ready with a note: %d %q, want %q", rec.Code, rec.Body.String(), want)
	}
	if ok, bad := c.Ready(); !ok || len(bad) != 0 {
		t.Fatalf("notes are not unready sources: %v %v", ok, bad)
	}
	// Register replaces a noted source with one whose notes stay hidden.
	c.Register("blocking", func() (bool, []string) { return true, []string{"hidden"} })
	rec = httptest.NewRecorder()
	c.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz/ready", nil))
	if rec.Body.String() != "ready\n" {
		t.Fatalf("/healthz/ready after Register: %q", rec.Body.String())
	}
	c.Lameduck()
	rec = httptest.NewRecorder()
	c.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz/ready", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatal("lameduck must fail readiness")
	}
}
