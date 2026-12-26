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

func TestPlist(t *testing.T) {
	text, err := plist("/Library/Kudurru & Agent/kudurru-agent")
	if err != nil {
		t.Fatal(err)
	}
	var words []string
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
				words = append(words, s)
			}
		case xml.StartElement:
			if x.Name.Local == "true" {
				words = append(words, "true")
			}
		}
	}
	want := []string{
		"Label", "io.kudurru.agent", "ProgramArguments", "/Library/Kudurru & Agent/kudurru-agent", "run", "RunAtLoad", "true", "KeepAlive", "true",
		"ThrottleInterval", "1", "ExitTimeOut", "20", "ProcessType", "Interactive", "Umask", "18",
	}
	if !slices.Equal(words, want) {
		t.Errorf("%q", words)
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
}

func (l *launch) run(_ context.Context, program string, args ...string) (string, error) {
	l.calls = append(l.calls, args[0])
	no := errors.New("exit status 5")
	switch {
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
