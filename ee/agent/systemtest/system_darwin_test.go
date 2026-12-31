package systemtest

import (
	"context"
	"crypto/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

const (
	job          = "system/io.kudurru.agent"
	plist        = "/Library/LaunchDaemons/io.kudurru.agent.plist"
	programs     = "/Library/Kudurru Agent"
	installed    = programs + "/kudurru-agent"
	app          = programs + "/Kudurru Agent.app"
	appProgram   = app + "/Contents/MacOS/Kudurru Agent"
	appLink      = "/Applications/Kudurru Agent.app"
	iconPlist    = "/Library/LaunchAgents/io.kudurru.agent.icon.plist"
	state        = "/Library/Application Support/Kudurru Agent"
	networksetup = "/usr/sbin/networksetup"
	otherUser    = "nobody" // an account without any rights that every Mac has
)

func administrator() bool { return os.Geteuid() == 0 }

func (w *world) asUser(what string, args ...string) result {
	w.t.Helper()
	dir := "/private/tmp/kudurru-agent-test"
	if err := os.MkdirAll(dir, 0o777); err != nil { //nolint:gosec // G301: for the other user
		w.t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o777); err != nil { //nolint:gosec // G302: for the other user
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { _ = os.RemoveAll(dir) })
	self, err := os.Executable()
	if err != nil {
		w.t.Fatal(err)
	}
	helper := filepath.Join(dir, "helper")
	if _, err := os.Stat(helper); err != nil {
		w.must("", "/bin/cp", self, helper)
		w.must("", "/bin/chmod", "755", helper)
	}
	out := filepath.Join(dir, rand.Text())
	r := w.run("", "/usr/bin/sudo", append([]string{"-u", otherUser, helper, "helper", out, what}, args...)...)
	if b, err := os.ReadFile(out); err == nil { //nolint:gosec // G304: made by the helper
		r.out = string(b)
	}
	return r
}

// services are the network services of the Mac, also those that are switched off.
func services(t *testing.T) []string {
	t.Helper()
	b, err := exec.CommandContext(t.Context(), networksetup, "-listallnetworkservices").Output()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for i, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if i > 0 { // the first line explains the asterisk
			out = append(out, strings.TrimPrefix(l, "*"))
		}
	}
	return out
}

func picture(t *testing.T) string {
	t.Helper()
	var out strings.Builder
	for _, s := range services(t) {
		b, err := exec.CommandContext(t.Context(), networksetup, "-getdnsservers", s).CombinedOutput() //nolint:gosec // G204: a name of the system
		if err != nil {
			t.Fatalf("%s: %v\n%s", s, err, b)
		}
		out.WriteString(s + ": " + strings.Join(strings.Fields(string(b)), " ") + "\n")
	}
	return out.String()
}

// iconJob is the job of the icon for the person at the screen, or "" when there is nobody.
func iconJob(t *testing.T) string {
	t.Helper()
	b, err := exec.CommandContext(t.Context(), "/usr/bin/stat", "-f", "%u", "/dev/console").Output()
	if err != nil {
		t.Fatal(err)
	}
	uid := strings.TrimSpace(string(b))
	if uid == "0" {
		return ""
	}
	return "gui/" + uid + "/io.kudurru.agent.icon"
}

func pid(t *testing.T, job string) int {
	t.Helper()
	b, _ := exec.CommandContext(t.Context(), "/bin/launchctl", "print", job).Output() //nolint:gosec // G204: a job of this test
	for l := range strings.Lines(string(b)) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "pid = "); ok {
			n, _ := strconv.Atoi(v)
			return n
		}
	}
	return 0
}

