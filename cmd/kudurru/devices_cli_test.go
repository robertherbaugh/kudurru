package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/apiclient"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/devicetls"
)

// devicesCLI runs `kudurru devices` against a mounted node with an API token.
type devicesCLI struct {
	*harness
	server string
}

func newDevicesCLI(t *testing.T, admin *deviceAdmin) *devicesCLI {
	t.Helper()
	var token api.CreatedToken
	admin.await(http.MethodPost, "/auth/tokens", api.CreateTokenRequest{Description: "cli"}, http.StatusCreated, &token)
	return &devicesCLI{server: strings.TrimSuffix(admin.base, api.BasePath), harness: &harness{
		t: t, cfgPath: filepath.Join(t.TempDir(), "cli.yaml"), env: map[string]string{"KUDURRU_TOKEN": token.Token}, keyring: &memKeyring{}}}
}

// ok runs a command that works; right after the start a node may still be busy with its
// own publications, which it says with 503.
func (c *devicesCLI) ok(args ...string) (string, string) {
	c.t.Helper()
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		out, errOut, err := c.run(append([]string{"--server", c.server}, args...)...)
		var refusal *apiclient.Error
		if errors.As(err, &refusal) && refusal.StatusCode == http.StatusServiceUnavailable && time.Now().Before(end) {
			continue
		}
		if err != nil {
			c.t.Fatalf("kudurru %s: %v\n%s\n%s", strings.Join(args, " "), err, out, errOut)
		}
		return out, errOut
	}
}

func (c *devicesCLI) fails(want string, args ...string) {
	c.t.Helper()
	_, _, err := c.run(append([]string{"--server", c.server}, args...)...)
	if err == nil || !strings.Contains(err.Error(), want) {
		c.t.Fatalf("kudurru %s: error %v, want %q", strings.Join(args, " "), err, want)
	}
}

// TestDevicesOutput is what the commands print for a person: no sentence with a hole, no
// address that only a container has, and a word about the previews.
func TestDevicesOutput(t *testing.T) {
	seen := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	setup := api.DeviceSetup{Enabled: true, Outside: api.DeviceOutside{LastSeen: &seen}, Bundle: "kdl1_abc"}
	printed := func() string {
		var b bytes.Buffer
		if err := printDeviceSetup(&b, setup, nil, false); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	if out := printed(); strings.Contains(out, "through") || !regexp.MustCompile(`(?m)^outside: +2026-12-01 \S+$`).MatchString(out) || !strings.Contains(out, "link:        kdl1_abc (") {
		t.Error(out)
	}
	setup.Outside.Endpoint, setup.Bundle = "away", ""
	if out := printed(); !strings.Contains(out, " through away\n") || strings.Contains(out, "link:") {
		t.Error(out)
	}
	setup.Enabled, setup.Listener.Address = false, "0.0.0.0:8443"
	if out := printed(); !strings.Contains(out, "suggestion:  the address of the computer that runs kudurru") {
		t.Error(out)
	}

	var b bytes.Buffer
	if err := printEnrollment(&b, "Enrollment link x:", "kudurru-agent://enroll#x", api.DeviceCommands{Linux: "l", MacOS: "m", Windows: "w", MSI: "i"}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"run one of these commands there", "have not been tried on a laptop yet", "\nLinux:\n  l\n", "macOS (preview):\n  m\n", "Windows (preview), PowerShell as administrator:\n  w\n"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("%q is missing in\n%s", want, &b)
		}
	}
}

var deviceLinkPattern = regexp.MustCompile(regexp.QuoteMeta(deviceproto.LinkPrefix) + `[A-Za-z0-9_-]+`)

