package main

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// startDevicesPair is a cluster of two complete SQLite nodes: a primary with devices turned
// on and a follower that joined it as the documentation says. Both serve the devices
// listener, and the follower reaches the primary only through the internal listener.
func startDevicesPair(t *testing.T, seats int) (primary *devicesNode, follower *devicesNode) {
	t.Helper()
	key := deviceSeatsKey(t, seats)
	cfg := devicesConfig(t)
	cfg.Node.Name = "node-a"
	stop := startLicensedMount(t, cfg, key)
	n := &devicesNode{cfg: cfg, deviceAdmin: newDeviceAdmin(t, cfg.Listeners.API.Address, devicesPassword)}
	n.turnOn(cfg.Listeners.Devices.Address, nil)
	review := func() map[string]any {
		t.Helper()
		var out api.ClusterEnrollmentInfo
		n.await(http.MethodGet, "/cluster/enrollment", nil, http.StatusOK, &out)
		return map[string]any{"clusterID": out.ClusterID, "memberID": out.MemberID, "sourceDigest": out.SourceDigest, "ownerDigest": out.OwnerDigest, "reason": "test"}
	}
	// The review holds for one state of the store. The controller of a fresh node still
	// writes status, so a refused one is reviewed again, as a person would.
	reviewed := func(path string, more map[string]any, want int, out any) {
		t.Helper()
		eventually(t, 30*time.Second, path, func() bool {
			body := review()
			for k, v := range more {
				body[k] = v
			}
			got := n.do(http.MethodPost, path, body)
			if got.status != want {
				t.Logf("POST %s: %d %s", path, got.status, got.body)
				return false
			}
			return out == nil || decodeInto(got.body, out)
		})
	}
	reviewed("/cluster/activate", map[string]any{"name": cfg.Node.Name, "address": cfg.Listeners.Internal.Address}, http.StatusOK, nil)
	stop()
	stop = startLicensedMount(t, cfg, key)
	n.stop, n.deviceAdmin = stop, newDeviceAdmin(t, cfg.Listeners.API.Address, devicesPassword)
	n.setup = n.awaitListener(api.DeviceListenerListening)

	second := devicesConfig(t)
	second.Node.Name = "node-b"
	second.ObjectsDir = ""
	second.Node.DataDir = filepath.Join(t.TempDir(), "node-b")
	var ticket api.ClusterJoinTokenReceipt
	reviewed("/cluster/join-token", map[string]any{"name": second.Node.Name, "address": second.Listeners.Internal.Address,
		"expiresAt": time.Now().Add(5 * time.Minute).UTC().Truncate(time.Second)}, http.StatusOK, &ticket)
	invitation := filepath.Join(t.TempDir(), "invitation")
	if err := os.WriteFile(invitation, []byte(ticket.Invitation), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runClusterJoin(t.Context(), clusterJoinOptions{directory: second.Node.DataDir, invitation: invitation, name: second.Node.Name, address: second.Listeners.Internal.Address, offline: true}); err != nil {
		t.Fatal(err)
	}
	f := &devicesNode{cfg: second, stop: startLicensedMount(t, second, key)}
	f.deviceAdmin = newDeviceAdmin(t, second.Listeners.API.Address, devicesPassword)
	f.setup = f.awaitListener(api.DeviceListenerListening)
	awaitDeviceZone(t, cfg.Listeners.DNS[0].Address)
	awaitDeviceZone(t, second.Listeners.DNS[0].Address)
	return n, f
}

func nodeDevicesURL(cfg *config.Config) string { return "https://" + cfg.Listeners.Devices.Address }

// TestRunServeDevicesFollower enrolls, reads and leaves through a follower.
func TestRunServeDevicesFollower(t *testing.T) {
	primary, follower := startDevicesPair(t, 3)
	if primary.setup.Instance != follower.setup.Instance || primary.setup.Pins[0] != follower.setup.Pins[0] {
		t.Fatalf("the nodes are not one server for a laptop: %+v %+v", primary.setup, follower.setup)
	}

	// The administration belongs to the primary, the enrollment does not.
	follower.want(http.MethodPost, "/devices/tokens", map[string]any{}, http.StatusServiceUnavailable, api.KeyPrimaryRequired)
	made := primary.token(map[string]any{"maxUses": 2})
	l := newLaptop(t, made.Link, "bobs-laptop").at(nodeDevicesURL(follower.cfg))
	eventually(t, time.Minute, "the link on the follower", func() bool {
		return l.call(http.MethodGet, deviceproto.PathHello, l.secret, nil).status == http.StatusOK
	})
	if got := l.enrollOnce(); got.status != http.StatusCreated { // not only at a later try
		t.Fatal(got.status, string(got.body))
	} else {
		l.enrolled(got)
	}
	l.resolves() // the first query, on the follower, after its pull
	l.at(nodeDevicesURL(primary.cfg)).resolves()

	// The answer is lost and the same request comes again, through the other node too.
	lost := &lostReply{next: l.transport}
	second := newLaptop(t, made.Link, "annas-laptop").at(nodeDevicesURL(follower.cfg))
	client := &http.Client{Transport: lost, Timeout: time.Minute}
	lost.next = second.transport
	lost.on.Store(true)
	if _, err := deviceTry(t.Context(), client, http.MethodPost, second.api+deviceproto.PathEnroll, second.request(), second.headers(second.secret)); !errors.Is(err, errLostReply) {
		t.Fatal(err)
	}
	for _, node := range []*devicesNode{follower, primary, follower} {
		at := second.at(nodeDevicesURL(node.cfg))
		if got := at.enrollOnce(); got.status != http.StatusOK {
			t.Fatal(node.cfg.Node.Name, got.status, string(got.body))
		}
		at.resolves()
		second.device = at.device
	}
	if list := primary.devices(); len(list.Items) != 2 || list.Enrollment.InUse != 2 {
		t.Fatalf("%+v", list.Items)
	}
	// A third machine learns from the follower what the primary says.
	if got := newLaptop(t, made.Link, "eves-laptop").at(nodeDevicesURL(follower.cfg)).enrollOnce(); got.status != http.StatusUnauthorized || got.key() != string(deviceproto.ErrKeyTokenUsed) {
		t.Fatal(got.status, string(got.body))
	}

	// Both nodes show what either of them saw.
	if got := l.sendStatus(); got.status != http.StatusNoContent {
		t.Fatal(got.status, string(got.body))
	}
	for _, n := range []*devicesNode{primary, follower} {
		list := n.devices()
		if list.Partial || len(list.Nodes) != 2 {
			t.Fatalf("%s: %+v", n.cfg.Node.Name, list.Nodes)
		}
		for _, d := range list.Items {
			if d.Name == "bobs-laptop" && (d.Status == nil || d.Status.Protection != string(deviceproto.ProtectionProtected)) {
				t.Fatalf("%s: %+v", n.cfg.Node.Name, d.Status)
			}
		}
	}

	// Revoked on the primary; the follower has it with its next pull.
	id := primary.devices().Items[0].ID
	revoked, stays := l, second
	if primary.device(id).Name == "annas-laptop" {
		revoked, stays = second, l
	}
	primary.await(http.MethodDelete, "/devices/"+id, nil, http.StatusNoContent, nil)
	revoked.at(nodeDevicesURL(primary.cfg)).refused(deviceproto.RefusalUnknown)
	revoked = revoked.at(nodeDevicesURL(follower.cfg))
	eventually(t, time.Minute, "the revocation on the follower", func() bool {
		got, err := revoked.ask(devicesName)
		return err == nil && got.refusal() == deviceproto.RefusalUnknown
	})

	// Leaving goes through the follower too.
	stays = stays.at(nodeDevicesURL(follower.cfg))
	stays.leave()
	stays.refused(deviceproto.RefusalUnknown)
	if list := primary.devices(); len(list.Items) != 0 {
		t.Fatalf("%+v", list.Items)
	}

	// Without the primary the follower goes on with DNS, config and status. An enrollment
	// has to wait, and the machine is told that nothing was changed.
	waiting := newLaptop(t, primary.token(map[string]any{}).Link, "carols-laptop")
	keeper := newLaptop(t, primary.token(map[string]any{}).Link, "daves-laptop").enroll().at(nodeDevicesURL(follower.cfg))
	eventually(t, time.Minute, "the device on the follower", func() bool {
		got, err := keeper.ask(devicesName)
		return err == nil && got.address() == devicesAddress && waiting.at(nodeDevicesURL(follower.cfg)).call(http.MethodGet, deviceproto.PathHello, waiting.secret, nil).status == http.StatusOK
	})
	primary.stop()
	keeper.resolves()
	if _, got := keeper.getConfig(); got.status != http.StatusOK {
		t.Fatal(got.status, string(got.body))
	}
	got := waiting.at(nodeDevicesURL(follower.cfg)).enrollOnce()
	if got.status != http.StatusServiceUnavailable || got.header.Get("Retry-After") == "" {
		t.Fatal(got.status, string(got.body))
	}
	if list := follower.devices(); !list.Partial || !strings.Contains(list.Nodes[len(list.Nodes)-1].Error+list.Nodes[0].Error, "did not answer") {
		t.Fatalf("%+v", list.Nodes)
	}
}
