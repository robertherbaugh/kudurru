package oswin

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/ee/agent/platform/desktop"
)

// These tests change nothing on the machine: the rules go to a key of the user, files to a
// temporary folder. What needs the real places is in package systemtest.

// wine reports whether this is not Windows but Wine, where some answers differ. A run there
// proves nothing about Windows; it only finds mistakes early.
func wine() bool { return ntdll.NewProc("wine_get_version").Find() == nil }

func userHive(t *testing.T) *hive {
	t.Helper()
	const base = `Software\Kudurru Agent Test`
	clean := func() {
		for _, k := range []string{`\local\` + ruleID, `\local\` + vpnRule.ID, `\policy\` + ruleID, `\policy\` + vpnRule.ID, `\local`, `\policy`, ``} {
			_ = registry.DeleteKey(registry.CURRENT_USER, base+k)
		}
		_ = (&hive{root: registry.CURRENT_USER}).removeAll(base + `\policy` + hidden)
	}
	clean()
	t.Cleanup(clean)
	return &hive{root: registry.CURRENT_USER, paths: map[place]string{local: base + `\local`, policy: base + `\policy`}, call: func(place) error { return nil }}
}

func TestHive(t *testing.T) {
	h := userHive(t)
	x := &table{reg: h, journal: journalIn(t.TempDir())}
	for _, sticky := range []bool{false, true} {
		if err := x.steer(stubAddr, sticky); err != nil {
			t.Fatal(err)
		}
		now, err := h.read(local)
		if err != nil || len(now.list) != 1 {
			t.Fatalf("%+v, %v", now, err)
		}
		r := now.list[0]
		want := map[bool]life{false: lifeBoot, true: lifeEver}[sticky]
		if r.ID != ruleID || !slices.Equal(r.Names, []string{"."}) || r.Servers != "127.0.0.55" || r.Options != 8 || r.Version != 2 || r.Life != want && r.Life != lifeUnknown {
			t.Errorf("sticky %v: %+v", sticky, r)
		}
		t.Logf("sticky %v: the system says the life of the key is %d", sticky, r.Life)
	}
	if x.disturbed() {
		t.Error("nobody has changed the rule")
	}
	if err := h.remove(local, ruleID); err != nil || !x.disturbed() {
		t.Errorf("the missing rule was not noticed: %v", err)
	}
	if err := x.release(); err != nil {
		t.Fatal(err)
	}
	if now, err := h.read(local); err != nil || now.exists {
		t.Errorf("after the release: %+v, %v", now, err)
	}
}

// TestHiveKeepsOthers: the place stays while a rule of somebody else is in it, and a rule
// with other types of values does no harm.
func TestHiveKeepsOthers(t *testing.T) {
	h := userHive(t)
	if err := h.write(local, vpnRule); err != nil {
		t.Fatal(err)
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, h.paths[local]+`\`+vpnRule.ID, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(k.SetStringValue("Name", ".corp.example"), k.SetStringValue("Version", "x"), k.Close()); err != nil {
		t.Fatal(err)
	}
	x := &table{reg: h, journal: journalIn(t.TempDir())}
	if err := errors.Join(x.steer(stubAddr, false), x.release()); err != nil {
		t.Fatal(err)
	}
	now, err := h.read(local)
	if err != nil || len(now.list) != 1 || !slices.Equal(now.list[0].Names, []string{".corp.example"}) {
		t.Errorf("%+v, %v", now, err)
	}
}

// TestHiveHides: the place of the group policy goes away and comes back with all that is in
// it, also when the process that hid it was killed in between.
func TestHiveHides(t *testing.T) {
	h := userHive(t)
	if back, err := h.hide(); err != nil || back() != nil {
		t.Fatalf("without a place: %v", err)
	}
	if err := h.write(policy, vpnRule); err != nil {
		t.Fatal(err)
	}
	same := func(when string) {
		t.Helper()
		if now, err := h.read(policy); err != nil || len(now.list) != 1 || now.list[0].Servers != vpnRule.Servers {
			t.Errorf("%s: %+v, %v", when, now, err)
		}
	}
	there := func() bool {
		k, err := registry.OpenKey(h.root, h.paths[policy], registry.QUERY_VALUE)
		_ = k.Close()
		return err == nil
	}
	back, err := h.hide()
	if err != nil || there() {
		t.Fatalf("the place is not hidden: %v", err)
	}
	if err := back(); err != nil || !there() {
		t.Fatalf("the place did not come back: %v", err)
	}
	same("afterwards")
	if _, err := h.hide(); err != nil {
		t.Fatal(err)
	}
	same("after the end of the process")

	// Windows writes the rules anew while they are hidden. Those count, whether the process
	// goes on or was killed, and the old ones do not return with the end of the policy.
	old := vpnRule
	old.Servers = "192.0.2.99"
	for _, dead := range []bool{false, true} {
		if err := h.write(policy, old); err != nil {
			t.Fatal(err)
		}
		back, err := h.hide()
		if err != nil {
			t.Fatal(err)
		}
		if err := h.write(policy, vpnRule); err != nil {
			t.Fatal(err)
		}
		if !dead {
			if err := back(); err != nil {
				t.Errorf("back beside new rules: %v", err)
			}
		}
		same("written anew")
		if left, err := h.there(h.paths[policy] + hidden); err != nil || left {
			t.Errorf("killed %v: the hidden rules are still there: %v, %v", dead, left, err)
		}
	}
	if err := errors.Join(h.remove(policy, vpnRule.ID), h.removeEmpty(policy)); err != nil {
		t.Fatal(err)
	}
	if now, err := h.read(policy); err != nil || now.exists {
		t.Errorf("after the end of the policy: %+v, %v", now, err)
	}
}

func newSystem(t *testing.T) *system {
	t.Helper()
	o, err := New(platform.Options{StateDir: filepath.Join(t.TempDir(), "state")})
	if err != nil {
		t.Skip(err) // an old Windows
	}
	t.Cleanup(func() { _ = o.Close() })
	return o.(*system)
}

func TestSeal(t *testing.T) {
	s := newSystem(t)
	secret := []byte("a credential")
	sealed, err := s.Seal(secret)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, secret) {
		t.Error("the secret is readable")
	}
	if plain, err := s.Open(sealed); err != nil || !bytes.Equal(plain, secret) {
		t.Errorf("%q, %v", plain, err)
	}
	sealed[len(sealed)/2] ^= 1
	if _, err := s.Open(sealed); err == nil && !wine() {
		t.Error("a changed secret was opened")
	}
}

func TestFactsAndNetwork(t *testing.T) {
	s := newSystem(t)
	f := s.Facts()
	if f.Hostname == "" || len(strings.Split(f.OSVersion, ".")) != 3 {
		t.Errorf("%+v", f)
	}
	if id, err := s.MachineID(); err != nil || id == "" {
		t.Errorf("machine ID: %v", err)
	}
	n, err := s.Network(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range n.Links {
		if l.Index == 0 || l.Name == "" {
			t.Errorf("a link without a name or index: %+v", l)
		}
		for _, r := range l.Resolvers {
			if !usable(r.Addr()) {
				t.Errorf("resolver %s of %s", r, l.Name)
			}
		}
	}
	t.Logf("build %s, links: %+v", f.OSVersion, n.Links)
}

// TestBootID: the engine counts crashes only within one start of Windows, so without a name
// for that it would never notice a crash loop.
func TestBootID(t *testing.T) {
	const base = `Software\Kudurru Agent Test Service`
	clean := func() {
		_ = registry.DeleteKey(registry.CURRENT_USER, base+`\Boot`)
		_ = registry.DeleteKey(registry.CURRENT_USER, base)
	}
	clean()
	t.Cleanup(clean)
	if id := bootID(registry.CURRENT_USER, base); id != "" {
		t.Errorf("without a service: %q", id)
	}
	service, _, err := registry.CreateKey(registry.CURRENT_USER, base, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = service.Close() }()
	first := bootID(registry.CURRENT_USER, base)
	if again := bootID(registry.CURRENT_USER, base); first == "" || again != first {
		t.Errorf("%q, then %q", first, again)
	}
	// It ends with Windows: below such a key there can be no other one.
	k, err := registry.OpenKey(service, "Boot", registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	if sub, _, err := registry.CreateKey(k, "x", registry.WRITE); !errors.Is(err, windows.ERROR_CHILD_MUST_BE_VOLATILE) {
		t.Errorf("the name outlasts this start of Windows: %v", err)
		_ = sub.Close()
		_ = registry.DeleteKey(k, "x")
	}
	if err := errors.Join(k.Close(), registry.DeleteKey(service, "Boot")); err != nil {
		t.Fatal(err)
	}
	if next := bootID(registry.CURRENT_USER, base); next == "" || next == first {
		t.Errorf("after a restart: %q, before %q", next, first)
	}
}

// TestExclusive: nobody can share the address of the stub, and the table of sockets names
// the process that holds it.
func TestExclusive(t *testing.T) {
	s := newSystem(t)
	pc, l, err := s.Listen(t.Context(), netip.MustParseAddrPort("127.53.7.7:53"))
	if err != nil {
		if wine() {
			t.Skip(err) // it lacks an option of UDP sockets that Go needs
		}
		t.Fatal(err)
	}
	defer func() { _, _ = pc.Close(), l.Close() }()
	other := newSystem(t)
	if a, b, err := other.Listen(t.Context(), netip.MustParseAddrPort("127.53.7.7:53")); err == nil {
		_, _ = a.Close(), b.Close()
		t.Error("a second listener got the same address")
	}
	if got := holders(sockets(), []netip.Addr{netip.MustParseAddr("127.53.7.7")}, 0); !slices.Contains(got, uint32(os.Getpid())) { //nolint:gosec // G115: it fits
		t.Errorf("this process is not in the table: %v", got)
	}
	if name := nameOf(uint32(os.Getpid())); !strings.HasSuffix(name, ".exe") { //nolint:gosec // G115: it fits
		t.Errorf("the name of this process: %q", name)
	}
	found := other.Findings(t.Context())
	if len(found) != 1 || found[0].Code != platform.FindingPort53Busy {
		t.Errorf("findings: %+v", found)
	}
}

func TestDial(t *testing.T) {
	s := newSystem(t)
	l, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	for _, link := range []int{0, 1} { // 1 is the loopback
		c, err := s.Dial(t.Context(), link, "tcp", netip.MustParseAddrPort(l.Addr().String()))
		if err != nil {
			t.Errorf("link %d: %v", link, err)
			continue
		}
		_ = c.Close()
	}
	if swap(1) != 0x01000000 {
		t.Error("the order of bytes")
	}
}

// skipRights: Wine gives the files of the administrators to the user, and elsewhere only an
// administrator can give them something.
func skipRights(t *testing.T) {
	t.Helper()
	if wine() {
		t.Skip("Wine keeps no owners")
	}
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("only an administrator can give a file to the administrators")
	}
}

func rightsOf(t *testing.T, path string) object {
	t.Helper()
	o, err := look(path)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func TestPrepareState(t *testing.T) {
	skipRights(t)
	dir := filepath.Join(t.TempDir(), "state")
	for range 2 { // made, then found
		if err := prepareState(dir); err != nil {
			t.Fatal(err)
		}
		if o := rightsOf(t, dir); o.onlyAdministrators(anyChange) != nil || len(o.Allows) != 2 {
			t.Errorf("%+v", o)
		}
	}
	// One that is too open is corrected.
	open := filepath.Join(t.TempDir(), "open")
	if err := makeFolder(open, "O:BAG:BAD:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;BU)"); err != nil {
		t.Fatal(err)
	}
	if err := prepareState(open); err != nil {
		t.Fatal(err)
	}
	if o := rightsOf(t, open); o.onlyAdministrators(anyChange) != nil {
		t.Errorf("still open: %+v", o)
	}
	// A file is refused.
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if prepareState(file) == nil {
		t.Error("a file was taken for the state folder")
	}
	// So is a link, whatever it points to.
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Logf("links cannot be made here: %v", err)
	} else if o := rightsOf(t, link); !o.Link {
		t.Logf("the system hides links: %+v", o) // Wine
	} else if prepareState(link) == nil {
		t.Error("a link was taken for the state folder")
	}
}

func TestInstallProgram(t *testing.T) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("only an administrator can give a file to the administrators")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	fine := func(string) error { return nil }
	folder := filepath.Join(t.TempDir(), "Kudurru Agent")
	// The folder above belongs to the user, so nothing may stay there.
	if dst, err := installProgram(self, folder, checkPlace); err == nil || dst != "" {
		t.Errorf("installed in a folder of the user: %q", dst)
	}
	if _, err := os.Stat(folder); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("something is left: %v", err)
	}
	for range 3 { // new, and over itself
		dst, err := installProgram(self, folder, fine)
		if err != nil {
			t.Fatal(err)
		}
		if o := rightsOf(t, dst); o.onlyAdministrators(anyChange) != nil && !wine() {
			t.Errorf("%+v", o)
		}
		if again, err := installProgram(dst, folder, fine); err != nil || again != dst {
			t.Errorf("the installed program again: %q, %v", again, err)
		}
	}
	entries, err := os.ReadDir(folder)
	if err != nil || len(entries) != 1 {
		t.Errorf("%v, %v", entries, err)
	}
	// A failure brings the old one back.
	if _, err := installProgram(self, folder, func(string) error { return errors.New("no") }); err == nil {
		t.Error("no error")
	}
	if _, err := os.Stat(filepath.Join(folder, programName)); err != nil {
		t.Errorf("the old program is gone: %v", err)
	}
}

// TestSleeper is the program that runs in TestRemoveProgram, not a test.
func TestSleeper(*testing.T) {
	if os.Getenv("KUDURRU_AGENT_SLEEPER") == "1" {
		time.Sleep(time.Minute)
	}
}

// pending are the files that Windows deletes at its next start.
func pending(t *testing.T) []string {
	t.Helper()
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager`, registry.QUERY_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = k.Close() }()
	const name = "PendingFileRenameOperations" // pairs, and an empty string is "delete", so not GetStringsValue
	size, _, err := k.GetValue(name, nil)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	b := make([]byte, size)
	if n, _, err2 := k.GetValue(name, b); err2 != nil {
		t.Fatal(err, err2)
	} else {
		b = b[:n]
	}
	var words []uint16
	for i := 0; i+1 < len(b); i += 2 {
		words = append(words, uint16(b[i])|uint16(b[i+1])<<8)
	}
	var out []string
	for s := range strings.SplitSeq(string(utf16.Decode(words)), "\x00") {
		if s = strings.TrimPrefix(s, `\??\`); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// TestRemoveProgram: "uninstall" runs from the program that it removes. Windows deletes that
// at its next start, by name. An installation before that has a program of the same name,
// which has to survive: in a closed group nobody would answer DNS any more.
func TestRemoveProgram(t *testing.T) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("only an administrator can give a file to the administrators")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	fine := func(string) error { return nil }
	folder := filepath.Join(t.TempDir(), "Kudurru Agent")
	for range 2 { // removed and installed again, twice before the restart
		dst, err := installProgram(self, folder, fine)
		if err != nil {
			t.Fatal(err)
		}
		c := exec.CommandContext(t.Context(), dst, "-test.run=^TestSleeper$") //nolint:gosec // G204: this program
		c.Env = append(os.Environ(), "KUDURRU_AGENT_SLEEPER=1")
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = c.Process.Kill(), c.Wait() })
		if err := removeProgram(folder); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(dst); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the program is still in its place: %v", err)
		}
		later := pending(t)
		if len(later) == 0 {
			t.Error("the running program stays for good")
		}
		for _, p := range later {
			if strings.EqualFold(p, dst) {
				t.Errorf("Windows deletes %s at its next start, whoever has put it there by then", p)
			}
		}
	}
	if dst, err := installProgram(self, folder, fine); err != nil {
		t.Error(err)
	} else if _, err := os.Stat(dst); err != nil {
		t.Error(err)
	}
}

// TestDescription: the service looks into the file of another program only where no user
// can put one.
func TestDescription(t *testing.T) {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "msiexec.exe")) //nolint:gosec // G304: a file of Windows
	if err != nil {
		t.Skip(err)
	}
	mine := filepath.Join(t.TempDir(), "mine.exe")
	if err := os.WriteFile(mine, b, 0o600); err != nil { //nolint:gosec // G703: a folder of the test
		t.Fatal(err)
	}
	if got := description(mine); got != "mine.exe" {
		t.Errorf("a file of a user was read: %q", got)
	}
	if got := description(filepath.Join(dir, "msiexec.exe")); got == "" || got == "msiexec.exe" && !wine() {
		t.Errorf("a file of Windows: %q", got)
	}
}

// TestSystemFolder judges a file of Windows itself: it must pass on every real machine.
func TestSystemFolder(t *testing.T) {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	if err := checkPlace(filepath.Join(dir, "kernel32.dll")); err != nil {
		if wine() {
			t.Skipf("Wine has other rights: %v", err)
		}
		t.Error(err)
	}
}

func TestWatch(t *testing.T) {
	e := desktop.NewEvents()
	stop, err := watchSystem(e)
	if err != nil {
		t.Fatal(err)
	}
	announce(platform.EventNetwork) // as Windows does
	select {
	case got := <-e.C():
		if got.Kind != platform.EventNetwork {
			t.Errorf("%v", got.Kind)
		}
	case <-time.After(5 * time.Second):
		t.Error("no event")
	}
	stop()
	e.Close()
	ctx, cancel := context.WithCancel(t.Context())
	looked := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		watchKey(ctx, keyPolicies, func() {
			select {
			case looked <- struct{}{}:
			default:
			}
		})
	}()
	select {
	case <-looked:
	case <-time.After(5 * time.Second):
		t.Error("the key was not looked at")
	}
	cancel()
	<-done
}
