package e2e

import (
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
)

// told waits until the agent has settings that the administrator has just changed: the
// answers name their tag.
func (w *world) told(what string, f func() bool) time.Duration {
	w.t.Helper()
	return w.eventually(45*time.Second, what, func() bool {
		w.ask(unique("told"), 5*time.Second)
		return f()
	})
}

// replaced lets the server ask for a new credential and waits until the agent has one.
func (w *world) replaced(n *node) (old string) {
	w.t.Helper()
	old = w.credential().Credential
	time.Sleep(time.Until(n.device().Credentials[0].CreatedAt.Add(time.Minute + time.Second)))
	n.settings(object{"credentialMaxAge": "1m"})   // the programs of this test allow it
	n.edit("laptops", object{"notice": "Rotate."}) // the agent asks for its settings now, not in 15 minutes
	w.told("the agent has a new credential", func() bool { return w.credential().Credential != old })
	n.settings(object{"credentialMaxAge": "0s"})
	n.edit("laptops", object{})
	return old
}

// TestCredentials follows the secrets of a laptop: a browser sign-in and an approval before
// it is let in, a new credential, a new encryption key of the server, a link that connects it
// again, and the removal code.
func TestCredentials(t *testing.T) {
	w := newWorld(t)
	var n *node
	w.step("the server", func() {
		n = w.household()
		w.install()
	})
	w.step("a link that was deleted", func() {
		made := n.link(object{"expiresIn": "1m"})
		n.must(http.MethodDelete, "/devices/tokens/"+tokenID(made), nil, http.StatusNoContent, nil)
		// A follower may only be behind, so the agent does not give up at once.
		out, code := w.enroll(made, "--wait", "3m")
		if code != 1 || !strings.Contains(out, "does not know this link yet") {
			w.t.Errorf("exit %d: %s", code, out)
		}
		w.until(5*time.Second, ipc.StateUnenrolled)
		w.through(viaNetwork)
	})
	w.step("approval", func() {
		out, code := w.enroll(n.link(object{"requireApproval": true, "owner": "dana"}), "--wait", "5s")
		if code != 3 {
			w.t.Errorf("exit %d: %s", code, out)
		}
		w.until(5*time.Second, ipc.StatePending)
		w.through(viaNetwork)
		d := n.device()
		if d.State != "pending" || d.Owner != "dana" {
			w.t.Fatalf("%+v", d)
		}
		n.must(http.MethodPost, "/devices/"+d.ID+"/approve", object{"uid": d.UID, "name": "danas-laptop"}, http.StatusOK, nil)
		w.t.Logf("protected %s after the approval", w.until(70*time.Second, ipc.StateProtected).Round(time.Second))
		w.through(viaServer)
		host, _ := os.Hostname()
		if s, _ := w.status(); n.device().Name != "danas-laptop" || s.Device != host {
			w.t.Errorf("the server calls it %q, the agent %q", n.device().Name, s.Device)
		}
		w.credential()
	})
	var first string
	w.step("a new credential", func() {
		first = w.replaced(n)
		w.through(viaServer)
		d, id := n.device(), w.credential()
		if len(d.Credentials) != 2 || d.ID != id.DeviceID || d.Credentials[1].ID != id.Credential[4:16] || d.Credentials[0].ExpiresAt == nil {
			w.t.Fatalf("%+v", d)
		}
		if left := time.Until(*d.Credentials[0].ExpiresAt); left < 23*time.Hour || left > 25*time.Hour {
			w.t.Errorf("the old credential works for another %s", left)
		}
		w.restart()
		w.until(30*time.Second, ipc.StateProtected)
		w.through(viaServer)
	})
	w.step("a new encryption key", func() {
		old, before := w.key, n.setup().Pins
		w.key = randomKey()
		w.secrets = append(w.secrets, w.key)
		n.setenv("KUDURRU_ENCRYPTION_KEY", w.key)
		n.setenv("KUDURRU_ENCRYPTION_KEY_PREVIOUS", old)
		n.restart()
		during := n.listening().Pins
		if len(before) != 1 || len(during) != 2 || !slices.Contains(during, before[0]) {
			w.t.Fatalf("the pins %v became %v", before, during)
		}
		w.back(backAlone) // still with the pin of the link
		w.told("the agent has both pins", func() bool { return w.config(during[0]) && w.config(during[1]) })
		n.setenv("KUDURRU_ENCRYPTION_KEY_PREVIOUS", "")
		n.restart()
		after := n.listening().Pins
		if len(after) != 1 || after[0] == before[0] {
			w.t.Fatalf("the pins %v became %v", during, after)
		}
		w.back(backAlone)
		w.told("the agent has only the new pin", func() bool { return !w.config(before[0]) })
		w.until(30*time.Second, ipc.StateProtected)
		w.through(viaServer)
	})
	w.step("a leaked key is replaced at once", func() {
		w.key = randomKey()
		w.secrets = append(w.secrets, w.key)
		n.setenv("KUDURRU_ENCRYPTION_KEY", w.key)
		n.restart()
		n.listening()
		w.through(viaNetwork)
		w.until(10*time.Second, ipc.StateDegraded)
		if s, _ := w.status(); s.Reason != "pin_mismatch" {
			w.t.Errorf("%+v", s)
		}
		w.through(viaNetwork) // and nothing of the laptop goes to a server with another key
	})
	w.step("a link with the new key", func() {
		before, old, link := n.device(), w.credential().Credential, n.link(object{"device": n.device().ID})
		if out, code := w.enroll(link); code != 1 || !strings.Contains(out, "--replace") {
			w.t.Errorf("a key that the laptop does not know: exit %d\n%s", code, out)
		}
		w.connect(link, "--replace")
		if after := n.device(); after.ID != before.ID || len(after.Credentials) != 1 || w.credential().Credential == old {
			w.t.Errorf("%+v became %+v", before, after)
		}
	})
	w.step("a link that connects the same device again after it was wiped", func() {
		before := n.device()
		w.wipe()
		w.connect(n.link(object{"device": before.ID}))
		after := n.device()
		if after.ID != before.ID || after.UID != before.UID || after.Name != before.Name || after.Owner != "dana" || len(after.Credentials) != 1 {
			w.t.Errorf("%+v became %+v", before, after)
		}
		if id := w.credential(); id.DeviceID != before.ID || id.Credential == first {
			w.t.Error("the agent does not go on with its device and a new credential")
		}
	})
	w.step("the removal code", func() {
		n.edit("laptops", object{"protected": true, "maxPause": "10m"})
		w.told("the agent asks for the code", func() bool { s, _ := w.status(); return s.Protected })
		for _, args := range [][]string{{"uninstall"}, {"uninstall", "--code", "AAAAA-BBBBB"}, {"pause", "5"}} {
			if out, code := w.run("", agentProgram, args...); code == 0 {
				w.t.Errorf("%v: %s", args, out)
			}
		}
		w.through(viaServer)
		var made struct {
			Code string `json:"code"`
		}
		n.must(http.MethodGet, "/devices/"+n.device().ID+"/removal-code", nil, http.StatusOK, &made)
		w.must("", agentProgram, "pause", "5", "--code", made.Code)
		w.until(5*time.Second, ipc.StatePaused)
		w.through(viaNetwork)
		w.must("", agentProgram, "resume")
		w.until(10*time.Second, ipc.StateProtected)
		w.through(viaServer)
		w.eventually(95*time.Second, "the pause is in a report", func() bool {
			return slices.ContainsFunc(n.device().Status.Gaps, func(g gap) bool { return g.Reason == "paused_by_user" })
		})
		w.noSecrets(nil)
		w.secrets = nil // the code is for the terminal of the administrator
		w.remove("--code", made.Code)
	})
	w.step("the device stays at the server", func() {
		// Its administrator wants to see that somebody took the agent away.
		if d := n.device(); d.Name != "danas-laptop" {
			w.t.Errorf("%+v", d)
		}
	})
}

