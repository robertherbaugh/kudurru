package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/license"
)

// TestRunServeInstallLicense pastes keys into a running node (dev-docs/device-agent.md 8.1).
func TestRunServeInstallLicense(t *testing.T) {
	t.Setenv(license.EnvKey, "")
	t.Setenv(license.EnvKeyFile, "")
	sign := trustTestKey(t)
	claims := func(devices int, issued, expires time.Time) license.Claims {
		return license.Claims{Plan: license.PlanEnterprise, Nodes: 3, Devices: devices, IssuedAt: issued.Unix(), ExpiresAt: expires.Unix(),
			Features: []license.Feature{license.FeatureDevices, license.FeatureAudit}}
	}
	now := time.Now()
	good := sign(claims(7, now.Add(-time.Hour), now.Add(24*time.Hour)))
	expired := sign(claims(7, now.Add(-90*24*time.Hour), now.Add(-license.Grace-48*time.Hour)))
	later := claims(7, now, now.Add(96*time.Hour))
	later.NotBefore = now.Add(48 * time.Hour).Unix()
	early := sign(later)
	bad := good[:len(good)-6] + "AAAAAA"

	logged, restore := serveLog(t)
	cfg := devicesConfig(t)
	cfg.Log.Level = "debug"
	stop := startLicensedMount(t, cfg, "")
	restore()
	n := newDeviceAdmin(t, cfg.Listeners.API.Address, devicesPassword)
	file := filepath.Join(cfg.Node.DataDir, license.FileName)
	status := func() (out api.LicenseInfo) {
		t.Helper()
		n.await(http.MethodGet, "/license", nil, http.StatusOK, &out)
		return out
	}
	before := status()
	if before.State != license.StateCommunity || before.Devices != 0 {
		t.Fatalf("%+v", before)
	}
	for name, key := range map[string]string{"changed": bad, "expired": expired, "not valid yet": early, "text": "my license"} {
		got := n.want(http.MethodPut, "/license", map[string]any{"key": key}, http.StatusBadRequest, api.KeyInvalid)
		if bytes.Contains(got.body, []byte(key)) {
			t.Errorf("%s: the answer repeats the key", name)
		}
		if _, err := os.Stat(file); err == nil {
			t.Fatalf("%s: a refused key was written", name)
		}
	}
	if after := status(); after.State != before.State {
		t.Fatalf("%+v", after)
	}

	got := n.want(http.MethodPut, "/license", map[string]any{"key": "  " + good + "\n"}, http.StatusOK, "")
	var installed api.LicenseInfo
	if err := json.Unmarshal(got.body, &installed); err != nil || installed.State != license.StateActive || installed.Devices != 7 || installed.ID != "lic_t" {
		t.Fatal(err, string(got.body))
	}
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal(err, info)
	}
	data, err := os.ReadFile(file) //nolint:gosec // G304: the data directory of this test
	if err != nil || strings.TrimSpace(string(data)) != good {
		t.Fatal("the file does not hold the key", err)
	}
	// What the key covers works at once.
	if setup := n.turnOn(cfg.Listeners.Devices.Address, nil); !setup.Enrollment.Allowed || setup.Enrollment.Limit != 7 {
		t.Fatalf("%+v", setup.Enrollment)
	}
	n.token(map[string]any{})

	events := n.do(http.MethodGet, "/audit?limit=1000", nil)
	if !bytes.Contains(events.body, []byte(`"license.install"`)) || !bytes.Contains(events.body, []byte("lic_t")) {
		t.Errorf("no audit event: %s", events.body)
	}
	// A key is recognized by its signature part alone, whatever a log escapes.
	secrets := map[string]string{"key": good, "refused key": bad, "expired key": expired, "early key": early}
	for where, text := range map[string][]byte{"the audit log": events.body, "the log": logged(), "GET /license": n.do(http.MethodGet, "/license", nil).body} {
		for name, key := range secrets {
			if bytes.Contains(text, []byte(key)) || bytes.Contains(text, []byte(key[len(key)-40:])) {
				t.Errorf("%s contains the %s", where, name)
			}
		}
	}

	// It is there after a restart; a key of the host wins over it and cannot be replaced
	// from the dashboard.
	stop()
	stop = startLicensedMount(t, cfg, "")
	n = newDeviceAdmin(t, cfg.Listeners.API.Address, devicesPassword)
	if s := status(); s.Devices != 7 {
		t.Fatalf("%+v", s)
	}
	stop()
	host := sign(claims(3, now.Add(-time.Hour), now.Add(24*time.Hour)))
	startLicensedMount(t, cfg, host)
	n = newDeviceAdmin(t, cfg.Listeners.API.Address, devicesPassword)
	locked := n.want(http.MethodPut, "/license", map[string]any{"key": good}, http.StatusConflict, "license_source_locked")
	if !bytes.Contains(locked.body, []byte("--license-key")) || bytes.Contains(locked.body, []byte(host)) || bytes.Contains(locked.body, []byte(good)) {
		t.Errorf("%s", locked.body)
	}
	if s := status(); s.Devices != 3 {
		t.Fatalf("%+v", s)
	}
}

