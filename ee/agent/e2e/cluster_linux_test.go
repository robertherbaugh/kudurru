package e2e

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
)

// joinedBy makes a second node that joins this one as docs/deploy/sqlite-join.md says.
func (n *node) joinedBy(name, addr string) *node {
	n.w.t.Helper()
	w := n.w
	// A review holds for one state of the store, and the controller of a fresh node still
	// writes, so a refused one is made again as a person would.
	reviewed := func(path string, more object) (answer []byte) {
		w.t.Helper()
		w.eventually(time.Minute, "POST "+path, func() bool {
			var body object
			n.must(http.MethodGet, "/cluster/enrollment", nil, http.StatusOK, &body)
			command := object{"reason": "test"}
			for _, k := range []string{"clusterID", "memberID", "sourceDigest", "ownerDigest"} {
				command[k] = body[k]
			}
			for k, v := range more {
				command[k] = v
			}
			code, data := n.call(http.MethodPost, path, command)
			answer = data
			if code != http.StatusOK {
				time.Sleep(time.Second)
			}
			return code == http.StatusOK
		})
		return answer
	}
	reviewed("/cluster/activate", object{"name": n.name, "address": n.addr + ":8082"})
	n.restart()
	n.listening()

	second := w.newNode(name, addr)
	address := addr + ":8082"
	ticket := reviewed("/cluster/join-token", object{"name": name, "address": address, "expiresAt": time.Now().Add(5 * time.Minute).UTC().Truncate(time.Second)})
	invitation := regexp.MustCompile(`"invitation":"([^"]+)"`).FindSubmatch(ticket)
	if invitation == nil {
		w.t.Fatal("there is no invitation")
	}
	file := filepath.Join(second.dir(), "invitation")
	w.check(os.WriteFile(file, invitation[1], 0o600))
	second.setenv("KUDURRU_LICENSE_KEY_FILE", "")
	c, err := second.spawn("cluster", "join", "--offline", "--data-dir", second.data(), "--invitation-file", file, "--confirm-name", name, "--confirm-address", address)
	w.check(err)
	if err := c.Wait(); err != nil {
		w.t.Fatalf("cluster join: %v\n%s", err, second.log.String())
	}
	second.start()
	second.listening()
	return second
}

// TestCluster has a laptop on two nodes of a SQLite cluster: it enrolls through the follower,
// goes on with either node, and what the administrator changes on the primary reaches it.
func TestCluster(t *testing.T) {
	w := newWorld(t)
	var a, b *node
	w.step("two nodes", func() {
		a = w.newNode("kdr-dns1", "192.168.50.10")
		a.start()
		a.prepare(w.license(5, 2, longLicense))
		b = a.joinedBy("kdr-dns2", "192.168.50.11")
		b.must(http.MethodPut, "/license", object{"key": w.license(5, 2, longLicense)}, http.StatusOK, nil)
		a.settings(object{"endpoints": []object{endpoint("one", a.addr+":"+devicePort, "lan"), endpoint("two", b.addr+":"+devicePort, "lan")}})
		w.eventually(time.Minute, "the follower has the settings", func() bool { return b.setup().Instance == a.setup().Instance && len(b.setup().Pins) == 1 })
		if a.setup().Pins[0] != b.setup().Pins[0] {
			w.t.Fatal("the nodes have different pins")
		}
		w.install()
	})
	w.step("enrollment through the follower", func() {
		b.refused(http.MethodPost, "/devices/tokens", object{}, http.StatusServiceUnavailable, "primary_required")
		link := a.link(nil)
		a.fault(reject)
		w.eventually(time.Minute, "the follower has the token", func() bool {
			var tokens struct {
				Items []struct {
					ID string `json:"id"`
				} `json:"items"`
			}
			b.must(http.MethodGet, "/devices/tokens", nil, http.StatusOK, &tokens)
			return len(tokens.Items) == 1
		})
		out, code := w.enroll(link)
		if code != 0 {
			w.t.Fatalf("exit %d: %s", code, out)
		}
		w.until(10*time.Second, ipc.StateProtected)
		name := unique("first")
		if got, took := w.ask(name, 5*time.Second); got != viaServer {
			w.t.Errorf("the first name: %q after %s", got, took)
		}
		w.credential()
		if s, _ := w.status(); s.Server != b.name {
			w.t.Errorf("connected to %+v", s)
		}
	})
	w.step("both nodes show the report", func() {
		w.reported(a, "protected", "two")
		w.reported(b, "protected", "two")
		if d := a.device(); d.Status.Node != b.name {
			w.t.Errorf("the primary says that %s saw it", d.Status.Node)
		}
	})
	w.step("a change on the primary reaches the follower", func() {
		a.patch(object{"group": "default/kids"})
		took := w.eventually(time.Minute, "the policy of the new group", func() bool {
			name := strings.TrimSuffix(unique("policy"), "example.com") + blockedForKids
			got, _ := w.ask(name, 5*time.Second)
			return got == ""
		})
		w.t.Logf("after %s", took.Round(time.Millisecond))
		w.policy(blockedForKids)
		a.patch(object{"group": "default/laptops"})
	})
	w.step("the follower goes away", func() {
		a.heal()
		b.kill()
		w.answers("one node left", viaServer, 4)
		w.until(10*time.Second, ipc.StateProtected)
		w.eventually(5*time.Second, "the agent is on the primary", func() bool { s, _ := w.status(); return s.Server == a.name })
		b.start()
	})
	w.step("the primary goes away", func() {
		w.eventually(time.Minute, "the follower serves", func() bool { return b.setup().Listener.State == "listening" })
		a.stop()
		w.answers("only the follower is left", viaServer, 4)
		w.restart()
		w.until(30*time.Second, ipc.StateProtected)
		w.through(viaServer)
		if s, _ := w.status(); s.Server != b.name {
			w.t.Errorf("connected to %+v", s)
		}
		w.reported(b, "protected", "two")
	})
	w.step("the licenses are gone", func() {
		a.start()
		for _, n := range []*node{a, b} {
			w.check(os.Remove(n.data() + "/license.key"))
			n.restart()
		}
		a.refused(http.MethodPost, "/devices/tokens", object{}, http.StatusPaymentRequired, "license_required")
		w.back(backAlone)
		w.policy(blockedForLaptops)
	})
	w.step("revoked on the primary while it uses the follower", func() {
		a.fault(reject)
		w.eventually(30*time.Second, "the agent is on the follower", func() bool {
			w.ask(unique("move"), 5*time.Second)
			s, _ := w.status()
			return s.Server == b.name && s.State == ipc.StateProtected
		})
		a.revoke(a.device().ID)
		took := w.eventually(time.Minute, "the follower refuses it", func() bool {
			got, _ := w.ask(unique("revoked"), 5*time.Second)
			return got == viaNetwork
		})
		w.t.Logf("after %s", took.Round(time.Millisecond))
		if d := b.devices(); len(d) != 0 {
			w.t.Errorf("%+v", d)
		}
	})
	w.step("no secret anywhere", func() { w.noSecrets(nil) })
	w.step("removal", func() { w.remove() })
}

