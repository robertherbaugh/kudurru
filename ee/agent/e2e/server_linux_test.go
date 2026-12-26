package e2e

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/robertherbaugh/kudurru/internal/license"
)

func randomKey() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}

type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *logBuffer) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// node is one kudurru server in a network namespace of its own.
type node struct {
	w       *world
	name    string
	addr    string // in the network at home
	program string
	config  map[string]any
	env     []string
	log     *logBuffer
	cmd     *exec.Cmd
	done    chan struct{}
	client  *http.Client
	base    string // of the admin API
}

func (n *node) dir() string  { return filepath.Join(n.w.work, n.name) }
func (n *node) data() string { return filepath.Join(n.dir(), "data") }

// newNode makes a server in the network at home. It is not started yet.
func (w *world) newNode(name, addr string) *node {
	w.t.Helper()
	n := &node{w: w, name: name, addr: addr, base: "http://127.0.0.1:8080", program: filepath.Join(w.dir, "kudurru"), log: &logBuffer{}}
	w.sh(fmt.Sprintf(`ip netns add %[1]s
ip link add %[1]s-r netns %[2]s type veth peer name eth0 netns %[1]s`, name, router))
	w.in(router, "ip link set "+name+"-r master br-home up")
	w.in(name, fmt.Sprintf("ip link set lo up; ip addr add %s/24 dev eth0; ip link set eth0 up; ip route add default via %s", addr, home.router))
	w.check(os.MkdirAll(n.dir(), 0o700))
	n.config = map[string]any{
		"node":  map[string]any{"name": name, "dataDir": n.data()},
		"store": map[string]any{"driver": "sqlite"},
		"listeners": map[string]any{
			"dns":      []any{map[string]any{"address": addr + ":53", "protocols": []any{"udp", "tcp"}}},
			"api":      map[string]any{"address": "127.0.0.1:8080", "tls": map[string]any{"auto": "off"}},
			"ops":      map[string]any{"address": "127.0.0.1:8081"},
			"metrics":  map[string]any{"address": "127.0.0.1:9153"},
			"internal": map[string]any{"address": addr + ":8082"},
			"sockets":  1,
		},
		"upstreams": map[string]any{"groups": map[string]any{"default": map[string]any{"servers": []any{upstreamIP}, "timeout": "1s"}}},
		"auth":      map[string]any{"adminSocket": map[string]any{"path": filepath.Join(n.data(), "admin.sock")}},
		"log":       map[string]any{"level": "info", "format": "text"},
	}
	n.env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + n.dir(), "KUDURRU_ENCRYPTION_KEY=" + w.key, "KUDURRU_BOOTSTRAP_TOKEN=" + w.token, "KUDURRU_ADMIN_PASSWORD=" + adminPassword}
	n.client = &http.Client{Timeout: time.Minute, Transport: &http.Transport{DialContext: n.dialContext}}
	w.nodes = append(w.nodes, n)
	w.whole.Cleanup(func() {
		n.kill()
		if w.whole.Failed() {
			w.whole.Logf("%s:\n%s", n.name, tail(n.log.String(), 8000))
		}
		_ = exec.CommandContext(context.Background(), "ip", "netns", "del", n.name).Run() //nolint:gosec // G204: of this test
	})
	return n
}

const adminPassword = "e2e-Password-1" //nolint:gosec // G101: of a server in a container without a network

// dialContext connects from inside the namespace of the node.
func (n *node) dialContext(ctx context.Context, network, address string) (c net.Conn, err error) {
	err = there(n.name, func() (err error) {
		c, err = (&net.Dialer{}).DialContext(ctx, network, address)
		return err
	})
	return c, err
}

// section returns a part of the configuration, to change it before a start.
func (n *node) section(names ...string) map[string]any {
	m := n.config
	for _, name := range names {
		if m[name] == nil {
			m[name] = map[string]any{}
		}
		m = m[name].(map[string]any)
	}
	return m
}

