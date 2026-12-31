package store

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"math"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// flip is a Sealer that a test can recognize.
type flip struct{}

func (flip) Seal(b []byte) ([]byte, error) {
	out := bytes.Clone(b)
	for i := range out {
		out[i] ^= 0xff
	}
	return append([]byte("sealed"), out...), nil
}

func (f flip) Open(b []byte) ([]byte, error) {
	rest, ok := bytes.CutPrefix(b, []byte("sealed"))
	if !ok {
		return nil, errors.New("not sealed")
	}
	out, _ := f.Seal(rest)
	return out[len("sealed"):], nil
}

func open(t *testing.T) *Store {
	t.Helper()
	s := New(t.TempDir())
	s.SetSealer(flip{})
	return s
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func config(tag string) *deviceproto.Config {
	url := "https://dns.home.example:8443/dns-query"
	return &deviceproto.Config{
		Format: 1, Protocol: 1, Instance: "6f1d2c3a-8b4e-4f7a-9c21-5de0a7b3c914", Tag: strings.Repeat(tag, 8), RefreshSeconds: 900, StatusSeconds: 300,
		Device: deviceproto.ConfigDevice{ID: "k7q2mfa5xw3c", Name: "laptop", DisplayName: "Laptop"}, Pins: []string{deviceproto.Pin([]byte("key"))},
		Endpoints: []deviceproto.Endpoint{{ID: "home", DNS: url, API: deviceproto.DefaultAPI(url), Addresses: []string{}, Trust: deviceproto.TrustPin, Scope: deviceproto.ScopePublic}},
		Policy:    deviceproto.Policy{FailMode: deviceproto.FailOpen, UpdateChannel: deviceproto.ChannelStable, InternalDomains: []string{}, TrustedNetworks: []deviceproto.TrustedNetwork{}},
		Logging:   deviceproto.Logging{Mode: deviceproto.LogFull},
	}
}

// TestFiles: everything comes back as it was, a new process reads it, secrets are never
// on the disk as they are, and every file belongs to its owner alone.
func TestFiles(t *testing.T) {
	s := open(t)
	wire, _ := devicecred.Generate(devicecred.FormHeader)
	token, _ := devicecred.NewToken()
	id := &Identity{Instance: "instance-1", DeviceID: "k7q2mfa5xw3c", Credential: wire, MachineHash: strings.Repeat("a", 64), Proven: true}
	pend := &Pending{Bundle: deviceproto.Bundle{Instance: "instance-1", Token: token}, Credential: wire, Attempted: true}
	must(t, s.SetIdentity(id))
	must(t, s.SetPending(pend))
	must(t, s.SetConfig(config("b2"), config("a1")))
	state, found, err := s.State()
	if found || err != nil {
		t.Fatalf("a new store has a state: %v, %v", found, err)
	}
	state.Running, state.Stub = true, netip.MustParseAddrPort("127.0.0.56:53")
	must(t, s.SetState(state))
	must(t, s.Journal().Add(platform.JournalEntry{Kind: "nft", Undo: jsontext.Value(`{"a":1}`)}))

	files, _ := filepath.Glob(filepath.Join(s.Dir(), "*"))
	if len(files) != 8 {
		t.Fatalf("files = %q", files)
	}
	for _, f := range files {
		b, err := os.ReadFile(f) //nolint:gosec // G304: a file of this test
		must(t, err)
		if bytes.Contains(b, []byte(wire)) || bytes.Contains(b, []byte(token)) {
			t.Errorf("%s holds a secret", f)
		}
		if info, err := os.Stat(f); err != nil || info.Mode().Perm() != 0o600 && runtime.GOOS != "windows" {
			t.Errorf("%s: mode %v, %v", f, info.Mode(), err)
		}
	}

	s2 := New(s.Dir())
	if _, err := s2.Identity(); !errors.Is(err, errNoSealer) {
		t.Fatalf("without a sealer: %v", err)
	}
	s2.SetSealer(flip{})
	if got, err := s2.Identity(); err != nil || got.Credential != wire || !got.Proven {
		t.Fatalf("identity = %+v, %v", got, err)
	}
	if got, err := s2.Pending(); err != nil || got.Bundle.Token != token || !got.Attempted {
		t.Fatalf("pending = %+v, %v", got, err)
	}
	if now, before, err := s2.Config(); err != nil || now == nil || before == nil || now.Tag != strings.Repeat("b2", 8) || before.Tag != strings.Repeat("a1", 8) {
		t.Fatalf("config = %+v, %+v", now, before)
	}
	if got, found, err := s2.State(); err != nil || !found || !got.Running || got.Stub != state.Stub {
		t.Fatalf("state = %+v, %v", got, err)
	}
	if e := s2.Journal().Entries(); len(e) != 1 || e[0].Kind != "nft" {
		t.Fatalf("journal = %+v", e)
	}

	// The end of an enrollment takes its settings along; the journal outlives a wipe until
	// the system is restored.
	must(t, s2.SetIdentity(nil))
	if now, before, err := s2.Config(); err != nil || now != nil || before != nil {
		t.Fatal("the settings of the server are still there")
	}
	must(t, s2.Wipe())
	if files, _ := filepath.Glob(filepath.Join(s.Dir(), "*")); len(files) != 1 || filepath.Base(files[0]) != journalFile {
		t.Fatalf("after a wipe: %q", files)
	}
	must(t, s2.Journal().Remove())
	must(t, s2.Wipe())
	if files, _ := filepath.Glob(filepath.Join(s.Dir(), "*")); len(files) != 0 {
		t.Fatalf("after another wipe: %q", files)
	}
}

// TestDamagedFiles: the agent starts all the same, says what is wrong without quoting a
// secret, and never writes over a journal that it cannot read.
func TestDamagedFiles(t *testing.T) {
	s := open(t)
	wire, _ := devicecred.Generate(devicecred.FormHeader)
	put := func(name, content string) {
		must(t, os.WriteFile(filepath.Join(s.Dir(), name), []byte(content), 0o600))
	}
	sealed, _ := flip{}.Seal([]byte(`{"credential":"` + wire + `","deviceID":7}`))
	put(secretFile, string(sealed))
	if v, err := s.Identity(); v != nil || err == nil || strings.Contains(err.Error(), wire[4:12]) {
		t.Fatalf("identity = %+v, %v", v, err)
	}
	put(pendingFile, "not sealed")
	if v, err := s.Pending(); v != nil || err == nil {
		t.Fatalf("pending = %+v, %v", v, err)
	}
	put(configFile, `{"format":1,"surprise":true}`)
	put(prevFile, "")
	if now, before, err := s.Config(); err == nil || now != nil || before != nil {
		t.Fatalf("config = %+v, %+v", now, before)
	}
	put(stateFile, `{"version":`)
	if v, found, err := s.State(); v == nil || found || err == nil {
		t.Fatalf("state = %+v, %v, %v", v, found, err)
	}
	put(journalFile, `{"version":1,"entries":[`)
	if s.Journal().Err() == nil || s.Journal().Add(platform.JournalEntry{Kind: "nft"}) == nil || s.Journal().Remove() == nil {
		t.Fatal("a journal that cannot be read was changed")
	}
	if b, _ := os.ReadFile(filepath.Join(s.Dir(), journalFile)); string(b) != `{"version":1,"entries":[` {
		t.Fatalf("journal = %q", b)
	}
	must(t, s.Wipe())
	if _, err := os.Stat(filepath.Join(s.Dir(), journalFile)); err != nil {
		t.Fatal("a wipe removed a journal that could not be read")
	}
}

// TestCopies: one whole file of a pair is enough, the error says that something is wrong,
// and the end of an enrollment leaves no copy behind that could bring it back.
func TestCopies(t *testing.T) {
	wire, _ := devicecred.Generate(devicecred.FormHeader)
	for _, bad := range []string{secretFile, secretCopy, configFile, configCopy} {
		for _, content := range []string{"", "\x00\x00", `{"format":1}`} {
			s := open(t)
			must(t, s.SetIdentity(&Identity{Instance: "instance-1", Credential: wire}))
			must(t, s.SetConfig(config("b2"), nil))
			must(t, os.WriteFile(filepath.Join(s.Dir(), bad), []byte(content), 0o600))
			id, idErr := s.Identity()
			now, _, cfgErr := s.Config()
			if id == nil || id.Credential != wire || now == nil || now.Tag != strings.Repeat("b2", 8) {
				t.Fatalf("%s = %q: %+v, %v, %+v, %v", bad, content, id, idErr, now, cfgErr)
			}
			if (idErr != nil) != strings.HasPrefix(bad, "secret") || (cfgErr != nil) != strings.HasPrefix(bad, "config") {
				t.Fatalf("%s = %q: %v, %v", bad, content, idErr, cfgErr)
			}
			must(t, s.SetIdentity(nil))
			if files, _ := filepath.Glob(filepath.Join(s.Dir(), "*")); len(files) != 0 {
				t.Fatalf("files = %q", files)
			}
		}
	}
	// A power cut between the two writes: the older copy waits until the file is damaged.
	s := open(t)
	must(t, s.SetConfig(config("a1"), nil))
	b, err := deviceproto.Encode(config("b2"))
	must(t, err)
	must(t, s.write(configFile, b))
	if now, _, err := s.Config(); err != nil || now.Tag != strings.Repeat("b2", 8) {
		t.Fatalf("config = %+v, %v", now, err)
	}
	must(t, os.Truncate(filepath.Join(s.Dir(), configFile), 7))
	if now, _, err := s.Config(); err == nil || now == nil || now.Tag != strings.Repeat("a1", 8) {
		t.Fatalf("config = %+v, %v", now, err)
	}
}

// TestLinks: a file that is a link, a folder or a pipe is refused, and a write never goes
// through a link (11.10, rules 2 and 3).
func TestLinks(t *testing.T) {
	s := open(t)
	outside := filepath.Join(t.TempDir(), "outside")
	must(t, os.WriteFile(outside, []byte(`{"version":1,"running":true}`), 0o600))
	if err := os.Symlink(outside, filepath.Join(s.Dir(), stateFile)); err != nil {
		t.Skip(err)
	}
	if v, found, err := s.State(); found || err == nil || v.Running {
		t.Fatalf("a link was read: %+v, %v", v, err)
	}
	must(t, s.SetState(new(State)))
	if b, _ := os.ReadFile(outside); string(b) != `{"version":1,"running":true}` { //nolint:gosec // G304: a file of this test
		t.Fatalf("a write went through a link: %q", b)
	}
	if info, err := os.Lstat(filepath.Join(s.Dir(), stateFile)); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("the link is still there: %v, %v", info.Mode(), err)
	}
	must(t, os.Mkdir(filepath.Join(s.Dir(), secretFile), 0o700))
	if _, err := s.Identity(); err == nil {
		t.Fatal("a folder was read")
	}
	must(t, os.Symlink(t.TempDir(), filepath.Join(s.Dir(), logDir)))
	if _, err := s.LogFile(); err == nil {
		t.Fatal("the log follows a link")
	}
	big := filepath.Join(s.Dir(), configFile)
	must(t, os.WriteFile(big, nil, 0o600))
	must(t, os.Truncate(big, maxFile+1))
	if b, err := s.read(configFile); err == nil {
		t.Fatalf("%d bytes were read", len(b))
	}
}

