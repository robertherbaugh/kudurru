package main

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/blocking"
	"github.com/robertherbaugh/kudurru/internal/policy"
)

// A stored BlockList that does not compile, and that no policy uses, must not
// stop the serving generations of a SQLite node: before #333 the node was not
// ready, the API answered 503 generation_pending, also to the DELETE of the
// list, and after a restart DNS answered SERVFAIL.
func TestRunServeSQLiteBlockingFailedList(t *testing.T) {
	cfg := mountedBlockingConfig(t)
	cfg.Listeners.Metrics.Address = offlineFreeAddress(t, "tcp")
	inline := func(name string, lines ...string) map[string]any {
		return map[string]any{"apiVersion": "kudurru.io/v1alpha1", "kind": "BlockList", "metadata": map[string]any{"name": name, "namespace": "default"},
			"spec": map[string]any{"sources": []any{map[string]any{"inline": lines}}}}
	}
	failures := func(client *contractClient) map[string]string {
		t.Helper()
		var messages api.List[api.DiagnosisMessage]
		client.call(http.MethodGet, "/info/messages", nil, http.StatusOK, &messages)
		out := map[string]string{}
		for _, m := range messages.Items {
			if m.Reason == policy.ReasonLoadFailed {
				out[m.Object] = m.Message
			}
		}
		return out
	}
	assertFailed := func(client *contractClient, bad bool) {
		t.Helper()
		want := 0.0
		if bad {
			want = 1
		}
		if got := failures(client); len(got) != int(want) || bad && !strings.Contains(got["BlockList/default/bad"], "binary") {
			t.Fatalf("LoadFailed diagnoses: %v, want the bad list: %v", got, bad)
		}
		until := time.Now().Add(15 * time.Second)
		for {
			gotBad, foundBad := mountedMetric(t, cfg.Listeners.Metrics.Address, "kudurru_blocklist_failed", `list="default/bad"`)
			gotGood, foundGood := mountedMetric(t, cfg.Listeners.Metrics.Address, "kudurru_blocklist_failed", `list="default/blocked"`)
			if foundBad && gotBad == want && foundGood && gotGood == 0 {
				return
			}
			if time.Now().After(until) {
				t.Fatalf("kudurru_blocklist_failed: bad list %v (%v), want %v; good list %v (%v), want 0", gotBad, foundBad, want, gotGood, foundGood)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	waitReady := func() {
		t.Helper()
		until := time.Now().Add(15 * time.Second)
		for offlineHTTPStatus(cfg.Listeners.Ops.Address, "/healthz/ready") != http.StatusOK {
			if time.Now().After(until) {
				t.Fatal("the node did not become ready again")
			}
			time.Sleep(25 * time.Millisecond)
		}
	}

	// An object write answers when it is stored; the generation that serves it
	// follows.
	waitBlocked := func() {
		t.Helper()
		until := time.Now().Add(15 * time.Second)
		q := new(dns.Msg)
		q.SetQuestion("blocked.example.", dns.TypeA)
		for {
			answer, _, err := (&dns.Client{Timeout: time.Second}).Exchange(q, cfg.Listeners.DNS[0].Address)
			if err == nil && answer.Rcode == dns.RcodeNameError {
				return
			}
			if time.Now().After(until) {
				t.Fatal("the list written after the bad one is not served", answer, err)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}

	client, stop := startMountedBlocking(t, cfg)
	client.call(http.MethodPost, "/objects/blocklists", inline("bad", "a\x00b.example"), http.StatusCreated, nil)
	waitReady()
	// Writes after the bad list are served.
	client.call(http.MethodPost, "/objects/blocklists", inline("blocked", "blocked.example"), http.StatusCreated, nil)
	var stored map[string]any
	client.call(http.MethodGet, "/objects/policies/default/default", nil, http.StatusOK, &stored)
	stored["spec"] = map[string]any{"blockListRefs": []string{"blocked"}}
	client.call(http.MethodPut, "/objects/policies/default/default", stored, http.StatusOK, nil)
	waitBlocked()
	assertFailed(client, true)
	stop()

	// With the bad list stored, a restart serves, and the API still answers.
	client, stop = startMountedBlocking(t, cfg)
	assertMountedBlockingDNS(t, cfg, true)
	assertFailed(client, true)
	stored = nil
	client.call(http.MethodGet, "/objects/blocklists/default/bad", nil, http.StatusOK, &stored)

	// The corrected list applies without a restart.
	stored["spec"] = map[string]any{"sources": []any{map[string]any{"inline": []string{"corrected.example"}}}}
	client.call(http.MethodPut, "/objects/blocklists/default/bad", stored, http.StatusOK, nil)
	assertFailed(client, false)

	client.call(http.MethodGet, "/objects/blocklists/default/bad", nil, http.StatusOK, &stored)
	stored["spec"] = map[string]any{"sources": []any{map[string]any{"inline": []string{"a\x00b.example"}}}}
	client.call(http.MethodPut, "/objects/blocklists/default/bad", stored, http.StatusOK, nil)
	assertFailed(client, true)

	// A list in use that a change makes bad keeps its previous version.
	stored = nil
	client.call(http.MethodGet, "/objects/blocklists/default/blocked", nil, http.StatusOK, &stored)
	good := stored["spec"]
	stored["spec"] = map[string]any{"sources": []any{map[string]any{"inline": []string{"<html>"}}}}
	client.call(http.MethodPut, "/objects/blocklists/default/blocked", stored, http.StatusOK, nil)
	if got := failures(client)["BlockList/default/blocked"]; !strings.HasSuffix(got, blocking.PreviousInUse) {
		t.Fatalf("diagnosis of the changed list: %q", got)
	}
	waitReady()
	assertMountedBlockingDNS(t, cfg, true)
	stored = nil
	client.call(http.MethodGet, "/objects/blocklists/default/blocked", nil, http.StatusOK, &stored)
	stored["spec"] = good
	client.call(http.MethodPut, "/objects/blocklists/default/blocked", stored, http.StatusOK, nil)

	client.call(http.MethodDelete, "/objects/blocklists/default/bad", nil, http.StatusNoContent, nil)
	if got := failures(client); len(got) != 0 {
		t.Fatal("the deleted list is still diagnosed", got)
	}
	waitReady()
	assertMountedBlockingDNS(t, cfg, true)
	stop()
}