// setenv replaces a variable; an empty value removes it.
func (n *node) setenv(name, value string) {
	n.env = slices.DeleteFunc(n.env, func(kv string) bool { return strings.HasPrefix(kv, name+"=") })
	if value != "" {
		n.env = append(n.env, name+"="+value)
	}
}

func (n *node) spawn(args ...string) (*exec.Cmd, error) {
	c := exec.CommandContext(context.Background(), n.program, args...) //nolint:gosec // G204: the server
	c.Env, c.Dir, c.Stdout, c.Stderr = n.env, n.dir(), n.log, n.log
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // kill ends dnsdist too
	return c, there(n.name, c.Start)
}

func (n *node) configFile() string { return filepath.Join(n.dir(), "kudurru.yaml") }

func (n *node) writeConfig() {
	n.w.t.Helper()
	b, err := json.Marshal(n.config) // YAML too
	n.w.check(err)
	n.w.check(os.WriteFile(n.configFile(), b, 0o600))
}

func (n *node) start() {
	n.w.t.Helper()
	n.writeConfig()
	c, err := n.spawn("serve", "--config", n.configFile())
	n.w.check(err)
	n.cmd, n.done = c, make(chan struct{})
	go func(done chan struct{}) { _ = c.Wait(); close(done) }(n.done)
	n.w.t.Helper()
	for at := time.Now(); ; time.Sleep(100 * time.Millisecond) {
		r, err := n.get("http://127.0.0.1:8081/healthz/ready")
		if err == nil && r == http.StatusOK {
			return
		}
		select {
		case <-n.done:
			n.w.t.Fatalf("%s ended:\n%s", n.name, tail(n.log.String(), 4000))
		default:
		}
		if time.Since(at) > time.Minute {
			n.w.t.Fatalf("%s is not ready: %d %v\n%s", n.name, r, err, tail(n.log.String(), 4000))
		}
	}
}

func (n *node) get(address string) (int, error) {
	r, err := http.NewRequestWithContext(context.Background(), http.MethodGet, address, nil)
	if err != nil {
		return 0, err
	}
	res, err := n.client.Do(r)
	if err != nil {
		return 0, err
	}
	_ = res.Body.Close()
	return res.StatusCode, nil
}

func (n *node) running() bool {
	if n.cmd == nil {
		return false
	}
	select {
	case <-n.done:
		return false
	default:
		return true
	}
}

// stop ends the server as docker stop does.
func (n *node) stop() {
	n.w.t.Helper()
	if !n.running() {
		return
	}
	_ = n.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-n.done:
	case <-time.After(40 * time.Second):
		n.w.t.Fatalf("%s does not stop\n%s", n.name, tail(n.log.String(), 4000))
	}
	n.client.CloseIdleConnections()
	if code := n.cmd.ProcessState.ExitCode(); code != 0 {
		n.w.t.Errorf("%s ended with %d\n%s", n.name, code, tail(n.log.String(), 4000))
	}
}

// kill ends it as a power cut does.
func (n *node) kill() {
	if n.running() {
		_ = syscall.Kill(-n.cmd.Process.Pid, syscall.SIGKILL)
		<-n.done
	}
	n.client.CloseIdleConnections()
}

func (n *node) restart() { n.w.t.Helper(); n.stop(); n.start() }

// call makes one request of the administrator.
func (n *node) call(method, path string, body any) (int, []byte) {
	n.w.t.Helper()
	var data []byte
	if body != nil {
		var err error
		data, err = json.Marshal(body)
		n.w.check(err)
	}
	r, err := http.NewRequestWithContext(n.w.t.Context(), method, n.base+"/api/v1"+path, bytes.NewReader(data))
	n.w.check(err)
	r.Header.Set("Authorization", "Bearer "+n.w.token)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	res, err := n.client.Do(r)
	if err != nil {
		return 0, []byte(err.Error())
	}
	defer func() { _ = res.Body.Close() }()
	out, err := io.ReadAll(res.Body)
	n.w.check(err)
	return res.StatusCode, out
}