// TestStatic has a laptop on two nodes that take everything from files: its credential is
// made on another machine, and neither node has a license.
func TestStatic(t *testing.T) {
	w := newWorld(t)
	var one, two *node
	const instance = "home-server-1"
	var link string
	static := func(n *node, peers ...*node) {
		w.t.Helper()
		list := []object{}
		for _, p := range peers {
			list = append(list, object{"name": p.name, "address": p.addr + ":8082"})
		}
		n.config["cluster"] = object{"role": "static", "peers": list}
		n.config["objectsDir"] = filepath.Join(n.dir(), "objects.d")
		n.config["devices"] = object{"enabled": true, "instance": instance, "defaultGroup": "default/laptops",
			"endpoints": []object{endpoint("one", one.addr+":"+devicePort, "lan"), endpoint("two", two.addr+":"+devicePort, "lan")}}
	}
	w.step("a device in a file", func() {
		one, two = w.newNode("kdr-dns1", "192.168.50.10"), w.newNode("kdr-dns2", "192.168.50.11")
		key, file := filepath.Join(w.work, "encryption.key"), filepath.Join(w.work, "device.yaml")
		w.check(os.WriteFile(key, []byte(w.key+"\n"), 0o600))
		out := w.must("", one.program, "devices", "provision", "--offline", "--name", "danas-laptop", "--group", "default/laptops", "--instance", instance,
			"--endpoint", "https://"+one.addr+":"+devicePort, "--endpoint", "https://"+two.addr+":"+devicePort, "--encryption-key-file", key, "-o", file)
		link = regexp.MustCompile(`kudurru-agent://enroll#[A-Za-z0-9_-]+`).FindString(out)
		device, err := os.ReadFile(file) //nolint:gosec // G304: of this test
		w.check(err)
		for _, n := range []*node{one, two} {
			static(n, one, two)
			dir := n.config["objectsDir"].(string)
			w.check(os.MkdirAll(dir, 0o700))
			w.check(os.WriteFile(dir+"/device.yaml", device, 0o600)) //nolint:gosec // G703: of this test
			w.check(os.WriteFile(dir+"/group.yaml", fmt.Appendf(nil, `apiVersion: kudurru.io/v1alpha1
kind: ClientGroup
metadata: {name: laptops, namespace: default}
spec: {}
---
apiVersion: kudurru.io/v1alpha1
kind: BlockList
metadata: {name: default, namespace: default}
spec: {sources: [{inline: ["||%s^"]}]}
---
apiVersion: kudurru.io/v1alpha1
kind: Policy
metadata: {name: default, namespace: default}
spec: {clientGroupRefs: [laptops], blockListRefs: [default], blockMode: nxdomain}
`, blockedForLaptops), 0o600))
			n.start()
			n.listening()
		}
	})
	w.step("the link holds a ready credential", func() {
		w.install()
		w.connect(link)
		w.policy(blockedForLaptops)
		d := one.device()
		if d.Name != "danas-laptop" || d.Credentials[0].ID != w.credential().Credential[4:16] {
			w.t.Errorf("%+v", d)
		}
		w.reported(one, "protected", "one")
	})
	w.step("either node is enough", func() {
		one.kill()
		w.answers("the second node", viaServer, 4)
		w.policy(blockedForLaptops)
		one.start()
		one.listening()
		two.stop()
		w.answers("the first node", viaServer, 4)
	})
	w.step("a node is built again without a license", func() {
		// The first node has never seen a key, and its data is gone.
		w.check(os.RemoveAll(two.data()))
		two.start()
		two.listening()
		one.kill()
		w.answers("the new node", viaServer, 3)
		w.policy(blockedForLaptops)
		w.reported(two, "protected", "two")
		two.refused(http.MethodPost, "/devices/tokens", object{}, http.StatusServiceUnavailable, "read_only")
	})
	w.step("its file is taken away", func() {
		w.check(os.Remove(two.config["objectsDir"].(string) + "/device.yaml"))
		took := w.eventually(time.Minute, "the node refuses it", func() bool {
			got, _ := w.ask(unique("removed"), 5*time.Second)
			return got == viaNetwork
		})
		w.t.Logf("after %s", took.Round(time.Millisecond))
	})
	w.step("removal", func() { w.noSecrets(nil); w.remove() })
}
