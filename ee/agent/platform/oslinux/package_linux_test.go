package oslinux_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/agenttest"
	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// TestPackage installs, upgrades and removes the deb or the rpm on a machine that nobody
// needs any more afterwards, with systemd as process 1 (dev-docs/device-agent.md 15.1 and
// 16.2). hack/agent-package-smoke.sh starts it. Besides the variables of TestLinux:
//
//	KUDURRU_AGENT_PACKAGE         the package
//	KUDURRU_AGENT_PACKAGE_NEWER   one with a higher version, or the same again
func TestPackage(t *testing.T) {
	file, newer := os.Getenv("KUDURRU_AGENT_PACKAGE"), os.Getenv("KUDURRU_AGENT_PACKAGE_NEWER")
	if os.Getenv("KUDURRU_AGENT_SYSTEM_TESTS") != "1" || file == "" {
		t.Skip("KUDURRU_AGENT_SYSTEM_TESTS=1 and KUDURRU_AGENT_PACKAGE are not set; this test changes the machine")
	}
	if newer == "" {
		newer = file
	}
	const (
		installed = "/usr/bin/kudurru-agent"
		policy    = "/etc/kudurru-agent/managed.json"
	)
	deb := filepath.Ext(file) == ".deb"
	m := &machine{t: t, whole: t}
	step := func(name string, f func()) {
		t.Helper()
		if !t.Run(name, func(sub *testing.T) {
			m.t = sub
			defer func() { m.t = t }()
			f()
		}) {
			t.FailNow()
		}
	}
	install := func(file string) string {
		m.t.Helper()
		if deb {
			return m.must("", "env", "DEBIAN_FRONTEND=noninteractive", "dpkg", "-i", file)
		}
		return m.must("", "rpm", "-U", "--replacepkgs", file)
	}
	remove := func() {
		m.t.Helper()
		if deb {
			m.must("", "dpkg", "-r", "kudurru-agent")
			return
		}
		m.must("", "rpm", "-e", "kudurru-agent")
	}
	unitIs := func(when, enabled, active string) {
		m.t.Helper()
		e, _ := m.run("", "systemctl", "is-enabled", unit)
		a, _ := m.run("", "systemctl", "is-active", unit)
		if strings.TrimSpace(e) != enabled || strings.TrimSpace(a) != active {
			m.t.Errorf("%s the service is %s and %s", when, strings.TrimSpace(e), strings.TrimSpace(a))
		}
	}
	gone := func(paths ...string) {
		m.t.Helper()
		for _, path := range paths {
			if exists(path) {
				m.t.Errorf("%s is left", path)
			}
		}
	}
	m.prepare()
	if !m.systemd {
		t.Fatal("this test needs systemd as process 1")
	}
	m.connect()
	m.through(netReply)
	before := m.picture()

	step("installation", func() {
		install(file)
		m.until(30*time.Second, ipc.StateUnenrolled)
		unitIs("after the installation", "enabled", "active")
		m.same("after the installation", before)
		m.through(netReply)
		if out := m.sh("systemd-analyze verify /usr/lib/systemd/system/" + unit + " 2>&1"); strings.Contains(out, "kudurru") {
			m.t.Errorf("systemd says %s", out)
		}
		for path, want := range map[string]os.FileMode{installed: 0o755, installed + "-tray": 0o755, script: 0o755, "/etc/xdg/autostart/kudurru-agent-tray.desktop": 0o644, "/etc/kudurru-agent": 0o755 | os.ModeDir, "/usr/share/doc/kudurru-agent/THIRD_PARTY_LICENSES.txt": 0o644} {
			if info, err := os.Lstat(path); err != nil || info.Mode() != want {
				m.t.Errorf("%s: %v, want %v", path, info, want)
			}
		}
		if out, code := m.run("", m.first, "install"); code == 0 || exists(program) {
			m.t.Errorf("a second copy beside the package: %s", out)
		}
	})
	step("an upgrade while the service is turned off", func() {
		m.must("", "systemctl", "disable", "--now", unit)
		install(file)
		unitIs("after the upgrade", "disabled", "inactive")
		m.must("", "systemctl", "enable", "--now", unit)
	})
	step("an upgrade of an enrolled computer", func() {
		m.must(m.link(), installed, "enroll", "--yes", "-")
		m.until(30*time.Second, ipc.StateProtected)
		m.through(agenttest.Answer, "org")
		old := m.pid()
		install(newer)
		m.until(30*time.Second, ipc.StateProtected)
		unitIs("after the upgrade", "enabled", "active")
		if m.pid() == old {
			m.t.Error("the old program still runs")
		}
		m.through(agenttest.Answer, "org")
		if n := len(m.server.Devices()); n != 1 {
			m.t.Errorf("%d devices, not 1", n)
		}
	})
	step("removal of an enrolled computer", func() {
		m.check(os.WriteFile(policy, []byte("{}\n"), 0o600))
		remove()
		m.same("after the removal", before)
		m.through(netReply)
		gone(state, installed, installed+"-tray", script, "/run/kudurru-agent", "/etc/systemd/system/multi-user.target.wants/"+unit)
		if n := len(m.server.Devices()); n != 0 {
			m.t.Errorf("the server still knows %d devices", n)
		}
		if !exists(policy) {
			m.t.Error("the policy of the administrator is gone")
		}
	})
	step("removal of a stopped agent in a closed and strict group", func() {
		m.policy(func(p *deviceproto.Policy) { p.FailMode, p.Strict = deviceproto.FailClosed, true })
		install(newer)
		m.must(m.link(), installed, "enroll", "--yes", "-")
		m.until(30*time.Second, ipc.StateProtected)
		m.eventually("the steering lasts", func() bool { return exists(state + "/sticky") })
		m.must("", "systemctl", "stop", unit)
		if name := unique("stopped"); m.ask(name, time.Second) != "" || m.names[home].saw(name) {
			m.t.Error("a closed group is open while the service is stopped")
		}
		remove()
		m.same("after the removal", before)
		m.through(netReply)
		gone(state)
		m.policy(func(p *deviceproto.Policy) { p.FailMode, p.Strict = deviceproto.FailOpen, false })
	})
	step("removal with a damaged journal", func() {
		install(newer)
		m.must(m.link(), installed, "enroll", "--yes", "-")
		m.until(30*time.Second, ipc.StateProtected)
		m.slow(time.Minute)
		m.kill()
		m.sh("truncate -s 60 " + state + "/journal.json")
		remove()
		m.slow(time.Second)
		m.join(home) // the domains of other links are lost with it
		m.same("after the removal", before)
		m.through(netReply)
		gone(state)
		if n := len(m.server.Devices()); n != 0 {
			m.t.Errorf("the server still knows %d devices", n)
		}
	})
	step("removal with a program that does not start", func() {
		m.policy(func(p *deviceproto.Policy) { p.FailMode = deviceproto.FailClosed })
		install(newer)
		m.must(m.link(), installed, "enroll", "--yes", "-")
		m.until(30*time.Second, ipc.StateProtected)
		m.eventually("the steering lasts", func() bool { return exists(state + "/sticky") })
		m.sh("cp /dev/null " + installed + ".new; chmod 755 " + installed + ".new; mv " + installed + ".new " + installed)
		remove()
		m.join(home) // only the program can give the other links their domains back
		m.same("after the removal", before)
		m.through(netReply)
		install(newer)
		unitIs("after the next installation", "enabled", "active")
		m.until(30*time.Second, ipc.StateProtected) // the enrollment was left, so it goes on
		m.through(agenttest.Answer, "org")
		remove()
		m.same("after the second removal", before)
		gone(state)
		m.policy(func(p *deviceproto.Policy) { p.FailMode = deviceproto.FailOpen })
	})
	step("installation with a link in the policy", func() {
		m.check(os.WriteFile(policy, []byte(`{"EnrollmentLink": "`+m.link()+`"}`), 0o600))
		if out := install(newer); strings.Contains(out, "enroll -") || !strings.Contains(out, "with the link in "+policy) {
			m.t.Errorf("the package says %s", out)
		}
		m.until(30*time.Second, ipc.StateProtected)
		m.check(os.WriteFile(policy, []byte("{}\n"), 0o600))
		remove()
		m.same("after the removal", before)
	})
	step("installation once more", func() {
		if out := install(newer); !strings.Contains(out, "sudo kudurru-agent enroll -") {
			m.t.Errorf("the package says %s", out)
		}
		m.until(30*time.Second, ipc.StateUnenrolled)
		unitIs("after the second installation", "enabled", "active")
		m.check(os.Remove(policy))
		remove()
		if deb {
			m.must("", "dpkg", "-P", "kudurru-agent")
			gone("/etc/xdg/autostart/kudurru-agent-tray.desktop")
		}
		gone(state, "/etc/kudurru-agent")
		m.same("after the second removal", before)
	})
	step("the package after a copy of the program", func() {
		m.must("", m.first, "install")
		m.must(m.link(), program, "enroll", "--yes", "-")
		m.until(30*time.Second, ipc.StateProtected)
		install(file)
		m.until(30*time.Second, ipc.StateProtected)
		unitIs("after the installation", "enabled", "active")
		gone("/opt/kudurru-agent", "/etc/systemd/system/"+unit, "/etc/udev/rules.d/80-kudurru-agent.rules", "/etc/systemd/network/00-kudurru-agent.network")
		if to, err := os.Readlink("/proc/" + strconv.Itoa(m.pid()) + "/exe"); to != installed {
			m.t.Errorf("%q runs, %v", to, err)
		}
		m.through(agenttest.Answer, "org")
		remove()
		m.same("after the last removal", before)
		m.through(netReply)
		gone(state, "/opt/kudurru-agent")
	})
}