// TestInterruptedWrite: a temporary file of a dead process is never read and goes away at
// the next start.
func TestInterruptedWrite(t *testing.T) {
	s := open(t)
	must(t, s.SetState(&State{Running: true}))
	left := filepath.Join(s.Dir(), stateFile+".123.tmp")
	must(t, os.WriteFile(left, []byte(`{"version`), 0o600))
	if v, found, err := s.State(); err != nil || !found || !v.Running {
		t.Fatalf("state = %+v, %v", v, err)
	}
	s.Clean()
	if _, err := os.Stat(left); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the temporary file is still there")
	}
}

func TestJournal(t *testing.T) {
	s := open(t)
	j := s.Journal()
	if err := j.Remove(); err == nil {
		t.Fatal("an empty journal has no newest entry")
	}
	for i := range 3 {
		must(t, j.Add(platform.JournalEntry{Kind: fmt.Sprint(i), Undo: jsontext.Value(`"$(reboot)"`)}))
	}
	must(t, j.Remove())
	// Every change is on the disk at once, not only in this process.
	got := New(s.Dir()).Journal().Entries()
	if len(got) != 2 || got[0].Kind != "0" || got[1].Kind != "1" || string(got[1].Undo) != `"$(reboot)"` {
		t.Fatalf("entries = %+v", got)
	}
	got[0].Kind = "changed"
	if j.Entries()[0].Kind != "0" {
		t.Fatal("a caller changed the journal")
	}
	// When the disk refuses the entry, the change must not be made.
	must(t, os.RemoveAll(s.Dir()))
	if j.Add(platform.JournalEntry{Kind: "3"}) == nil || len(j.Entries()) != 2 {
		t.Fatal("an entry that is not on the disk counts")
	}
	// But a disk that refuses everything keeps nobody from undoing what was changed.
	for want := range 2 {
		must(t, j.Remove())
		if left := 1 - want; len(j.Entries()) != left {
			t.Fatalf("%d entries, not %d", len(j.Entries()), left)
		}
	}
}