func TestMac(t *testing.T) {
	needed(t)
	if _, err := os.Stat(plist); err == nil {
		t.Fatal("the agent is installed already; this test is for a fresh machine")
	}
	w := newWorld(t, program(t))
	before := picture(t)
	t.Logf("before:\n%s", before)
	t.Cleanup(func() {
		if _, err := os.Stat(plist); err != nil {
			return
		}
		_ = exec.CommandContext(context.Background(), "/bin/launchctl", "bootout", job).Run()
		_ = exec.CommandContext(context.Background(), w.agent, "uninstall", "--package").Run() //nolint:gosec // G204: the program of this test
		_ = os.Remove(plist)
		_ = os.Remove(iconPlist)
	})
	part := func(name string, f func(t *testing.T)) {
		step(t, name, func(sub *testing.T) {
			w.t = sub
			defer func() {
				w.explain(state)
				w.t = t
			}()
			f(sub)
		})
	}

	part("without a service", func(t *testing.T) {
		if r := w.run("", w.agent, "status"); r.code != 4 {
			t.Errorf("status without a service: exit %d", r.code)
		}
		w.refused("take")
		if r := w.run("", w.agent, "install"); r.code == 0 {
			t.Error("installed without --preview")
		}
	})
	part("install", func(t *testing.T) {
		if out := w.must("", w.agent, "install", "--preview"); !strings.Contains(out, "Preview: for testing, not for managed computers.") {
			t.Error("the command does not say that this is a preview")
		}
		w.until(time.Minute, ipc.StateUnenrolled)
		same(t, "after the installation", before, picture(t))
	})
	part("the icon", func(t *testing.T) {
		if to, err := os.Readlink(appLink); err != nil || to != app {
			t.Errorf("the link in the Applications folder: %q, %v", to, err)
		}
		w.must("", "/usr/bin/plutil", "-lint", app+"/Contents/Info.plist", iconPlist)
		out := w.must("", "/usr/bin/sips", "-g", "pixelWidth", app+"/Contents/Resources/icon.icns")
		if !strings.Contains(out, "512") {
			t.Errorf("macOS does not read the picture of the application: %s", out)
		}
		icon := iconJob(t)
		if icon == "" {
			t.Log("nobody is logged in, so there is no icon")
			return
		}
		old := 0
		for end := time.Now().Add(time.Minute); old == 0; time.Sleep(200 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("launchd did not start the icon")
			}
			old = pid(t, icon)
		}
		// It has to stay, also with a menu bar and the answer of the service.
		time.Sleep(5 * time.Second)
		if now := pid(t, icon); now != old {
			b, _ := exec.CommandContext(t.Context(), "/bin/launchctl", "print", icon).CombinedOutput() //nolint:gosec // G204: a job of this test
			t.Errorf("the icon has ended (process %d, then %d):\n%s", old, now, b)
		}
	})
	part("rights of a normal user", func(*testing.T) {
		w.refused("write", installed)
		w.refused("create", programs+"/x")
		w.refused("list", state)
		w.refused("write", plist)
		w.refused("write", appProgram)
		w.refused("create", app+"/Contents/MacOS/x")
		w.refused("write", iconPlist)
		w.refused("endpoint", "admin")
		w.refused("take")
		w.allowed("endpoint", "status")
	})
	part("enroll", func(*testing.T) {
		w.must(link(w.server), w.agent, "enroll", "--yes", "-")
		w.until(time.Minute, ipc.StateProtected)
		w.protected()
	})
	part("somebody changes a network service", func(t *testing.T) {
		name := services(t)[0]
		w.must("", networksetup, "-setdnsservers", name, "192.0.2.53")
		for end := time.Now().Add(time.Minute); ; time.Sleep(time.Second) {
			b, err := exec.CommandContext(t.Context(), networksetup, "-getdnsservers", name).Output() //nolint:gosec // G204: a name of the system
			if err == nil && strings.TrimSpace(string(b)) == "127.0.0.1" {
				break
			}
			if time.Now().After(end) {
				t.Fatalf("not repaired: %s %v", b, err)
			}
		}
		w.protected()
	})
	part("killed", func(t *testing.T) {
		old := pid(t, job)
		if old == 0 {
			t.Fatal("launchd does not know the process")
		}
		w.must("", "/bin/kill", "-9", strconv.Itoa(old))
		for end := time.Now().Add(time.Minute); pid(t, job) == 0 || pid(t, job) == old; time.Sleep(200 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("launchd did not start the agent again")
			}
		}
		w.until(time.Minute, ipc.StateProtected)
		w.protected()
	})
	part("a crash loop", func(t *testing.T) {
		// 5 crashes within 60 seconds in an open group: the agent may be what breaks the
		// network, so it gives DNS back for 5 minutes (11.9).
		// The part before this one may have been the first crash.
		for n := 1; ; n++ {
			old := pid(t, job)
			if old == 0 {
				t.Fatal("launchd does not know the process")
			}
			w.must("", "/bin/kill", "-9", strconv.Itoa(old))
			for end := time.Now().Add(20 * time.Second); pid(t, job) == 0 || pid(t, job) == old; time.Sleep(200 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatal("launchd did not start the agent again")
				}
			}
			if w.until(20*time.Second, ipc.StateProtected, ipc.StateBypassed).State == ipc.StateBypassed {
				break
			}
			if n == 5 {
				t.Fatal("5 crashes, and the agent still has DNS")
			}
		}
		same(t, "after 5 crashes", before, picture(t))
		w.open()
	})
	part("the port while the agent is away", func(t *testing.T) {
		// 14.1 asks what a normal user can do in that time. The answer is only written down.
		w.must("", "/bin/launchctl", "bootout", job)
		for _, at := range []string{"127.0.0.1:53", "0.0.0.0:53"} {
			flag := "/private/tmp/kudurru-agent-test/flag"
			r := w.asUser("hold", at, flag) // the flag does not exist, so it ends at once
			t.Logf("a normal user listens on %s: %v (%s)", at, r.code == 0, r.out)
		}
		w.must("", "/bin/launchctl", "bootstrap", "system", plist)
		w.until(time.Minute, ipc.StateProtected)
		w.protected()
	})
	part("strict mode is not available", func(t *testing.T) {
		w.policy(func(p *deviceproto.Policy) { p.Strict = true })
		for end := time.Now().Add(2 * time.Minute); w.finding("strict_unavailable") == nil; time.Sleep(2 * time.Second) {
			if time.Now().After(end) {
				t.Fatal("the diagnosis does not tell")
			}
			_, _ = resolve(t.Context(), unique("strict"))
		}
		w.protected()
	})
	part("removal with a code", func(t *testing.T) {
		w.policy(func(p *deviceproto.Policy) { p.Strict, p.Protected = false, true })
		w.untilStatus(2*time.Minute, "in a protected group", func(s ipc.Status) bool { return s.Protected && s.State == ipc.StateProtected })
		if r := w.run("", w.agent, "uninstall", "--code", "AAAA-AAAA-AAAA"); r.code == 0 {
			t.Fatal("removed with a wrong code")
		}
		w.protected()
		w.must("", w.agent, "uninstall", "--code", w.server.RemovalCode(w.server.Devices()[0].ID))
		same(t, "after the removal", before, picture(t))
		w.open()
		for _, left := range []string{plist, programs, state, iconPlist, appLink} {
			if _, err := os.Lstat(left); err == nil {
				t.Errorf("%s is still there", left)
			}
		}
		if icon := iconJob(t); icon != "" && pid(t, icon) != 0 {
			t.Error("the icon still runs")
		}
	})
}
