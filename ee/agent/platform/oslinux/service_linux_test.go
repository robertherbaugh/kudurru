package oslinux

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/packaging/linux"
)

// manager is a systemd that writes down what it was told.
type manager struct {
	services
	calls  []string
	refuse string
}

func newManager(t *testing.T) *manager {
	t.Helper()
	m := new(manager)
	m.root = t.TempDir()
	m.systemctl = func(_ context.Context, args ...string) error {
		line := strings.Join(args, " ")
		m.calls = append(m.calls, line)
		if m.refuse != "" && strings.HasPrefix(line, m.refuse) {
			return errors.New("no")
		}
		return nil
	}
	m.reloadUdev = func(context.Context) error { m.calls = append(m.calls, "udev"); return nil }
	m.reloadNet = func(context.Context) error { m.calls = append(m.calls, "networkd"); return errors.New("no") }
	m.relabel = func(_ context.Context, path string) error {
		_, err := os.Stat(path)
		return err
	}
	for _, d := range []string{"/run/systemd/system", "/etc/systemd/system", "/etc/systemd/network", ProgramDir, "/usr/lib/systemd/system"} {
		must(t, os.MkdirAll(m.at(d), 0o750))
	}
	must(t, os.WriteFile(m.at(ProgramDir+"/"+ProgramName), nil, 0o600))
	return m
}

func TestRegister(t *testing.T) {
	m := newManager(t)
	program := ProgramDir + "/" + ProgramName
	must(t, m.register(t.Context(), program))
	if want := []string{"udev", "is-active systemd-networkd.service", "networkd", "daemon-reload", "enable " + Unit, "restart " + Unit}; !slices.Equal(m.calls, want) {
		t.Errorf("got  %q\nwant %q", m.calls, want)
	}
	unit, err := os.ReadFile(m.at("/etc/systemd/system/" + Unit))
	must(t, err)
	for _, line := range []string{"ExecStart=" + program + " run\n", "ExecStopPost=+" + ProgramDir + "/restore-dns.sh\n"} {
		if !strings.Contains(string(unit), line) {
			t.Errorf("the unit lacks %q", line)
		}
	}
	if strings.Contains(string(unit), "/usr/") {
		t.Error("the unit names a file of the package")
	}
	info, err := os.Stat(m.at(ProgramDir + "/restore-dns.sh"))
	must(t, err)
	if info.Mode() != 0o755 {
		t.Errorf("the script has %v", info.Mode())
	}
	if _, err := os.Stat(m.at("/etc/systemd/network/00-kudurru-agent.network")); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(m.at("/etc/udev")); err == nil {
		t.Error("made a folder for a program that is not there")
	}

	must(t, m.stop(t.Context()))
	packaged, err := m.unregister(t.Context())
	must(t, err)
	if packaged {
		t.Error("counts as a package")
	}
	for _, path := range []string{"/etc/systemd/system/" + Unit, "/etc/systemd/network/00-kudurru-agent.network", ProgramDir, filepath.Dir(ProgramDir)} {
		if m.there(path) {
			t.Errorf("%s is left", path)
		}
	}
	m.calls = nil
	must(t, m.stop(t.Context())) // no service any more
	if len(m.calls) > 0 {
		t.Errorf("asked for %q", m.calls)
	}
}

func TestRegisterFromAPackage(t *testing.T) {
	m := newManager(t)
	must(t, os.WriteFile(m.at(packageUnit), nil, 0o600))
	must(t, m.register(t.Context(), packageProgram))
	if m.there("/etc/systemd/system/"+Unit) || m.there(ProgramDir+"/restore-dns.sh") {
		t.Error("wrote files over those of the package")
	}
	if n := len(m.calls); n < 2 || m.calls[n-2] != "enable "+Unit || m.calls[n-1] != "restart "+Unit {
		t.Errorf("got %q", m.calls)
	}
	if packaged, err := m.unregister(t.Context()); !packaged || err != nil {
		t.Errorf("packaged %v, %v", packaged, err)
	}
	if !m.there(packageUnit) {
		t.Error("removed a file of the package")
	}
	if !slices.Contains(m.calls, "disable "+Unit) {
		t.Errorf("got %q", m.calls)
	}
}