func tokenID(link string) string { return linkToken(link)[4:16] }

// TestBrowserEnrollment adds a laptop without a secret in the link: a person confirms the
// code in the dashboard.
func TestBrowserEnrollment(t *testing.T) {
	w := newWorld(t)
	var n *node
	var link string
	w.step("the server", func() {
		n = w.household()
		n.settings(object{"enrollment": object{"browser": true, "dashboardURL": "https://" + serverName}})
		w.eventually(10*time.Second, "there is a link without a secret", func() bool { link = n.setup().Bundle; return link != "" })
		w.install()
	})
	w.step("the code", func() {
		if out, code := w.enroll(link, "--wait", "3s"); code != 3 {
			w.t.Fatalf("exit %d: %s", code, out)
		}
		w.until(5*time.Second, ipc.StatePending)
		s, _ := w.status()
		if s.SignInURL != "https://"+serverName+"/devices/activate" || len(s.SignInCode) != 9 {
			w.t.Fatalf("%+v", s)
		}
		w.through(viaNetwork)
		w.secrets = append(w.secrets, s.SignInCode)
		var seen struct {
			Hostname string `json:"hostname"`
			Platform string `json:"platform"`
			Address  string `json:"address"`
		}
		n.must(http.MethodPost, "/devices/activation/lookup", object{"code": s.SignInCode}, http.StatusOK, &seen)
		if seen.Platform != "linux" || seen.Address != home.laptop || seen.Hostname == "" {
			w.t.Errorf("%+v", seen)
		}
		n.must(http.MethodPost, "/devices/activation", object{"code": strings.ToLower(strings.ReplaceAll(s.SignInCode, "-", ""))}, http.StatusOK, nil)
		w.t.Logf("protected %s after the code", w.until(15*time.Second, ipc.StateProtected).Round(time.Millisecond))
		w.through(viaServer)
		w.credential()
	})
	w.step("no secret anywhere", func() { w.noSecrets(nil) })
	w.step("removal", func() { w.remove() })
}
