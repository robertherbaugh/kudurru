package updatecheck

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestRelease(t *testing.T) {
	for in, want := range map[string]string{
		"0.2.0": "v0.2.0", "v0.2.0": "v0.2.0", "v0.2.0-rc.3": "v0.2.0-rc.3",
		"v0.2.0-12-ge7870fc0": "v0.2.0", "v0.2.0-rc.3-4-gabcdef0-dirty": "v0.2.0-rc.3", "v0.2.0-dirty": "v0.2.0",
		"0.3.0-dev.342": "v0.3.0", "dev": "", "": "", "e7870fc0": "",
	} {
		if got := release(in); got != want {
			t.Errorf("release(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAvailable(t *testing.T) {
	for _, tc := range []struct {
		current, latest string
		want            bool
	}{
		{"v0.2.0", "v0.3.0", true},
		{"0.2.0", "v0.2.1", true},
		{"v0.9.0", "v0.10.0", true},
		{"v0.3.0-rc.1", "v0.3.0", true},
		{"v0.2.0-12-ge7870fc0", "v0.3.0", true},
		{"v0.2.0", "v0.2.0", false},
		{"v0.2.0-12-ge7870fc0", "v0.2.0", false}, // newer than the release, not a pre-release of it
		{"v0.3.0-rc.1", "v0.2.0", false},
		{"v0.3.0", "v0.2.5", false}, // a later fix for an older line
		{"v0.2.0", "", false},
		{"dev", "v0.3.0", false},
	} {
		c := New(Options{Current: tc.current, Enabled: true})
		c.latest = tc.latest
		tag, ok := c.Available()
		if ok != tc.want || ok && tag != tc.latest {
			t.Errorf("current %q, latest %q: %q %v, want %v", tc.current, tc.latest, tag, ok, tc.want)
		}
	}
}

func TestCheck(t *testing.T) {
	status, body := http.StatusOK, `{"tag_name":"v0.3.0","prerelease":false}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ua := r.UserAgent(); ua != "kudurru" {
			t.Errorf("User-Agent %q names more than the program", ua)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	c := New(Options{Current: "v0.2.0", Enabled: true, URL: srv.URL, Client: srv.Client(), Logger: slog.New(slog.DiscardHandler)})
	if err := c.check(t.Context()); err != nil {
		t.Fatal(err)
	}
	// A failure keeps the last good answer.
	for _, bad := range []struct {
		status int
		body   string
	}{
		{http.StatusForbidden, `{"message":"API rate limit exceeded"}`},
		{http.StatusOK, `not json`},
		{http.StatusOK, `{}`},
		{http.StatusOK, `{"tag_name":"v9/../../evil"}`},
		{http.StatusOK, `{"tag_name":"v9.0.0-` + strings.Repeat("a", maxTagBytes) + `"}`},
	} {
		status, body = bad.status, bad.body
		if err := c.check(t.Context()); err == nil {
			t.Errorf("%d %s was accepted", bad.status, bad.body)
		}
	}
	if tag, ok := c.Available(); !ok || tag != "v0.3.0" {
		t.Fatalf("%q %v", tag, ok)
	}
	c.SetEnabled(false)
	if tag, ok := c.Available(); ok {
		t.Fatalf("turned off, still reports %q", tag)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var requests, status atomic.Int64
		status.Store(http.StatusOK)
		c := New(Options{Current: "v0.2.0", Logger: slog.New(slog.DiscardHandler),
			Client: &http.Client{Transport: roundTrip(func(_ *http.Request) (*http.Response, error) {
				requests.Add(1)
				rec := httptest.NewRecorder()
				rec.WriteHeader(int(status.Load()))
				_, _ = rec.WriteString(`{"tag_name":"v0.3.0"}`)
				return rec.Result(), nil
			})}})
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- c.Run(ctx) }()
		expect := func(after time.Duration, want int64, when string) {
			t.Helper()
			time.Sleep(after)
			synctest.Wait()
			if got := requests.Load(); got != want {
				t.Fatalf("%s: %d requests, want %d", when, got, want)
			}
		}
		expect(3*interval, 0, "off")
		c.SetEnabled(true)
		expect(time.Second, 1, "turned on")
		if _, ok := c.Available(); !ok {
			t.Fatal("the new version is not reported")
		}
		c.SetEnabled(true)
		expect(time.Hour, 1, "no change")
		status.Store(http.StatusForbidden)
		expect(interval, 3, "a day later: one failure and its retry")
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}
