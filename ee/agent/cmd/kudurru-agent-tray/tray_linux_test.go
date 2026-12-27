package main

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
)

// desktopBus is the part of a Linux desktop that the icon talks to: it takes icons and
// shows notifications.
type desktopBus struct {
	icons chan string
	notes chan string
}

func (d *desktopBus) RegisterStatusNotifierItem(_ string, sender dbus.Sender) *dbus.Error {
	d.icons <- string(sender)
	return nil
}

func (d *desktopBus) GetCapabilities() ([]string, *dbus.Error) {
	return []string{"body", "body-markup"}, nil
}

func (d *desktopBus) Notify(app string, _ uint32, _, summary, body string, _ []string, _ map[string]dbus.Variant, _ int32) (uint32, *dbus.Error) {
	d.notes <- app + "|" + summary + "|" + body
	return 1, nil
}

// node is an entry of the menu as the desktop reads it.
type node struct {
	id   int32
	text string
	on   bool
}

func readMenu(t *testing.T, bus *dbus.Conn, icon string) []node {
	t.Helper()
	var revision uint32
	var root struct {
		ID       int32
		Props    map[string]dbus.Variant
		Children []dbus.Variant
	}
	if err := bus.Object(icon, "/StatusNotifierItem/menu").Call("com.canonical.dbusmenu.GetLayout", 0, int32(0), int32(-1), []string{}).Store(&revision, &root); err != nil {
		t.Fatal(err)
	}
	var out []node
	for _, c := range root.Children {
		f := c.Value().([]any)
		props := f[1].(map[string]dbus.Variant)
		if v, ok := props["visible"]; ok && !v.Value().(bool) {
			continue
		}
		n := node{id: f[0].(int32), text: props["label"].Value().(string), on: true}
		if v, ok := props["enabled"]; ok {
			n.on = v.Value().(bool)
		}
		out = append(out, n)
	}
	return out
}

const socketVariable = "KUDURRU_AGENT_TRAY_TEST_SOCKET"

// TestMain lets the test program be the icon: the library for it works once in a process.
func TestMain(m *testing.M) {
	socket := os.Getenv(socketVariable)
	if socket == "" {
		os.Exit(m.Run())
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := show(ctx, func(ctx context.Context) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", socket)
	}, false)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

// TestDesktop runs the whole program on a D-Bus of its own.
func TestDesktop(t *testing.T) {
	daemon, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("dbus-daemon is not installed")
	}
	cmd := exec.CommandContext(t.Context(), daemon, "--session", "--nofork", "--print-address=1", "--address=unix:path="+filepath.Join(t.TempDir(), "bus")) //nolint:gosec // G204: a program of the system
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	address, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", strings.TrimSpace(address))
	bus, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = bus.Close() }()
	d := &desktopBus{icons: make(chan string, 10), notes: make(chan string, 10)}
	for name, path := range map[string]dbus.ObjectPath{"org.kde.StatusNotifierWatcher": "/StatusNotifierWatcher", notifications: "/org/freedesktop/Notifications"} {
		if err := bus.Export(d, path, name); err != nil {
			t.Fatal(err)
		}
		if _, err := bus.RequestName(name, dbus.NameFlagDoNotQueue); err != nil {
			t.Fatal(err)
		}
	}
	next := func(c chan string, what string) string {
		t.Helper()
		select {
		case s := <-c:
			return s
		case <-time.After(20 * time.Second):
			t.Fatalf("no %s", what)
			return ""
		}
	}

	s := newService(t)
	s.status = ipc.Status{State: ipc.StateProtected, Message: "Protected by dns_1.", Device: "Danas Laptop", PauseMaxMinutes: 30, HideIcon: true}
	socket := filepath.Join(t.TempDir(), "status.sock")
	l, err := new(net.ListenConfig).Listen(t.Context(), "unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		_ = ipc.NewServer(s.handle).Serve(t.Context(), l, false, func(net.Conn) (string, error) { return "dana", nil })
	}()
	program := func() *exec.Cmd {
		c := exec.CommandContext(t.Context(), os.Args[0]) //nolint:gosec // G204: this program
		c.Env = append(os.Environ(), socketVariable+"="+socket)
		c.Stderr = os.Stderr
		return c
	}
	first := program()
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- first.Wait() }()
	time.Sleep(500 * time.Millisecond)
	select {
	case <-d.icons:
		t.Fatal("an icon although the policy hides it")
	default:
	}
	s.set(func(x *ipc.Status) { x.HideIcon = false })
	icon := next(d.icons, "icon")

	// A second one for the same user ends at once.
	if err := program().Run(); err != nil {
		t.Errorf("a second icon: %v", err)
	}

	until := func(what string, ok func([]node) bool) []node {
		t.Helper()
		var m []node
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			if m = readMenu(t, bus, icon); ok(m) {
				return m
			}
		}
		t.Fatalf("%s: %+v", what, m)
		return nil
	}
	has := func(text string, on bool) func([]node) bool {
		return func(m []node) bool {
			return slices.ContainsFunc(m, func(n node) bool { return n.text == text && n.on == on })
		}
	}
	m := until("the first menu", has("Pause for 5 minutes", true))
	if !has("Protected by dns__1.", false)(m) || !has("This computer: Danas Laptop", false)(m) || len(m) != 5 {
		t.Errorf("%+v", m)
	}
	pixels, err := bus.Object(icon, "/StatusNotifierItem").GetProperty("org.kde.StatusNotifierItem.IconPixmap")
	if err != nil || len(pixels.Value().([][]any)) == 0 {
		t.Errorf("no picture: %v", err)
	}
	i := slices.IndexFunc(m, func(n node) bool { return n.text == "Pause for 5 minutes" })
	if err := bus.Object(icon, "/StatusNotifierItem/menu").Call("com.canonical.dbusmenu.Event", 0, m[i].id, "clicked", dbus.MakeVariant(int32(0)), uint32(0)).Err; err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		s.mu.Lock()
		paused := slices.ContainsFunc(s.asked, func(r ipc.Request) bool { return r.Op == ipc.OpPause && r.Minutes == 5 })
		s.mu.Unlock()
		if paused {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the click did not reach the service")
		}
	}
	s.set(func(x *ipc.Status) {
		x.State, x.Message = ipc.StatePaused, "Paused."
		x.Alert = &ipc.Alert{ID: 3, Text: `<a href="https://evil.example">click</a> & go`}
	})
	if got := next(d.notes, "notification"); got != `Kudurru Agent|Kudurru Agent|&lt;a href="https://evil.example"&gt;click&lt;/a&gt; &amp; go` {
		t.Errorf("%s", got)
	}
	until("the menu of a pause", func(m []node) bool {
		return has("End the pause", true)(m) && !has("Pause for 5 minutes", true)(m)
	})
	if err := first.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-ended:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(20 * time.Second):
		t.Error("the program did not end")
	}
}

func TestBrowse(t *testing.T) {
	l := &linux{}
	for _, a := range []string{"", "http://dns.example.com/", "file:///etc/passwd", "--help", "https://a.example/ --x"} {
		if l.browse(a) == nil {
			t.Errorf("%q was opened", a)
		}
	}
}

func TestNoDesktop(t *testing.T) {
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+filepath.Join(t.TempDir(), "none"))
	if err := show(t.Context(), dialStatus, false); err == nil || !strings.Contains(err.Error(), "desktop") {
		t.Errorf("%v", err)
	}
}
