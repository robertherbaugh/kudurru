package main

import (
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/updatecheck"
)

type updateTransport struct{ requests int }

func (u *updateTransport) RoundTrip(*http.Request) (*http.Response, error) {
	u.requests++
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"tag_name":"v0.3.0"}`))}, nil
}

// TestReloadUpdateCheck: updateCheck.enabled applies without a restart.
func TestReloadUpdateCheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		logger := slog.New(slog.DiscardHandler)
		github := &updateTransport{}
		updates := updatecheck.New(updatecheck.Options{Current: "v0.2.0", Logger: logger, Client: &http.Client{Transport: github}})
		go func() { _ = updates.Run(t.Context()) }()
		set := func(on bool) {
			next := &config.Config{UpdateCheck: config.UpdateCheck{Enabled: on}}
			applyReload(t.Context(), reloadTargets{logger: logger, updates: updates}, next, []string{"updateCheck.enabled"})
			time.Sleep(time.Second)
			synctest.Wait()
		}
		set(true)
		if _, ok := updates.Available(); !ok || github.requests != 1 {
			t.Fatalf("turned on: available %v after %d requests", ok, github.requests)
		}
		set(false)
		time.Sleep(72 * time.Hour)
		if _, ok := updates.Available(); ok || github.requests != 1 {
			t.Fatalf("turned off: available %v after %d requests", ok, github.requests)
		}
	})
}