func TestRunServeDevicesCLI(t *testing.T) {
	cfg := devicesConfig(t)
	startLicensedMount(t, cfg, deviceSeatsKey(t, 5))
	admin := newDeviceAdmin(t, cfg.Listeners.API.Address, devicesPassword)
	c := newDevicesCLI(t, admin)
	awaitDeviceZone(t, cfg.Listeners.DNS[0].Address)

	if out, _ := c.ok("devices", "setup"); !strings.Contains(out, "devices:     off") {
		t.Fatal(out)
	}
	c.fails("--endpoint is required", "devices", "setup", "--enable")
	c.fails("need --enable", "devices", "setup", "--endpoint", "https://192.0.2.1:8443")
	out, _ := c.ok("devices", "setup", "--enable", "--endpoint", "https://"+cfg.Listeners.Devices.Address, "--check")
	if !strings.Contains(out, "listening") || !regexp.MustCompile(`home +https://\S+/dns-query +lan +auto +ok`).MatchString(out) {
		t.Fatal(out)
	}
	if setup := admin.awaitListener(api.DeviceListenerListening); !setup.InstanceSaved || setup.Instance == "" {
		t.Fatalf("the identity of the server was not saved: %+v", setup)
	}

	// The link reaches the laptop as a person copies it from the output.
	out, errOut := c.ok("devices", "add", "--description", "one laptop")
	link := deviceLinkPattern.FindString(out)
	if !strings.Contains(out, "sudo kudurru-agent enroll -") || !strings.Contains(out, "for one device, until ") || !strings.Contains(errOut, "Away from home") {
		t.Fatal(out, errOut)
	}
	laptop := newLaptop(t, link, "annas-laptop").enroll()
	laptop.resolves()

	var list api.DeviceList
	out, _ = c.ok("devices", "list", "-o", "json")
	if err := json.Unmarshal([]byte(out), &list); err != nil || len(list.Items) != 1 || list.Items[0].Name != "annas-laptop" || list.Enrollment.Limit != 5 {
		t.Fatal(err, out)
	}
	if out, _ = c.ok("devices", "list", "--state", "pending"); out != "" {
		t.Fatal(out)
	}
	// Every command takes the ID as well as the name.
	for _, id := range []string{laptop.device.ID, "annas-laptop"} {
		if out, _ = c.ok("devices", "get", id); !strings.Contains(out, laptop.device.ID) || !strings.Contains(out, "annas-laptop") {
			t.Fatal(out)
		}
	}
	c.fails(`no device with the ID or the name "nobody"`, "devices", "get", "nobody")

	if out, _ = c.ok("query", devicesName, "--device", "annas-laptop"); !strings.Contains(out, devicesAddress) {
		t.Fatal(out)
	}
	if out, _ = c.ok("devices", "removal-code", "annas-laptop"); !regexp.MustCompile(`[0-9A-Z]{5}-[0-9A-Z]{5}`).MatchString(out) {
		t.Fatal(out)
	}

	c.ok("devices", "disable", "annas-laptop")
	laptop.refused(deviceproto.RefusalDisabled)
	c.fails("is disabled", "devices", "add", "--device", "annas-laptop")
	c.ok("devices", "enable", "annas-laptop")
	laptop.resolves()
	admin.await(http.MethodPost, "/objects/clientgroups", map[string]any{"apiVersion": "kudurru.io/v1alpha1", "kind": "ClientGroup",
		"metadata": map[string]any{"name": "laptops", "namespace": "default"}, "spec": map[string]any{}}, http.StatusCreated, nil)
	c.ok("devices", "move", "annas-laptop", "--group", "default/laptops")
	if got := admin.device(laptop.device.ID).Group; got != "default/laptops" {
		t.Fatal(got)
	}

	// A link for this device keeps the record; a new machine gets a new credential.
	out, _ = c.ok("devices", "add", "--device", "annas-laptop")
	again := newLaptop(t, deviceLinkPattern.FindString(out), "annas-new-laptop").enroll()
	if again.device.ID != laptop.device.ID {
		t.Fatal("a second record", again.device)
	}
	again.resolves()

	// Approval.
	out, _ = c.ok("devices", "tokens", "create", "--uses", "3", "--expires", "2h", "--approval", "-o", "json")
	var made api.DeviceTokenCreated
	if err := json.Unmarshal([]byte(out), &made); err != nil || made.MaxUses != 3 || !made.RequireApproval {
		t.Fatal(err, out)
	}
	pending := newLaptop(t, made.Link, "bobs-laptop").enroll()
	pending.refused(deviceproto.RefusalPending)
	c.ok("devices", "approve", "bobs-laptop", "--name", "bobs-new-name", "--owner", "bob", "--group", "default/laptops")
	pending.resolves()
	if d := admin.device(pending.device.ID); d.Name != "bobs-new-name" || d.Owner != "bob" || d.Group != "default/laptops" {
		t.Fatalf("%+v", d)
	}

	out, _ = c.ok("devices", "tokens", "list")
	if !strings.Contains(out, made.ID) || !strings.Contains(out, "1/3") || strings.Contains(out, made.Secret) {
		t.Fatal(out)
	}
	_, _, err := c.run("--server", c.server, "devices", "tokens", "delete", made.Link)
	if err == nil || strings.Contains(err.Error(), made.Secret) || strings.Contains(err.Error(), made.Bundle) {
		t.Fatal("a link in place of an ID must be refused and not repeated:", err)
	}
	c.ok("devices", "tokens", "delete", made.ID)

	c.ok("devices", "revoke", "annas-laptop", pending.device.ID)
	again.refused(deviceproto.RefusalUnknown)
	pending.refused(deviceproto.RefusalUnknown)

	// A profile needs an endpoint that every system trusts. Here only the settings say so.
	admin.await(http.MethodPatch, "/settings", map[string]any{"devices": map[string]any{"endpoints": []map[string]any{
		{"id": "home", "dns": "https://" + cfg.Listeners.Devices.Address + deviceproto.DNSPath, "scope": "lan"},
		{"id": "away", "dns": "https://192.0.2.44/dns-query", "scope": "public", "trust": "webpki"}}}}, http.StatusOK, nil)
	c.fails("-o names the file", "devices", "profile", "create", "--name", "Phone", "--platform", "apple", "--endpoint", "away", "-o", "json")
	file := filepath.Join(t.TempDir(), "phone.mobileconfig")
	profile := []string{"devices", "profile", "create", "--name", "Phone of Anna", "--platform", "apple", "--endpoint", "away"}
	out, _ = c.ok(append(profile, "-o", file)...)
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0o600 || out != "" {
		t.Fatal(err, info, out)
	}
	data, err := os.ReadFile(file) //nolint:gosec // G304: the test's own file
	if err != nil || !bytes.Contains(data, []byte("https://192.0.2.44/dns-query/kdd-")) {
		t.Fatal(err, "the profile holds no address")
	}
	c.fails("exists already", append(profile, "-o", file)...)
	if out, _ = c.ok("devices", "profile", "create", "--name", "PC", "--platform", "windows", "--endpoint", "away"); !strings.Contains(out, "Template: https://192.0.2.44/dns-query/kdd-") {
		t.Fatal(out)
	}
}

