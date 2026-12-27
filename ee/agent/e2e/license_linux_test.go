package e2e

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
)

// TestLicenseLapse lets a license end while a laptop is enrolled. Nothing changes for it, on
// any network, over restarts of both sides; only another device cannot be added
// (dev-docs/device-agent.md 10.3).
func TestLicenseLapse(t *testing.T) {
	w := newWorld(t)
	var n *node
	var spare string
	ends := time.Now().Add(75 * time.Second)
	state := func() string {
		var l struct {
			State string `json:"state"`
		}
		n.must(http.MethodGet, "/license", nil, http.StatusOK, &l)
		return l.State
	}
	works := func() {
		w.t.Helper()
		w.through(viaServer)
		w.policy(blockedForLaptops)
	}
	w.step("a license in its last minute", func() {
		n = w.newNode("kdr-dns1", "192.168.50.10")
		n.start()
		n.prepare(w.license(5, 1, time.Until(ends)))
		if s := state(); s != "grace" {
			w.t.Errorf("the license is %q", s)
		}
		spare = n.link(object{"maxUses": 5})
		w.install()
		w.connect(n.link(nil))
	})
	w.step("it ends while the server runs", func() {
		w.eventually(time.Until(ends)+10*time.Second, "the license is over", func() bool { return state() == "expired" })
		if s := n.setup(); s.Enrollment.Allowed || s.Enrollment.Reason != "expired" {
			w.t.Errorf("%+v", s.Enrollment)
		}
		n.refused(http.MethodPost, "/devices/tokens", object{}, http.StatusPaymentRequired, "license_required")
		works()
	})
	w.step("both sides restart, and the laptop travels", func() {
		w.restart()
		w.until(30*time.Second, ipc.StateProtected)
		works()
		n.restart()
		w.back(backAlone)
		works()
		w.move(home, cafe)
		w.back(backOnMove)
		works()
		w.move(cafe, home)
		w.back(backOnMove)
		w.reported(n, "protected", "home")
	})
	w.step("its settings change", func() {
		n.edit("laptops", object{"notice": "The license is over.", "failMode": "closed"})
		took := w.told("the agent has the new settings", func() bool { s, _ := w.status(); return s.Notice == "The license is over." })
		w.t.Logf("after %s", took.Round(time.Millisecond))
		n.edit("laptops", object{})
		w.told("the agent has the old settings", func() bool { s, _ := w.status(); return s.Notice == "" })
	})
	w.step("its credential is replaced", func() {
		w.replaced(n)
		works()
	})
	w.step("it is moved, disabled, enabled and connected again", func() {
		n.patch(object{"group": "default/kids"})
		w.policy(blockedForKids)
		n.patch(object{"group": "default/laptops", "state": "disabled"})
		w.until(20*time.Second, ipc.StateDegraded)
		n.patch(object{"state": "active"})
		w.until(35*time.Second, ipc.StateProtected)
		id := n.device().ID
		w.wipe()
		w.connect(n.link(object{"device": id}))
		if d := n.device(); d.ID != id {
			w.t.Errorf("%+v", d)
		}
		works()
	})
	w.step("it is revoked, and no other device comes in its place", func() {
		n.revoke(n.device().ID)
		name := unique("revoked")
		if got, _ := w.ask(name, 5*time.Second); got != viaNetwork {
			w.t.Errorf("%q", got)
		}
		out, code := w.enroll(spare)
		if code != 1 || !strings.Contains(out, "The server cannot enroll another device. Ask its administrator.") {
			w.t.Errorf("exit %d: %s", code, out)
		}
		w.through(viaNetwork)
		if d := n.devices(); len(d) != 0 {
			w.t.Errorf("%+v", d)
		}
	})
	w.step("a new license, without a restart", func() {
		n.must(http.MethodPut, "/license", object{"key": w.license(5, 1, longLicense)}, http.StatusOK, nil)
		w.connect(spare)
		works()
	})
	w.step("removal", func() { w.noSecrets(nil); w.remove() })
}