// TestDamagedJournal: the agent begins a new list and keeps the old one for a person. An
// error of the disk is no damage: the next try may read the file.
func TestDamagedJournal(t *testing.T) {
	s := open(t)
	path := filepath.Join(s.Dir(), journalFile)
	must(t, os.WriteFile(path, []byte(`{"version":1,"entries":[{"kind":"tun`), 0o600))
	j := s.Journal()
	if j.Err() == nil || j.Add(platform.JournalEntry{Kind: "0"}) == nil || j.Remove() == nil {
		t.Fatal("a damaged journal counts")
	}
	if done, err := j.SetAside(); err != nil || !done {
		t.Fatalf("set aside: %v, %v", done, err)
	}
	must(t, j.Add(platform.JournalEntry{Kind: "0", Undo: jsontext.Value(`{}`)}))
	must(t, New(s.Dir()).Journal().Err())
	if b, err := os.ReadFile(filepath.Join(s.Dir(), journalOld)); err != nil || !strings.HasSuffix(string(b), `"tun`) {
		t.Fatalf("the old journal is %q, %v", b, err)
	}
	if done, err := j.SetAside(); err != nil || done {
		t.Fatalf("a good journal was set aside: %v, %v", done, err)
	}
	must(t, j.Remove())
	must(t, s.Wipe())
	if left, err := os.ReadDir(s.Dir()); err != nil || len(left) > 0 {
		t.Fatalf("left %v, %v", left, err)
	}

	must(t, os.Mkdir(path, 0o700)) // cannot be read, for whatever reason
	j = New(s.Dir()).Journal()
	if done, err := j.SetAside(); err != nil || done || j.Err() == nil {
		t.Fatalf("set aside: %v, %v; the journal says %v", done, err, j.Err())
	}
	must(t, os.Remove(path))
	must(t, j.Err())
}