// must repeats a request while the server says that it is not ready for it: a change is
// being published then.
func (n *node) must(method, path string, body any, want int, out any) {
	n.w.t.Helper()
	var code int
	var data []byte
	for at := time.Now(); time.Since(at) < time.Minute; time.Sleep(100 * time.Millisecond) {
		if code, data = n.call(method, path, body); code == want {
			if out != nil {
				n.w.check(json.Unmarshal(data, out))
			}
			return
		}
		if code != http.StatusServiceUnavailable && code != 0 {
			break
		}
	}
	n.w.t.Fatalf("%s: %s %s: status %d, want %d: %s", n.name, method, path, code, want, data)
}

// refused is a request that has to fail with a status and the key of the error.
func (n *node) refused(method, path string, body any, status int, key string) {
	n.w.t.Helper()
	var code int
	var data []byte
	var e struct {
		Error struct {
			Key string `json:"key"`
		} `json:"error"`
	}
	for at := time.Now(); time.Since(at) < 10*time.Second; time.Sleep(20 * time.Millisecond) {
		code, data = n.call(method, path, body)
		_ = json.Unmarshal(data, &e)
		if code != http.StatusServiceUnavailable || status == code {
			break // otherwise the server is just taking over a change
		}
	}
	if code != status || e.Error.Key != key {
		n.w.t.Fatalf("%s %s: status %d key %q, want %d %q: %s", method, path, code, e.Error.Key, status, key, data)
	}
}

type object = map[string]any

// apply creates an object.
func (n *node) apply(plural, kind, name string, spec object) {
	n.w.t.Helper()
	meta := object{"name": name, "namespace": "default"}
	n.must(http.MethodPost, "/objects/"+plural, object{"apiVersion": "kudurru.io/v1alpha1", "kind": kind, "metadata": meta, "spec": spec}, http.StatusCreated, nil)
}

// edit changes the settings of a group for the devices in it.
func (n *node) edit(group string, devices object) {
	n.w.t.Helper()
	path := "/objects/clientgroups/default/" + group
	for at := time.Now(); ; time.Sleep(200 * time.Millisecond) {
		var o object
		n.must(http.MethodGet, path, nil, http.StatusOK, &o)
		o["spec"].(object)["devices"] = devices
		delete(o, "status")
		code, data := n.call(http.MethodPut, path, o)
		if code == http.StatusOK {
			return
		}
		if code != http.StatusConflict && code != http.StatusServiceUnavailable || time.Since(at) > time.Minute {
			n.w.t.Fatalf("the group: %d %s", code, data)
		}
	}
}

// endpoint is an entry of devices.endpoints.
func endpoint(id, address, scope string) object {
	return object{"id": id, "dns": "https://" + address + "/dns-query", "scope": scope}
}

// settings changes the section devices of the settings.
func (n *node) settings(devices object) {
	n.w.t.Helper()
	n.must(http.MethodPatch, "/settings", object{"devices": devices}, http.StatusOK, nil)
}

type setup struct {
	Listener struct {
		State string `json:"state"`
		Error string `json:"error"`
	} `json:"listener"`
	Pins     []string `json:"pins"`
	Instance string   `json:"instance"`
	Bundle   string   `json:"bundle"`
	Outside  struct {
		LastSeen *time.Time `json:"lastSeen"`
		Endpoint string     `json:"endpoint"`
	} `json:"outside"`
	Enrollment struct {
		Allowed bool   `json:"allowed"`
		InUse   int    `json:"inUse"`
		Limit   int    `json:"limit"`
		Reason  string `json:"reason"`
	} `json:"enrollment"`
}

func (n *node) setup() (s setup) {
	n.w.t.Helper()
	n.must(http.MethodGet, "/devices/setup", nil, http.StatusOK, &s)
	return s
}

func (n *node) listening() setup {
	n.w.t.Helper()
	for at := time.Now(); ; time.Sleep(100 * time.Millisecond) {
		s := n.setup()
		if s.Listener.State == "listening" {
			return s
		}
		if time.Since(at) > 40*time.Second {
			n.w.t.Fatalf("the devices listener: %+v", s.Listener)
		}
	}
}