// TestLicenseInstallerSources: every source with a key before the key file locks it, a
// source that cannot be read as well, and KUDURRU_LICENSE_KEY_FILE does not when it names
// this file or one that is not there.
func TestLicenseInstallerSources(t *testing.T) {
	sign := trustTestKey(t)
	good := sign(license.Claims{Plan: license.PlanEnterprise, Nodes: 2, Devices: 4, Features: []license.Feature{license.FeatureDevices}})
	other := sign(license.Claims{Plan: license.PlanEnterprise, Nodes: 2, Devices: 9, Features: []license.Feature{license.FeatureDevices}})
	for name, c := range map[string]struct {
		flag   string
		env    func(dir string) map[string]string
		locked string
	}{
		"nothing":     {},
		"flag":        {flag: other, locked: "--license-key"},
		"environment": {env: func(string) map[string]string { return map[string]string{license.EnvKey: other} }, locked: license.EnvKey},
		"a file of the host that is missing": {env: func(dir string) map[string]string {
			return map[string]string{license.EnvKeyFile: filepath.Join(dir, "none")}
		}},
		"a file of the host that cannot be read": {env: func(dir string) map[string]string {
			return map[string]string{license.EnvKeyFile: dir}
		}, locked: license.EnvKeyFile},
		"the key file itself": {env: func(dir string) map[string]string {
			return map[string]string{license.EnvKeyFile: filepath.Join(dir, license.FileName)}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			env := map[string]string{}
			if c.env != nil {
				env = c.env(dir)
			}
			lic, err := newLicenseManager()
			if err != nil {
				t.Fatal(err)
			}
			sources := license.DefaultSources(c.flag, dir, func(k string) string { return env[k] })
			_ = lic.Load(sources)
			var log bytes.Buffer
			installer := newLicenseInstaller(lic, sources, dir, slog.New(slog.NewTextHandler(&log, nil)))
			status, err := installer.InstallLicenseKey(t.Context(), good)
			if c.locked == "" {
				if err != nil || status.Devices != 4 || lic.Status().Devices != 4 {
					t.Fatal(err, status)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.locked) || strings.Contains(err.Error(), other) || strings.Contains(err.Error(), good) {
				t.Fatalf("error %v, want %s and no key", err, c.locked)
			}
			if _, err := os.Stat(filepath.Join(dir, license.FileName)); err == nil {
				t.Fatal("a key was written although it cannot be used")
			}
			if strings.Contains(log.String(), good) {
				t.Fatal("the key is in the log")
			}
		})
	}
	// A directory that cannot be written changes nothing.
	lic, err := newLicenseManager()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "gone")
	sources := license.DefaultSources("", dir, func(string) string { return "" })
	if _, err := newLicenseInstaller(lic, sources, dir, slog.New(slog.DiscardHandler)).InstallLicenseKey(t.Context(), good); err == nil || strings.Contains(err.Error(), good) || lic.Status().Devices != 0 {
		t.Fatal(err, lic.Status())
	}
}