// TestRemovalCode: spaces, hyphens and lower case do not matter, five wrong ones an hour
// are allowed, and the count survives a restart (5.12).
func TestRemovalCode(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	code, hash := deviceproto.RemovalCode(key, "k7q2mfa5xw3c"), deviceproto.RemovalCodeHash(key, "k7q2mfa5xw3c")
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	s := open(t)
	m, _, _ := s.State()
	if r := m.CheckCode(hash, "", now); r != CodeNeeded || len(m.CodeTries) != 0 {
		t.Fatalf("result = %v", r)
	}
	if r := m.CheckCode(hash, " "+strings.ToLower(code[:3])+" "+code[3:]+" ", now); r != CodeAccepted {
		t.Fatalf("result = %v", r)
	}
	for i := range codeTries {
		if r := m.CheckCode(hash, "AAAAA-AAAAA", now.Add(time.Duration(i)*time.Minute)); r != CodeWrong {
			t.Fatalf("try %d: %v", i, r)
		}
	}
	must(t, s.SetState(m))
	m, _, _ = New(s.Dir()).State()
	if r := m.CheckCode(hash, code, now.Add(59*time.Minute)); r != CodeLimited {
		t.Fatalf("result = %v", r)
	}
	if r := m.CheckCode(hash, code, now.Add(time.Hour)); r != CodeAccepted {
		t.Fatalf("an hour later: %v", r)
	}
}