// link makes an enrollment link; the zero request is what "Add a device" sends.
func (n *node) link(request object) string {
	n.w.t.Helper()
	if request == nil {
		request = object{}
	}
	var made struct {
		ID     string `json:"id"`
		Secret string `json:"secret"`
		Link   string `json:"link"`
	}
	n.must(http.MethodPost, "/devices/tokens", request, http.StatusCreated, &made)
	n.w.secrets = append(n.w.secrets, made.Secret, made.Secret[17:])
	return made.Link
}

type gap struct {
	From   time.Time `json:"from"`
	To     time.Time `json:"to"`
	Reason string    `json:"reason"`
}

type device struct {
	ID          string `json:"id"`
	UID         string `json:"uid"`
	Version     string `json:"resourceVersion"`
	Name        string `json:"name"`
	Owner       string `json:"owner"`
	Group       string `json:"group"`
	State       string `json:"state"`
	Credentials []struct {
		ID        string     `json:"id"`
		CreatedAt time.Time  `json:"createdAt"`
		ExpiresAt *time.Time `json:"expiresAt"`
	} `json:"credentials"`
	Status *struct {
		LastSeen     time.Time `json:"lastSeen"`
		Address      string    `json:"address"`
		Node         string    `json:"node"`
		AgentVersion string    `json:"agentVersion"`
		Protection   string    `json:"protection"`
		Reason       string    `json:"reason"`
		Endpoint     string    `json:"endpoint"`
		Endpoints    []struct {
			ID     string `json:"id"`
			OK     bool   `json:"ok"`
			Reason string `json:"reason"`
		} `json:"endpoints"`
		Gaps   []gap `json:"gaps"`
		Tamper []struct {
			Kind string `json:"kind"`
		} `json:"tamper"`
	} `json:"status"`
}

func (n *node) devices() []device {
	n.w.t.Helper()
	var list struct {
		Items []device `json:"items"`
	}
	n.must(http.MethodGet, "/devices", nil, http.StatusOK, &list)
	return list.Items
}

// device returns the only one.
func (n *node) device() device {
	n.w.t.Helper()
	d := n.devices()
	if len(d) != 1 {
		n.w.t.Fatalf("%s has %d devices", n.name, len(d))
	}
	return d[0]
}

// patch changes the only device.
func (n *node) patch(fields object) {
	n.w.t.Helper()
	for at := time.Now(); ; time.Sleep(100 * time.Millisecond) {
		d := n.device()
		body := object{"uid": d.UID, "resourceVersion": d.Version}
		for k, v := range fields {
			body[k] = v
		}
		code, data := n.call(http.MethodPatch, "/devices/"+d.ID, body)
		if code == http.StatusOK {
			return
		}
		if code != http.StatusServiceUnavailable && code != http.StatusConflict || time.Since(at) > time.Minute {
			n.w.t.Fatalf("PATCH device: %d %s", code, data)
		}
	}
}

func (n *node) revoke(id string) {
	n.w.t.Helper()
	n.must(http.MethodDelete, "/devices/"+id, nil, http.StatusNoContent, nil)
}

// expose makes the router lead a port of its public address to this node.
func (n *node) expose(port, to string) {
	n.w.t.Helper()
	n.w.in(router, fmt.Sprintf("nft add element ip router ports '{ %s . %s : %s . %s }'", publicIP, port, n.addr, to))
}

// Faults of the way to the devices listener.
const (
	silent = "drop"                        // the packets disappear
	reject = "reject with tcp reset"       // nobody listens
	noHost = "reject with icmp type 1"     // the host cannot be reached
	forgot = "forgot the open connections" // of a router that was restarted: new ones work
)