// provisionArgs are the arguments of `devices provision` for one node.
func provisionArgs(t *testing.T, name, instance, endpoint string, key []byte) (args []string, file string) {
	t.Helper()
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "encryption.key")
	if err := os.WriteFile(keyFile, []byte(base64.StdEncoding.EncodeToString(key)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	file = filepath.Join(dir, name+".yaml")
	return []string{"devices", "provision", "--offline", "--name", name, "--group", "default/laptops", "--instance", instance,
		"--endpoint", endpoint, "--encryption-key-file", keyFile, "-o", file}, file
}

func TestDevicesProvision(t *testing.T) {
	h := newHarness(t)
	key := bytes.Repeat([]byte{5}, 32)
	args, file := provisionArgs(t, "annas-laptop", "home-server-1", "https://192.0.2.9:8443", key)
	out, errOut, err := h.run(args...)
	if err != nil {
		t.Fatal(err, errOut)
	}
	bundle, err := deviceproto.ParseBundle(deviceLinkPattern.FindString(out))
	if err != nil {
		t.Fatal(err, out)
	}
	pins, err := devicetls.Pins(key, nil)
	if err != nil || len(bundle.Pins) != 1 || bundle.Pins[0] != pins[0] || bundle.Instance != "home-server-1" || bundle.Token != "" {
		t.Fatalf("%v %+v", err, bundle)
	}
	if e := bundle.Resolve(); len(e) != 1 || e[0].DNS != "https://192.0.2.9:8443/dns-query" || e[0].Trust != deviceproto.TrustPin || e[0].Scope != deviceproto.ScopePublic {
		t.Fatalf("%+v", e)
	}
	data, err := os.ReadFile(file) //nolint:gosec // G304: the test's own file
	if err != nil {
		t.Fatal(err)
	}
	var d devicev1.Device
	if err := yaml.UnmarshalStrict(data, &d); err != nil || d.Validate() != nil {
		t.Fatal(err, d.Validate())
	}
	if d.Spec.Credentials[0].SHA256 != devicecred.Hash(bundle.Credential) || d.Name != d.Spec.Credentials[0].ID || d.Spec.EnrolledVia != devicev1.ViaFile {
		t.Fatalf("%+v", d)
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal(err, info.Mode())
	}
	for _, secret := range []string{bundle.Credential, base64.StdEncoding.EncodeToString(key)} {
		if bytes.Contains(data, []byte(secret)) || strings.Contains(errOut, secret) {
			t.Fatal("a secret outside of the link")
		}
	}
	if len(h.api.requested("")) != 0 {
		t.Fatal("an offline command talked to a server")
	}

	refused := func(want string, change func([]string) []string) {
		t.Helper()
		args, file := provisionArgs(t, "annas-laptop", "home-server-1", "https://192.0.2.9:8443", key)
		_, _, err := h.run(change(args)...)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error %v, want %q", err, want)
		}
		if _, err := os.Stat(file); err == nil {
			t.Error("a refused command wrote the file")
		}
	}
	with := func(more ...string) func([]string) []string {
		return func(a []string) []string { return append(a, more...) }
	}
	without := func(flag string, values int) func([]string) []string {
		return func(a []string) []string {
			for i := range a {
				if a[i] == flag {
					return append(append([]string{}, a[:i]...), a[i+1+values:]...)
				}
			}
			return a
		}
	}
	refused("--offline is required", without("--offline", 0))
	refused("--encryption-key-file is required", without("--encryption-key-file", 1))
	refused(`required flag(s) "output"`, without("-o", 1))
	refused("--group", with("--group", "laptops"))
	refused("spec.name", with("--name", "Anna's laptop"))
	refused("--endpoint", with("--endpoint", "http://192.0.2.9"))
	refused("spec.platform", with("--platform", "amiga"))
	refused("trust", with("--trust", "blindly"))
	bad := filepath.Join(t.TempDir(), "bad.key")
	if err := os.WriteFile(bad, []byte("not-a-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	refused("--encryption-key-file: session: key is neither", with("--encryption-key-file", bad))
}

// TestRunServeStaticProvisionedDevice is a node of a static cluster: its devices come from
// files, resolve and read their config, and nothing enrolls there.
func TestRunServeStaticProvisionedDevice(t *testing.T) {
	cfg := devicesConfig(t)
	cfg.Cluster = config.ClusterConfig{Role: "static", Peers: []config.StaticPeer{{Name: cfg.Node.Name, Address: "127.0.0.1:8082"}}}
	base := "https://" + cfg.Listeners.Devices.Address
	cfg.Devices.Enabled, cfg.Devices.Instance = true, "home-server-1"
	cfg.Devices.Endpoints = []config.DeviceEndpoint{{ID: "home", DNS: base + deviceproto.DNSPath, Scope: "lan"}}

	h := newHarness(t)
	args, file := provisionArgs(t, "annas-laptop", cfg.Devices.Instance, base, bytes.Repeat([]byte{8}, 32))
	out, _, err := h.run(args...)
	if err != nil {
		t.Fatal(err)
	}
	document, err := os.ReadFile(file) //nolint:gosec // G304: the test's own file
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"device.yaml": string(document), "group.yaml": "apiVersion: kudurru.io/v1alpha1\nkind: ClientGroup\nmetadata: {name: laptops, namespace: default}\nspec: {}\n"} {
		if err := os.WriteFile(filepath.Join(cfg.ObjectsDir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	startStaticMount(t, cfg) // without a license: devices of files are never refused
	awaitDeviceZone(t, cfg.Listeners.DNS[0].Address)

	laptop := newLaptop(t, deviceLinkPattern.FindString(out), "annas-laptop")
	laptop.wire = laptop.bundle.Credential
	eventually(t, 20*time.Second, "the device of the file", func() bool {
		got, err := laptop.ask(devicesName)
		return err == nil && got.address() == devicesAddress
	})
	got, answer := laptop.getConfig()
	if answer.status != http.StatusOK || got.Instance != "home-server-1" || got.Device.Name != "annas-laptop" || got.Tag != laptop.resolves().tag {
		t.Fatal(answer.status, string(answer.body))
	}
	if s := laptop.sendStatus(); s.status != http.StatusNoContent {
		t.Fatal(s.status, string(s.body))
	}

	// A token cannot even be made here, so one of another server stands for any.
	stranger := newLaptop(t, deviceLinkPattern.FindString(out), "bobs-laptop")
	stranger.secret, _ = devicecred.NewToken()
	if s := stranger.enrollOnce(); s.status != http.StatusServiceUnavailable || s.key() != "read_only" {
		t.Fatal(s.status, string(s.body))
	}
	admin := newDeviceAdmin(t, cfg.Listeners.API.Address, devicesPassword)
	if d := admin.device(laptop.bundle.Credential[4:16]); d.Name != "annas-laptop" || d.EnrolledVia != devicev1.ViaFile || d.Status == nil || d.Status.Protection != string(deviceproto.ProtectionProtected) {
		t.Fatalf("%+v", d)
	}
	if s := admin.do(http.MethodPost, "/devices/tokens", map[string]any{}); s.status != http.StatusServiceUnavailable || s.key() != api.KeyReadOnly {
		t.Fatal(s.status, string(s.body))
	}
	admin.want(http.MethodPut, "/license", map[string]any{"key": "a key"}, http.StatusNotImplemented, api.KeyNotImplemented)
}
