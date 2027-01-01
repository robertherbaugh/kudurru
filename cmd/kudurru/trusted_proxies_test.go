package main

import (
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The wide entries must be named one by one; a pod network and a single
// address must not be.
var (
	wideProxyEntries   = []string{"10.0.0.0/8", "0.0.0.0/0", "::/0"}
	narrowProxyEntries = []string{"10.244.0.0/16", "192.168.1.5", "fd00::/64"}
)

func TestDoctorWarnsOnWideTrustedProxies(t *testing.T) {
	h := newHarness(t)
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = busy.Close() }()
	data := t.TempDir()
	if err := os.Chmod(data, 0o750); err != nil { //nolint:gosec // G302: the mode doctor expects of a dataDir
		t.Fatal(err)
	}
	cfg := doctorConfig(t, data, busy)
	doctor := func(entries []string) string {
		t.Helper()
		t.Setenv("KUDURRU_LISTENERS__API__TRUSTEDPROXIES", strings.Join(entries, ","))
		out, _, err := h.run("--config", cfg, "doctor", "--skip-api", "--skip-ports", "--vip-run-dir", t.TempDir(), "--keepalived-config", filepath.Join(t.TempDir(), "none"))
		if err != nil {
			t.Fatalf("a wide range must not fail doctor: %v\n%s", err, out)
		}
		return out
	}
	out := doctor(append(append([]string{}, narrowProxyEntries...), wideProxyEntries...))
	for _, e := range wideProxyEntries {
		if !strings.Contains(out, "proxies: WARN listeners.api.trustedProxies: "+e+" is a wide range") {
			t.Errorf("no warning for %s:\n%s", e, out)
		}
	}
	if !strings.Contains(out, "summary: 0 failed, 3 warnings") {
		t.Errorf("want exactly one warning for each wide entry:\n%s", out)
	}
	if out := doctor(narrowProxyEntries); strings.Contains(out, "proxies:") {
		t.Errorf("warning for narrow entries:\n%s", out)
	}
}

func TestRunServeWarnsOnWideTrustedProxies(t *testing.T) {
	cfg, _ := mountedTestConfig(t)
	cfg.Log.Level, cfg.Log.Format = "warn", "json"
	cfg.Listeners.API.TrustedProxies = append(append([]string{}, narrowProxyEntries...), wideProxyEntries...)
	// A local directory below a file stops the startup right after the warnings.
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.Node.LocalDir = filepath.Join(file, "local")

	stdout, originalLogger := os.Stdout, slog.Default()
	t.Cleanup(func() { os.Stdout = stdout; slog.SetDefault(originalLogger) })
	output, err := os.CreateTemp(t.TempDir(), "process-log")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = output.Close() }()
	os.Stdout = output
	err = runServe(t.Context(), cfg, "")
	os.Stdout = stdout
	if err == nil {
		t.Fatal("serve started without a local directory")
	}
	raw, readErr := os.ReadFile(output.Name())
	if readErr != nil {
		t.Fatal(readErr)
	}
	logged := string(raw)
	for _, e := range wideProxyEntries {
		if !strings.Contains(logged, `"entry":"`+e+`"`) {
			t.Errorf("no warning for %s (serve: %v):\n%s", e, err, logged)
		}
	}
	if n := strings.Count(logged, "listeners.api.trustedProxies contains a wide range"); n != len(wideProxyEntries) {
		t.Errorf("%d warnings, want %d:\n%s", n, len(wideProxyEntries), logged)
	}
}