// TestMemory: the lists have limits, so that a laptop that travels does not grow a file.
func TestMemory(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	m, _, _ := New(t.TempDir()).State()
	m.Won("", "home", now)
	for i := range 40 {
		m.Won(fmt.Sprint(i), "home", now.Add(time.Duration(i)*time.Second))
		m.Good("dns.example", netip.AddrFrom4([4]byte{192, 0, 2, byte(i)}), now.Add(time.Duration(i)*time.Second))
		m.AddGap(now, now.Add(-time.Hour), deviceproto.ReasonNoNetwork)
		m.AddTamper(now, deviceproto.TamperAgentKilled)
	}
	if _, old := m.Winner["7"]; len(m.Winner) != maxNetworks || old {
		t.Errorf("%d networks", len(m.Winner))
	}
	if got := m.Remembered("dns.example", now); len(got) != maxAddresses || got[0] != netip.MustParseAddr("192.0.2.39") {
		t.Errorf("addresses = %v", got)
	}
	m.Bad("dns.example", netip.MustParseAddr("192.0.2.39"))
	if got := m.Remembered("dns.example", now); slices.Contains(got, netip.MustParseAddr("192.0.2.39")) {
		t.Errorf("addresses = %v", got)
	}
	if got := m.Remembered("dns.example", now.Add(addressDays+time.Hour)); len(got) != 0 {
		t.Errorf("after a month: %v", got)
	}
	if len(m.Gaps) != deviceproto.MaxGaps || len(m.Tamper) != deviceproto.MaxTamper || m.Gaps[0].To.Time().Before(m.Gaps[0].From.Time()) {
		t.Errorf("%d gaps, %d events, %+v", len(m.Gaps), len(m.Tamper), m.Gaps[0])
	}
	m.OpenPortal("hotel", now)
	m.OpenPortal("hotel", now.Add(time.Hour))
	if n := m.PortalWindows("hotel", now.Add(2*time.Hour)); n != 2 {
		t.Errorf("%d windows", n)
	}
	if n := m.PortalWindows("hotel", now.Add(-time.Hour)); n != 2 {
		t.Errorf("%d windows after the clock was set back", n)
	}
	m.OpenPortal("cafe", now.Add(25*time.Hour))
	if n := m.PortalWindows("hotel", now.Add(25*time.Hour)); n != 0 || len(m.Portal) != 1 {
		t.Errorf("%d windows a day later, %v", n, m.Portal)
	}
}

// TestLogFile: five files, and no more.
func TestLogFile(t *testing.T) {
	s := open(t)
	l, err := s.LogFile()
	must(t, err)
	line := append(bytes.Repeat([]byte("x"), 1<<20-1), '\n')
	for range 14 {
		n, err := l.Write(line)
		if n != len(line) || err != nil {
			t.Fatalf("%d, %v", n, err)
		}
	}
	must(t, l.Close())
	if _, err := l.Write(line); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("after Close: %v", err)
	}
	files, _ := filepath.Glob(filepath.Join(s.Dir(), logDir, "*"))
	if len(files) != logFiles {
		t.Fatalf("files = %q", files)
	}
	for _, f := range files {
		if info, err := os.Stat(f); err != nil || info.Size() > logSize || info.Mode().Perm() != 0o600 && runtime.GOOS != "windows" {
			t.Fatalf("%s: %d bytes, %v, %v", f, info.Size(), info.Mode(), err)
		}
	}
	l, err = s.LogFile() // the next start goes on in the same file
	must(t, err)
	_, _ = io.WriteString(l, "more\n")
	must(t, l.Close())
	must(t, s.Wipe())
	if _, err := os.Stat(filepath.Join(s.Dir(), logDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the logs are still there")
	}
}

