package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/auth/users"
	"github.com/robertherbaugh/kudurru/internal/config"
)

// TestRunServeKubeSessionsEndOnEveryReplica signs in on one of two real
// replicas, and ends the session on the other (D463).
func TestRunServeKubeSessionsEndOnEveryReplica(t *testing.T) {
	control := &envtest.Environment{BinaryAssetsDirectory: mountedKubeTestAssets(t), CRDDirectoryPaths: []string{"../../deploy/kustomize/crd/bases"}, ErrorIfCRDPathMissing: true}
	control.ControlPlane.GetAPIServer().Configure().Set("advertise-address", "127.0.0.1").Set("endpoint-reconciler-type", "none")
	t.Cleanup(func() {
		if err := control.Stop(); err != nil {
			t.Error(err)
		}
	})
	restConfig, err := control.Start()
	if err != nil {
		t.Fatal(err)
	}
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	admin, err := client.New(restConfig, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	var ns corev1.Namespace
	if err := admin.Get(t.Context(), client.ObjectKey{Name: "kube-system"}, &ns); err != nil {
		t.Fatal(err)
	}
	target, err := url.Parse(restConfig.Host)
	if err != nil {
		t.Fatal(err)
	}
	forward := httputil.NewSingleHostReverseProxy(target)
	if forward.Transport, err = rest.TransportFor(restConfig); err != nil {
		t.Fatal(err)
	}
	gate := httptest.NewServer(forward)
	t.Cleanup(gate.Close)
	const password = "shared-login-test-password" //nolint:gosec // G101: a test account
	configs := []*config.Config{offlineServeConfig(t, gate.URL), offlineServeConfig(t, gate.URL)}
	t.Setenv(users.EnvAdminPassword, password)
	t.Setenv(users.EnvAdminPasswordFile, "")
	for i, cfg := range configs {
		cfg.Node.Name = []string{"session-a", "session-b"}[i]
		cfg.Store.Kube.ExpectedClusterID = string(ns.UID)
		cfg.Store.Kube.StartupTimeout = config.Duration(5 * time.Second)
		cfg.Blocking.Enabled = false
		cfg.DNSSEC.Enabled = false
		source, err := json.Marshal(map[string]any{"store": map[string]any{"driver": "kube"}, "blocking": map[string]any{"enabled": false}, "dnssec": map[string]any{"enabled": false}})
		if err != nil {
			t.Fatal(err)
		}
		cfg.Source = filepath.Join(t.TempDir(), "kudurru.json")
		if err := os.WriteFile(cfg.Source, source, 0600); err != nil {
			t.Fatal(err)
		}
	}
	_ = startStaticMount(t, configs[0])
	stopB := startStaticMount(t, configs[1])

	type browser struct {
		answer string // the last answer, for messages
		cookie *http.Cookie
		csrf   string
	}
	hc := &http.Client{Timeout: 10 * time.Second}
	do := func(replica int, b *browser, method, path string, body, out any) int {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(t.Context(), method, "http://"+configs[replica].Listeners.API.Address+api.BasePath+path, bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if b.cookie != nil {
			req.AddCookie(b.cookie)
			req.Header.Set("X-Kudurru-CSRF", b.csrf)
		}
		res, err := hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		answer, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		if err != nil {
			t.Fatal(err)
		}
		b.answer = string(answer)
		for _, c := range res.Cookies() {
			if c.MaxAge >= 0 && c.Value != "" {
				b.cookie = &http.Cookie{Name: c.Name, Value: c.Value} //nolint:gosec // G124: a request cookie has no attributes
			}
		}
		if out != nil {
			if err := json.Unmarshal(answer, out); err != nil {
				t.Fatalf("%s %s: %d %s: %v", method, path, res.StatusCode, answer, err)
			}
		}
		return res.StatusCode
	}
	signIn := func(replica int) *browser {
		t.Helper()
		b := &browser{}
		var info api.SessionInfo
		if code := do(replica, b, http.MethodPost, "/auth/login", api.LoginRequest{Username: "admin", Password: password}, &info); code != http.StatusOK || b.cookie == nil {
			t.Fatalf("sign-in on replica %d: %d, cookie %v: %s", replica, code, b.cookie != nil, b.answer)
		}
		b.csrf = info.CSRF
		return b
	}
	want := func(replica int, b *browser, status int) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			code := do(replica, b, http.MethodGet, "/auth/me", nil, nil)
			if code == status {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("replica %d: %d, want %d: %s", replica, code, status, b.answer)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	laptop, phone := signIn(0), signIn(0)
	// The other replica accepts a session at once, without waiting for its watch.
	if code := do(1, laptop, http.MethodGet, "/auth/me", nil, nil); code != http.StatusOK {
		t.Fatalf("a new session on the other replica: %d", code)
	}
	want(1, phone, http.StatusOK)

	var list api.AuthList[api.SessionRecordInfo]
	if code := do(1, laptop, http.MethodGet, "/auth/sessions", nil, &list); code != http.StatusOK || len(list.Items) != 2 {
		t.Fatalf("sessions on the other replica: %d %+v", code, list.Items)
	}
	other := ""
	for _, s := range list.Items {
		if !s.Current {
			other = s.ID
		}
	}
	if code := do(1, laptop, http.MethodDelete, "/auth/sessions/"+other, nil, nil); code != http.StatusNoContent {
		t.Fatalf("ending the other session: %d", code)
	}
	want(1, phone, http.StatusUnauthorized)
	want(0, phone, http.StatusUnauthorized)
	want(0, laptop, http.StatusOK)

	// A restart neither ends a session nor brings one back.
	stopB()
	_ = startStaticMount(t, configs[1])
	want(1, laptop, http.StatusOK)
	want(1, phone, http.StatusUnauthorized)

	// Sign-out ends the copy of a cookie too.
	stolen := *laptop
	if code := do(0, laptop, http.MethodPost, "/auth/logout", nil, nil); code/100 != 2 {
		t.Fatalf("sign-out: %d", code)
	}
	want(0, &stolen, http.StatusUnauthorized)
	want(1, &stolen, http.StatusUnauthorized)
}