func (n *node) fault(kind string) {
	n.w.t.Helper()
	n.heal()
	rules := fmt.Sprintf("add rule inet fault in tcp dport %s %s\n", devicePort, kind)
	if kind == silent {
		rules += fmt.Sprintf("add rule inet fault out tcp sport %s drop\n", devicePort)
	}
	if kind == forgot {
		ports := n.peers()
		if len(ports) == 0 {
			n.w.t.Fatal("the laptop has no connection to " + n.name)
		}
		set := "{ " + strings.Join(ports, ", ") + " }"
		rules = fmt.Sprintf("add rule inet fault in tcp dport %[1]s tcp sport %[2]s drop\nadd rule inet fault out tcp sport %[1]s tcp dport %[2]s drop\n", devicePort, set)
	}
	n.w.in(n.name, `nft -f - <<'END'
table inet fault {
  chain in { type filter hook input priority filter; }
  chain out { type filter hook output priority filter; }
}
`+rules+"END")
}

func (n *node) heal() {
	n.w.t.Helper()
	n.w.in(n.name, "nft delete table inet fault 2>/dev/null || true")
}

// peers are the ports of the open connections to the devices listener.
func (n *node) peers() []string {
	n.w.t.Helper()
	var out []string
	for line := range strings.Lines(n.w.in(n.name, "ss -tnH state established '( sport = :"+devicePort+" )'")) {
		f := strings.Fields(line)
		if _, port, err := net.SplitHostPort(f[len(f)-1]); err == nil {
			out = append(out, port)
		}
	}
	return out
}

// license signs a key with n devices that works for another while. The programs of this test
// trust its key pair, which hack/agent-server-e2e.sh made for this run.
func (w *world) license(devices, nodes int, left time.Duration) string {
	w.t.Helper()
	raw, err := os.ReadFile(filepath.Join(w.dir, "license.key"))
	w.check(err)
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(seed) != ed25519.SeedSize {
		w.t.Fatal(errors.Join(errors.New("license.key is not a key of licensegen"), err))
	}
	ends := time.Now().Add(left - license.Grace)
	key, err := license.Sign(ed25519.NewKeyFromSeed(seed), "agent-e2e", license.Claims{
		ID: "lic_" + rand.Text(), Licensee: "End to end", Plan: license.PlanEnterprise, Nodes: nodes, Devices: devices,
		IssuedAt: ends.AddDate(-1, 0, 0).Unix(), ExpiresAt: ends.Unix(),
	})
	w.check(err)
	w.secrets = append(w.secrets, key)
	return key
}

const longLicense = 400 * 24 * time.Hour

// household is the usual server: a license, one group for laptops, two endpoints as in 2.1
// of the specification, and policies that show which one applied.
func (w *world) household() *node {
	w.t.Helper()
	n := w.newNode("kdr-dns1", "192.168.50.10")
	n.start()
	n.prepare(w.license(5, 1, longLicense))
	return n
}

// Domains that only one group may not resolve.
const (
	blockedForLaptops = "tracker.example.com"
	blockedAtHome     = "at-home.example.com" // for the addresses of both networks
	blockedForKids    = "games.example.com"
)

func (n *node) prepare(key string) {
	n.w.t.Helper()
	n.must(http.MethodPut, "/license", object{"key": key}, http.StatusOK, nil)
	n.apply("clientgroups", "ClientGroup", "laptops", object{})
	n.apply("clientgroups", "ClientGroup", "kids", object{})
	n.apply("clientgroups", "ClientGroup", "addresses", object{"clients": []object{
		{"ip": home.laptop}, {"ip": cafeIP}, {"cidr": "192.168.0.0/16"}, {"cidr": "203.0.113.0/24"}}})
	for group, name := range map[string]string{"laptops": blockedForLaptops, "addresses": blockedAtHome, "kids": blockedForKids} {
		n.apply("blocklists", "BlockList", group, object{"sources": []object{{"inline": []string{"||" + name + "^"}}}})
		n.apply("policies", "Policy", group, object{"clientGroupRefs": []string{group}, "blockListRefs": []string{group}, "blockMode": "nxdomain", "priority": 10})
	}
	n.settings(object{"enabled": true, "defaultGroup": "default/laptops", "endpoints": []object{
		endpoint("home", n.addr+":"+devicePort, "lan"), endpoint("away", serverName+":"+devicePort, "public")}})
	n.expose(devicePort, devicePort)
	n.listening()
}