// TestParseManaged: a policy with a mistake is refused as a whole, and the error quotes
// nothing of it.
func TestParseManaged(t *testing.T) {
	m, err := ParseManaged([]byte(`{"EnrollmentLink":"kdl1_abc","AllowPause":true,"MaxPauseMinutes":10,"HideTray":true,"LogLevel":"debug"}`))
	if err != nil || m.EnrollmentLink != "kdl1_abc" || m.PauseLimit(3600) != 600 || m.PauseLimit(60) != 60 || !m.HideTray || m.Level().String() != "DEBUG" {
		t.Fatalf("%+v, %v", m, err)
	}
	for _, bad := range []string{``, `[]`, `{"AllowPaus":false}`, `{"AllowPause":"no"}`, `{"MaxPauseMinutes":-1}`, `{"LogLevel":"trace"}`, `{"EnrollmentLink":"kdl1_secret","x":1}`, `{} {}`} {
		if m, err := ParseManaged([]byte(bad)); err == nil || m != (Managed{}) || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %+v, %v", bad, m, err)
		}
	}
	no := false
	if got := (Managed{AllowPause: &no}).PauseLimit(3600); got != 0 {
		t.Errorf("limit = %d", got)
	}
	if got := (Managed{}).PauseLimit(3600); got != 3600 {
		t.Errorf("limit = %d", got)
	}
	most := math.MaxInt/60 + 1
	if got := (Managed{MaxPauseMinutes: &most}).PauseLimit(3600); got != 3600 {
		t.Errorf("limit = %d", got)
	}
	// The same link in another form is the same link: it is used once.
	b := deviceproto.NewBundle("6f1d2c3a-8b4e", []string{deviceproto.Pin([]byte("k"))}, config("aa").Endpoints)
	text, err := b.Encode()
	must(t, err)
	if x, y := (Managed{EnrollmentLink: text}).LinkDigest(), (Managed{EnrollmentLink: "  " + deviceproto.Link(text) + "\n"}).LinkDigest(); x != y || x == "" {
		t.Errorf("digests %q and %q", x, y)
	}
	if (Managed{}).LinkDigest() != "" {
		t.Error("no link has a digest")
	}
}

// TestClockWasAhead: the clock of the machine was years ahead for a while. What happened
// then does not lock anybody out for years.
func TestClockWasAhead(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	code, hash := deviceproto.RemovalCode(key, "k7q2mfa5xw3c"), deviceproto.RemovalCodeHash(key, "k7q2mfa5xw3c")
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	m, _, _ := New(t.TempDir()).State()
	ahead := now.AddDate(10, 0, 0)
	for range codeTries {
		m.CheckCode(hash, "AAAAA-AAAAA", ahead)
		m.CheckPauseCode(hash, "AAAAA-AAAAA", ahead)
		m.OpenPortal("hotel", ahead)
	}
	m.RevokedAt = ahead
	m.ClockSetBack(now)
	if r, p, n := m.CheckCode(hash, code, now), m.CheckPauseCode(hash, code, now), m.PortalWindows("hotel", now); r != CodeLimited || p != CodeLimited || n != codeTries {
		t.Errorf("setting the clock back gives new tries: %v, %v, %d windows", r, p, n)
	}
	if r, p := m.CheckCode(hash, code, now.Add(time.Hour)), m.CheckPauseCode(hash, code, now.Add(time.Hour)); r != CodeAccepted || p != CodeAccepted {
		t.Errorf("an hour later: %v, %v", r, p)
	}
	if n := m.PortalWindows("hotel", now.Add(portalDay)); n != 0 || !m.RevokedAt.Equal(now) {
		t.Errorf("a day later: %d windows, revoked at %v", n, m.RevokedAt)
	}
}