func TestServiceFailures(t *testing.T) {
	m := newManager(t)
	m.refuse = "restart"
	if m.register(t.Context(), ProgramDir+"/"+ProgramName) == nil {
		t.Error("a service that does not start is a success")
	}
	m.refuse = "stop"
	if _, err := m.unregister(t.Context()); err == nil || !m.there(ProgramDir+"/"+ProgramName) {
		t.Errorf("removed a program that still runs: %v", err)
	}
	must(t, os.Remove(m.at("/run/systemd/system")))
	if err := m.register(t.Context(), ProgramDir+"/"+ProgramName); !errors.Is(err, errNoSystemd) {
		t.Errorf("got %v", err)
	}
	must(t, m.stop(t.Context()))
}

// TestPackagedFiles: the paths in the files are those that the program and the packages
// use.
func TestPackagedFiles(t *testing.T) {
	for _, line := range []string{
		"ExecStart=" + packageProgram + " run\n", "ExecStopPost=+" + packageScript + "\n", "Type=notify\n", "Restart=always\n", "RestartSec=1\n", "WatchdogSec=30\n",
		"StartLimitIntervalSec=0\n", "CapabilityBoundingSet=CAP_NET_ADMIN CAP_NET_BIND_SERVICE\n", "ProtectSystem=strict\n", "ReadWritePaths=/etc\n", "NoNewPrivileges=yes\n",
		"StateDirectory=kudurru-agent\n", "StateDirectoryMode=0700\n", "DeviceAllow=/dev/net/tun rw\n",
	} {
		if !strings.Contains(linux.Unit, "\n"+line) {
			t.Errorf("the unit lacks %q", line)
		}
	}
	if !strings.Contains(linux.Restore, "marker='"+strings.TrimSpace(marker)+"'\n") {
		t.Error("the script looks for another marker")
	}
	for _, name := range []string{savedFile, absentFile, stickyFile} {
		if !strings.Contains(linux.Restore, "$state/"+name) {
			t.Errorf("the script does not know %s", name)
		}
	}
	for _, text := range []string{linux.Restore, linux.Devices, linux.Network} {
		if !strings.Contains(text, linkName) {
			t.Errorf("no %s in\n%s", linkName, text)
		}
	}
	for _, word := range []string{"eval", "source ", "\n. ", "journal.json"} {
		if strings.Contains(linux.Restore, word) {
			t.Errorf("the script has %q", word)
		}
	}
}

// listen is the socket of systemd.
func listen(t *testing.T) (path string, next func(time.Duration) string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "notify") // short enough for a socket
	must(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path = filepath.Join(dir, "s")
	c, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	must(t, err)
	t.Cleanup(func() { _ = c.Close() })
	return path, func(limit time.Duration) string {
		b := make([]byte, 100)
		must(t, c.SetReadDeadline(time.Now().Add(limit)))
		n, _ := c.Read(b)
		return string(b[:n])
	}
}

func TestNotify(t *testing.T) {
	path, next := listen(t)
	ctx, cancel := context.WithCancel(t.Context())
	var sick atomic.Bool
	ended := make(chan error, 1)
	n := notifier{socket: path, watchdog: 300 * time.Millisecond}
	started := make(chan struct{})
	go func() {
		ended <- n.host(ctx, func(ctx context.Context, up func(func(context.Context) error)) error {
			<-started
			up(func(ctx context.Context) error {
				if sick.Load() {
					<-ctx.Done()
					return ctx.Err()
				}
				return nil
			})
			<-ctx.Done()
			return nil
		})
	}()
	if got := next(100 * time.Millisecond); got != "" {
		t.Errorf("said %q before it answers", got)
	}
	close(started)
	for _, want := range []string{"READY=1", "WATCHDOG=1", "WATCHDOG=1"} {
		if got := next(10 * time.Second); got != want {
			t.Errorf("said %q, not %q", got, want)
		}
	}
	sick.Store(true)
	got := next(time.Second)
	for got == "WATCHDOG=1" { // what was said before
		got = next(time.Second)
	}
	if got != "" {
		t.Errorf("a sick agent says %q", got)
	}
	cancel()
	if got = next(10 * time.Second); got != "STOPPING=1" {
		t.Errorf("said %q", got)
	}
	must(t, <-ended)
}

func TestWithoutSystemd(t *testing.T) {
	t.Setenv("NOTIFY_SOCKET", "")
	want := errors.New("the end")
	if err := Host(t.Context(), func(_ context.Context, up func(func(context.Context) error)) error { up(nil); return want }); !errors.Is(err, want) {
		t.Errorf("got %v", err)
	}
}
