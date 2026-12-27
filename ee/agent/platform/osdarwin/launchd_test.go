package osdarwin

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// words reads a property list.
func words(t *testing.T, text string, err error) []string {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	d := xml.NewDecoder(strings.NewReader(text))
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		switch x := tok.(type) {
		case xml.CharData:
			if s := strings.TrimSpace(string(x)); s != "" {
				out = append(out, s)
			}
		case xml.StartElement:
			if x.Name.Local == "true" {
				out = append(out, "true")
			}
		}
	}
	return out
}

func TestPlist(t *testing.T) {
	text, err := plist("/Library/Kudurru & Agent/kudurru-agent")
	if got := words(t, text, err); !slices.Equal(got, []string{
		"Label", "io.kudurru.agent", "ProgramArguments", "/Library/Kudurru & Agent/kudurru-agent", "run", "RunAtLoad", "true", "KeepAlive", "true",
		"ThrottleInterval", "1", "ExitTimeOut", "20", "ProcessType", "Interactive", "Umask", "18",
	}) {
		t.Errorf("%q", got)
	}
	text, err = sessionPlist("/Library/Kudurru & Agent/icon")
	if got := words(t, text, err); !slices.Equal(got, []string{
		"Label", "io.kudurru.agent.icon", "ProgramArguments", "/Library/Kudurru & Agent/icon", "icon", "LimitLoadToSessionType", "Aqua",
		"RunAtLoad", "true", "ProcessType", "Interactive",
	}) {
		t.Errorf("%q", got)
	}
	text, err = infoPlist("1.2.3+a&b")
	if got := words(t, text, err); !slices.Equal(got, []string{
		"CFBundleIdentifier", "io.kudurru.agent.icon", "CFBundleName", "Kudurru Agent", "CFBundleExecutable", "Kudurru Agent",
		"CFBundlePackageType", "APPL", "CFBundleIconFile", "icon", "CFBundleShortVersionString", "1.2.3+a&b", "CFBundleVersion", "1.2.3+a&b",
		"LSUIElement", "true", "NSHighResolutionCapable", "true",
	}) {
		t.Errorf("%q", got)
	}
}

// TestPlistUmask: the daemon makes /var/run/kudurru-agent after every boot, and every user
// has to reach the socket in it. The umask of the daemon may not take that away.
func TestPlistUmask(t *testing.T) {
	text, err := plist("/x")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, found := strings.Cut(text, "<key>Umask</key>\n\t<integer>")
	number, _, _ := strings.Cut(rest, "<")
	mask, err := strconv.Atoi(number) // launchd.plist(5): an integer here is decimal
	if !found || err != nil {
		t.Fatalf("no umask, so that of the system counts, which an administrator can change: %v", err)
	}
	if left := 0o755 &^ mask; left != 0o755 {
		t.Errorf("a folder for everybody gets the mode %o", left)
	}
	if mask&0o022 != 0o022 {
		t.Errorf("umask %o: others could write", mask)
	}
}

// launch is launchd: it needs some calls until the job is gone, and refuses to load it
// until then.
type launch struct {
	loaded  bool
	leaving int
	busy    int
	broken  bool
	calls   []string
	last    []string // the arguments
}

func (l *launch) run(_ context.Context, program string, args ...string) (string, error) {
	l.calls = append(l.calls, args[0])
	l.last = args
	no := errors.New("exit status 5")
	switch {
	case program == killall:
		return "", no // nobody runs it
	case program != launchctl:
		return "", errors.New("another program")
	case args[0] == "print":
		if l.leaving > 0 {
			if l.leaving--; l.leaving == 0 {
				l.loaded = false
			}
		}
		if !l.loaded {
			return "", no
		}
	case args[0] == "bootout":
		if !l.broken {
			l.leaving = 3
		}
	case args[0] == "bootstrap":
		if l.busy--; l.busy >= 0 || l.loaded {
			return "", no
		}
		l.loaded = true
	}
	return "", nil
}

func TestDaemon(t *testing.T) {
	now := func(context.Context, time.Duration) error { return nil }
	l := &launch{busy: 2}
	d := daemon{l.run, now}
	if err := d.stop(t.Context()); err != nil || slices.Contains(l.calls, "bootout") {
		t.Errorf("stop of nothing: %v, %q", err, l.calls)
	}
	if err := d.start(t.Context()); err != nil || !l.loaded || l.calls[1] != "enable" {
		t.Errorf("start: %v, %q", err, l.calls)
	}
	if err := d.start(t.Context()); err != nil {
		t.Errorf("start of a running one: %v", err)
	}
	if err := d.stop(t.Context()); err != nil || l.loaded {
		t.Errorf("stop: %v", err)
	}
	l.loaded, l.broken = true, true
	if err := d.stop(t.Context()); err == nil {
		t.Error("no error for a service that stays")
	}
	l.loaded, l.busy = false, 1000
	if err := d.start(t.Context()); err == nil {
		t.Error("no error for a service that does not start")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := (daemon{l.run, pause}).start(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}
	if err := pause(t.Context(), 0); err != nil {
		t.Error(err)
	}
}

func TestIconJob(t *testing.T) {
	now := func(context.Context, time.Duration) error { return nil }
	l := &launch{busy: 2}
	d := daemon{l.run, now}
	if err := d.showIcon(t.Context(), 501); err != nil || !slices.Equal(l.last, []string{"bootstrap", "gui/501", "/Library/LaunchAgents/io.kudurru.agent.icon.plist"}) {
		t.Errorf("%v, %q", err, l.last)
	}
	if want := []string{"bootout", "Kudurru Agent", "bootstrap", "bootstrap", "bootstrap"}; !slices.Equal(l.calls, want) {
		t.Errorf("%q", l.calls)
	}
	l.busy = 1000
	if err := d.showIcon(t.Context(), 501); err == nil {
		t.Error("no error for an icon that does not start")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := (daemon{l.run, pause}).showIcon(ctx, 501); !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}
	// Nobody is logged in: there is no session, but the program may run all the same.
	l.calls = nil
	d.endIcon(t.Context(), 0)
	if !slices.Equal(l.calls, []string{"Kudurru Agent"}) {
		t.Errorf("%q", l.calls)
	}
}
