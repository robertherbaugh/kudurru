package systemtest

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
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
	"unsafe"

	"github.com/miekg/dns"
	"github.com/tailscale/wf"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

const (
	service    = "KudurruAgent"
	localRules = `SYSTEM\CurrentControlSet\Services\Dnscache\Parameters\DnsPolicyConfig`
	groupRules = `SOFTWARE\Policies\Microsoft\Windows NT\DNSClient\DnsPolicyConfig`
	ruleKey    = "{9BFC465E-2823-48CC-9E36-A522D10D9E69}"
	otherKey   = "{5D5F1A3C-0C0E-4B43-9C55-6A3C0C1F7E11}"
	stub       = "127.0.0.55:53"
	userName   = "kudurru-test"
	runKey     = `SOFTWARE\Microsoft\Windows\CurrentVersion\Run`
)

func administrator() bool { return windows.GetCurrentProcessToken().IsElevated() }

func isServer() bool { return windows.RtlGetVersion().ProductType != 1 }

func folder(t *testing.T, id *windows.KNOWNFOLDERID) string {
	t.Helper()
	p, err := windows.KnownFolderPath(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// The other user. public is a folder that he can use too.
type person struct{ password, public string }

var other person

func makePerson(w *world) {
	w.t.Helper()
	dir := filepath.Join(folder(w.t, windows.FOLDERID_Public), "kudurru-agent-test")
	// With more than 14 characters "net user" asks a question.
	other = person{password: "Kx7!" + rand.Text()[:10], public: dir}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		w.t.Fatal(err)
	}
	w.must("", "icacls.exe", dir, "/grant", "*S-1-1-0:(OI)(CI)F")
	_ = exec.CommandContext(w.t.Context(), "net.exe", "user", userName, "/delete").Run()
	// The password would be in the log of the test.
	if b, err := exec.CommandContext(w.t.Context(), "net.exe", "user", userName, other.password, "/add").CombinedOutput(); err != nil { //nolint:gosec // G204: a test user
		w.t.Fatalf("the second user: %v\n%s", err, b)
	}
	self, err := os.Executable()
	if err != nil {
		w.t.Fatal(err)
	}
	copyFile(w.t, self, filepath.Join(dir, "helper.exe"))
	w.t.Cleanup(func() {
		_ = exec.CommandContext(context.Background(), "net.exe", "user", userName, "/delete").Run()
		_ = os.RemoveAll(dir)
	})
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	b, err := os.ReadFile(from) //nolint:gosec // G304: a file of this test
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, b, 0o755); err != nil { //nolint:gosec // G306: the other user runs it
		t.Fatal(err)
	}
}

// startAsUser runs this test program as the other user: how a person starts a program
// from a session of his own.
func (w *world) startAsUser(exe, what string, args ...string) (process windows.Handle, out string) {
	w.t.Helper()
	out = filepath.Join(other.public, rand.Text()+".txt")
	line := windows.ComposeCommandLine(append([]string{exe, "helper", out, what}, args...))
	text := func(s string) *uint16 {
		p, err := windows.UTF16PtrFromString(s)
		if err != nil {
			w.t.Fatal(err)
		}
		return p
	}
	const withProfile = 1
	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	proc := windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateProcessWithLogonW")
	ok, _, err := proc.Call(uintptr(unsafe.Pointer(text(userName))), uintptr(unsafe.Pointer(text("."))), uintptr(unsafe.Pointer(text(other.password))), withProfile, //nolint:gosec // G103: a structure of the system
		uintptr(unsafe.Pointer(text(exe))), uintptr(unsafe.Pointer(text(line))), windows.CREATE_NO_WINDOW, 0, uintptr(unsafe.Pointer(text(other.public))), uintptr(unsafe.Pointer(&si)), uintptr(unsafe.Pointer(&pi))) //nolint:gosec // G103: a structure of the system
	if ok == 0 {
		w.t.Fatalf("a program as the second user: %v", err)
	}
	_ = windows.CloseHandle(pi.Thread)
	return pi.Process, out
}

func wait(t *testing.T, process windows.Handle, out string) result {
	t.Helper()
	defer func() { _ = windows.CloseHandle(process) }()
	if e, err := windows.WaitForSingleObject(process, 3*60*1000); err != nil || e != windows.WAIT_OBJECT_0 {
		_ = windows.TerminateProcess(process, 97)
		t.Fatalf("a program of the second user did not end: %v", err)
	}
	var code uint32
	if err := windows.GetExitCodeProcess(process, &code); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(out) //nolint:gosec // G304: made by the helper
	return result{string(b), int(code)}
}

func (w *world) asUser(what string, args ...string) result {
	w.t.Helper()
	p, out := w.startAsUser(filepath.Join(other.public, "helper.exe"), what, args...)
	r := wait(w.t, p, out)
	w.t.Logf("as the second user: %s %q: exit %d %s", what, hide(args), r.code, r.out)
	return r
}

// hold makes the other user take an address until the returned function is called.
func (w *world) hold(at string) (release func()) {
	w.t.Helper()
	flag := filepath.Join(other.public, rand.Text())
	if err := os.WriteFile(flag, nil, 0o600); err != nil {
		w.t.Fatal(err)
	}
	p, out := w.startAsUser(filepath.Join(other.public, "helper.exe"), "hold", at, flag)
	release = func() {
		_ = os.Remove(flag)
		wait(w.t, p, out)
	}
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if _, err := os.Stat(flag + ".held"); err == nil {
			return release
		}
		if time.Now().After(end) {
			release()
			b, _ := os.ReadFile(out) //nolint:gosec // G304: made by the helper
			w.t.Fatalf("the second user could not take %s: %s", at, b)
		}
	}
}

// picture is the DNS settings of the machine as text: both places of the name resolution
// rules, and the DNS servers of every interface.
func picture(t *testing.T) string {
	t.Helper()
	var out strings.Builder
	var walk func(path string, only []string)
	walk = func(path string, only []string) {
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.READ|registry.WOW64_64KEY)
		if err != nil {
			fmt.Fprintf(&out, "%s: %v\n", path, err)
			return
		}
		defer func() { _ = k.Close() }()
		fmt.Fprintf(&out, "%s\n", path)
		values, err := k.ReadValueNames(-1)
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(values)
		for _, v := range values {
			if only != nil && !slices.Contains(only, v) {
				continue
			}
			b := make([]byte, 16<<10)
			n, kind, err := k.GetValue(v, b)
			fmt.Fprintf(&out, "  %s %d %x %v\n", v, kind, b[:min(n, len(b))], err)
		}
		keys, err := k.ReadSubKeyNames(-1)
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(keys)
		for _, s := range keys {
			walk(path+`\`+s, only)
		}
	}
	walk(localRules, nil)
	walk(groupRules, nil)
	walk(`SYSTEM\CurrentControlSet\Services\Tcpip\Parameters\Interfaces`, []string{"NameServer", "DhcpNameServer"})
	walk(`SYSTEM\CurrentControlSet\Services\Tcpip6\Parameters\Interfaces`, []string{"NameServer", "Dhcpv6DNSServers"})
	return out.String()
}

// ruleIn reports the servers of the agent's rule in a place, and whether a restart of
// Windows removes it: below a key that ends with Windows there can be no other one.
func ruleIn(t *testing.T, place string) (servers string, volatile bool) {
	t.Helper()
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, place+`\`+ruleKey, registry.QUERY_VALUE|registry.CREATE_SUB_KEY|registry.WOW64_64KEY)
	if errors.Is(err, registry.ErrNotExist) {
		return "", false
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = k.Close() }()
	servers, _, err = k.GetStringValue("GenericDNSServers")
	if err != nil {
		t.Fatal(err)
	}
	sub, _, err := registry.CreateKey(k, "life", registry.WRITE)
	if errors.Is(err, windows.ERROR_CHILD_MUST_BE_VOLATILE) {
		return servers, true
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(sub.Close(), registry.DeleteKey(k, "life")); err != nil {
		t.Fatal(err)
	}
	return servers, false
}

// addRule adds a rule of somebody else and returns a function that removes it.
func addRule(t *testing.T, place, name, servers string) (remove func()) {
	t.Helper()
	parent, had, err := registry.CreateKey(registry.LOCAL_MACHINE, place, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	if there, err := parent.ReadSubKeyNames(-1); err == nil && slices.Equal(there, []string{ruleKey}) {
		had = false // only the agent's rule keeps it
	}
	k, _, err := registry.CreateKey(parent, otherKey, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(k.SetDWordValue("Version", 2), k.SetStringsValue("Name", []string{name}), k.SetStringValue("GenericDNSServers", servers),
		k.SetDWordValue("ConfigOptions", 8), k.SetStringValue("DisplayName", "Corporate DNS"), k.Close(), parent.Close()); err != nil {
		t.Fatal(err)
	}
	return func() {
		_ = registry.DeleteKey(registry.LOCAL_MACHINE, place+`\`+otherKey)
		if !had {
			_ = registry.DeleteKey(registry.LOCAL_MACHINE, place) // stays while it holds something
		}
	}
}

func serviceState(t *testing.T) (state svc.State, pid uint32, exists bool) {
	t.Helper()
	m, err := mgr.Connect()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Disconnect() }()
	s, err := m.OpenService(service)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return 0, 0, false
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	now, err := s.Query()
	if err != nil {
		t.Fatal(err)
	}
	return now.State, now.ProcessId, true
}

func waitService(t *testing.T, want svc.State, not uint32) uint32 {
	t.Helper()
	for end := time.Now().Add(90 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if state, pid, ok := serviceState(t); ok && state == want && (want == svc.Stopped || pid != not) {
			return pid
		}
	}
	t.Fatalf("the service did not reach the state %d", want)
	return 0
}

func kill(t *testing.T, pid uint32) {
	t.Helper()
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	if err := windows.TerminateProcess(h, 1); err != nil {
		t.Fatal(err)
	}
}

// foreignServer answers DNS on port 53 of an address of this machine that is not a
// loopback one: for the filters it is a server on the network. "" when there is none.
func foreignServer(t *testing.T) string {
	t.Helper()
	c, err := new(net.Dialer).DialContext(t.Context(), "udp4", "192.0.2.1:9") // sends nothing
	if err != nil {
		t.Logf("no foreign server: %v", err)
		return ""
	}
	own := c.LocalAddr().(*net.UDPAddr).AddrPort().Addr()
	_ = c.Close()
	at := netip.AddrPortFrom(own, 53).String()
	answer := dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		r := new(dns.Msg)
		r.SetReply(q)
		if len(q.Question) == 1 && q.Question[0].Qtype == dns.TypeA {
			r.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 1}, A: net.IPv4(203, 0, 113, 53)}}
		}
		_ = w.WriteMsg(r)
	})
	pc, err := new(net.ListenConfig).ListenPacket(t.Context(), "udp4", at)
	if err != nil {
		t.Logf("no foreign server: %v", err)
		return ""
	}
	s := &dns.Server{PacketConn: pc, Handler: answer}
	go func() { _ = s.ActivateAndServe() }()
	t.Cleanup(func() { _ = s.Shutdown() })
	return at
}

// blockDNS does what a VPN client does that lets no DNS out beside its tunnel.
func blockDNS(t *testing.T) (end func()) {
	t.Helper()
	s, err := wf.New(&wf.Options{Name: "a VPN of the test", Dynamic: true})
	if err != nil {
		t.Fatal(err)
	}
	guid := func() windows.GUID {
		g, err := windows.GenerateGUID()
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	sub := wf.SublayerID(guid())
	err = s.AddSublayer(&wf.Sublayer{ID: sub, Name: "a VPN of the test", Weight: 0x7fff})
	for _, layer := range []wf.LayerID{wf.LayerALEAuthConnectV4, wf.LayerALEAuthConnectV6} {
		err = errors.Join(err, s.AddRule(&wf.Rule{
			ID: wf.RuleID(guid()), Name: "no DNS", Layer: layer, Sublayer: sub, Weight: 1, Action: wf.ActionBlock,
			Conditions: []*wf.Match{{Field: wf.FieldIPRemotePort, Op: wf.MatchTypeEqual, Value: uint16(53)}},
		}))
	}
	if err != nil {
		_ = s.Close()
		t.Fatal(err)
	}
	return func() { _ = s.Close() }
}

func TestWindows(t *testing.T) {
	needed(t)
	if _, _, exists := serviceState(t); exists {
		t.Fatal("the agent is installed already; this test is for a fresh machine")
	}
	w := newWorld(t, program(t))
	makePerson(w)
	state := filepath.Join(folder(t, windows.FOLDERID_ProgramData), "Kudurru Agent")
	programs := filepath.Join(folder(t, windows.FOLDERID_ProgramFiles), "Kudurru Agent")
	installed := filepath.Join(programs, "kudurru-agent.exe")
	install := []string{"install"}
	if isServer() {
		install = append(install, "--allow-server", "1")
	}
	foreign := foreignServer(t)
	before := picture(t)
	t.Cleanup(func() {
		if _, _, exists := serviceState(t); !exists {
			return
		}
		w.t = t
		w.run("", "sc.exe", "stop", service)
		w.run("", w.agent, "uninstall", "--package")
		w.run("", "sc.exe", "delete", service)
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
		w.refused("take") // nobody else can be the service
	})
	part("a state folder of a user is refused", func(t *testing.T) {
		w.allowed("mkdir", state)
		if r := w.run("", w.agent, install...); r.code == 0 {
			t.Error("installed with a state folder that belongs to a user")
		}
		if _, _, exists := serviceState(t); exists {
			t.Error("the service was registered all the same")
		}
		if err := os.RemoveAll(state); err != nil {
			t.Fatal(err)
		}
		_ = os.RemoveAll(programs)
	})
	part("a state folder that is a link is refused", func(t *testing.T) {
		w.must("", "cmd.exe", "/c", "mklink", "/J", state, other.public)
		if r := w.run("", w.agent, install...); r.code == 0 {
			t.Error("installed with a state folder that is a link")
		}
		if err := os.Remove(state); err != nil {
			t.Fatal(err)
		}
		_ = os.RemoveAll(programs)
	})
	part("install", func(t *testing.T) {
		if isServer() {
			if r := w.run("", w.agent, "install"); r.code == 0 {
				t.Error("installed on a Windows Server without a question")
			}
			if _, _, exists := serviceState(t); exists {
				t.Error("the service was registered all the same")
			}
			for _, dir := range []string{state, programs} {
				if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("%s after a refused installation: %v", dir, err)
				}
			}
		}
		w.must("", w.agent, install...)
		waitService(t, svc.Running, 0)
		same(t, "after the installation", before, picture(t))
		if s, err := w.status(); err != nil || s.State != ipc.StateUnenrolled {
			t.Errorf("%+v, %v", s, err)
		}
		m, err := mgr.Connect()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = m.Disconnect() }()
		s, err := m.OpenService(service)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		if c, err := s.Config(); err != nil || c.BinaryPathName != `"`+installed+`" run` || c.StartType != mgr.StartAutomatic {
			t.Errorf("%+v, %v", c, err)
		}
	})
	part("rights of a normal user", func(*testing.T) {
		w.refused("write", installed)
		w.refused("create", filepath.Join(programs, "version.dll"))
		w.refused("mkdir", filepath.Join(programs, "x"))
		w.refused("list", state)
		w.refused("create", filepath.Join(state, "x"))
		w.refused("endpoint", "admin")
		w.refused("take")
		w.allowed("endpoint", "status")
		if r := w.asUser("run", installed, "status"); r.code != 3 {
			w.t.Errorf("status as a normal user: %d %s", r.code, r.out)
		}
		w.refused("run", "sc.exe", "stop", service)
	})
	part("enroll", func(t *testing.T) {
		w.must(link(w.server), w.agent, "enroll", "--yes", "-")
		w.until(time.Minute, ipc.StateProtected)
		w.protected()
		servers, volatile := ruleIn(t, localRules)
		if servers != "127.0.0.55" || !volatile {
			t.Errorf("rule for %q; it ends with this start of Windows: %v", servers, volatile)
		}
		if servers, _ := ruleIn(t, groupRules); servers != "" {
			t.Error("a rule in the place of the group policy, which has none")
		}
		// Not with w.run: the list has 40000 lines, and nobody finds anything else in a log with it.
		out, err := exec.CommandContext(t.Context(), "netsh.exe", "wfp", "show", "filters", "file=-").CombinedOutput()
		if err != nil || !bytes.Contains(out, []byte("Kudurru Agent")) {
			t.Errorf("Windows does not list the filters of the agent: %v", err)
		}
	})
	part("a VPN that blocks DNS", func(*testing.T) {
		end := blockDNS(w.t)
		defer end()
		w.protected()
	})
	part("rules of the group policy", func(t *testing.T) {
		remove := addRule(t, groupRules, ".corp.example", "192.0.2.53")
		defer remove()
		for end := time.Now().Add(30 * time.Second); ; time.Sleep(200 * time.Millisecond) {
			if servers, _ := ruleIn(t, groupRules); servers == "127.0.0.55" {
				break
			}
			if time.Now().After(end) {
				t.Fatal("the rule was not written to the place that counts now")
			}
		}
		w.until(time.Minute, ipc.StateProtected)
		w.protected()
		// The DNS client listens to other messages now. It has to forget the rule and to learn
		// it again.
		w.must("", "sc.exe", "stop", service)
		waitService(t, svc.Stopped, 0)
		w.open()
		w.must("", "sc.exe", "start", service)
		waitService(t, svc.Running, 0)
		w.until(time.Minute, ipc.StateProtected)
		w.protected()
	})
	// lasting waits until the rule outlasts a restart of Windows, or does not any more.
	lasting := func(t *testing.T, place string, want bool) {
		t.Helper()
		for end := time.Now().Add(2 * time.Minute); ; time.Sleep(time.Second) {
			if servers, volatile := ruleIn(t, place); servers != "" && volatile != want {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("the rule outlasts a restart of Windows: not %v within 2 minutes", want)
			}
			_, _ = resolve(t.Context(), unique("lasting"))
		}
	}
	part("restore without the service", func(t *testing.T) {
		// Windows lets only the system account tell the DNS client about the group policy, so an
		// administrator needs another way.
		remove := addRule(t, groupRules, ".corp.example", "192.0.2.53")
		defer remove()
		w.policy(func(p *deviceproto.Policy) { p.FailMode = deviceproto.FailClosed })
		lasting(t, groupRules, true)
		w.must("", "sc.exe", "stop", service)
		waitService(t, svc.Stopped, 0)
		if servers, _ := ruleIn(t, groupRules); servers == "" {
			t.Error("stopping the service opened a closed group")
		}
		w.must("", installed, "restore")
		for _, place := range []string{localRules, groupRules} {
			if servers, _ := ruleIn(t, place); servers != "" {
				t.Errorf("the rule is still in %s", place)
			}
		}
		if k, err := registry.OpenKey(registry.LOCAL_MACHINE, groupRules+`\`+otherKey, registry.QUERY_VALUE); err != nil {
			t.Errorf("the rule of somebody else is gone: %v", err)
		} else {
			_ = k.Close()
		}
		w.open()
		w.must("", "sc.exe", "start", service)
		waitService(t, svc.Running, 0)
		w.until(time.Minute, ipc.StateProtected)
		w.protected()
		w.policy(func(p *deviceproto.Policy) { p.FailMode = deviceproto.FailOpen })
		lasting(t, groupRules, false)
	})
	part("a foreign rule for all names", func(t *testing.T) {
		remove := addRule(t, groupRules, ".", "192.0.2.53")
		s := w.until(time.Minute, ipc.StateBypassed)
		if !strings.Contains(s.Message, "Corporate DNS") {
			t.Errorf("the message does not name the program: %q", s.Message)
		}
		if f := w.finding(platform.FindingNRPTForeignCatchall); f == nil {
			t.Error("the diagnosis does not tell")
		}
		if servers, _ := ruleIn(t, localRules); servers != "" {
			t.Error("the agent's rule stands beside the other one")
		}
		remove()
		w.until(2*time.Minute, ipc.StateProtected)
		w.protected()
	})
	part("somebody takes the rule away", func(t *testing.T) {
		if err := registry.DeleteKey(registry.LOCAL_MACHINE, localRules+`\`+ruleKey); err != nil {
			t.Fatal(err)
		}
		for end := time.Now().Add(30 * time.Second); ; time.Sleep(200 * time.Millisecond) {
			if servers, _ := ruleIn(t, localRules); servers != "" {
				break
			}
			if time.Now().After(end) {
				t.Fatal("the rule did not come back")
			}
		}
		w.protected()
	})
	part("pause as a normal user", func(*testing.T) {
		w.allowed("run", installed, "pause", "5")
		w.until(20*time.Second, ipc.StatePaused)
		w.open()
		w.allowed("run", installed, "resume")
		w.until(time.Minute, ipc.StateProtected)
		w.protected()
	})
	part("killed", func(t *testing.T) {
		_, pid, _ := serviceState(t)
		kill(t, pid)
		waitService(t, svc.Running, pid)
		w.until(time.Minute, ipc.StateProtected)
		w.protected()
	})
	part("a crash loop", func(t *testing.T) {
		// 5 crashes within 60 seconds in an open group: the agent may be what breaks the
		// network, so it gives DNS back for 5 minutes (11.9). Windows has to start it that often.
		// The part before this one may have been the first crash.
		for n := 1; ; n++ {
			_, pid, _ := serviceState(t)
			kill(t, pid)
			waitService(t, svc.Running, pid)
			if w.until(20*time.Second, ipc.StateProtected, ipc.StateBypassed).State == ipc.StateBypassed {
				break
			}
			if n == 5 {
				t.Fatal("5 crashes, and the agent still has DNS")
			}
		}
		if servers, _ := ruleIn(t, localRules); servers != "" {
			t.Error("the rule stays after 5 crashes")
		}
		w.open()
		// A clean restart is a new beginning.
		w.must("", "sc.exe", "stop", service)
		waitService(t, svc.Stopped, 0)
		w.must("", "sc.exe", "start", service)
		waitService(t, svc.Running, 0)
		w.until(time.Minute, ipc.StateProtected)
		w.protected()
	})
	part("the port is taken", func(t *testing.T) {
		w.must("", "sc.exe", "stop", service)
		waitService(t, svc.Stopped, 0)
		if servers, _ := ruleIn(t, localRules); servers != "" {
			t.Error("the rule stays while the agent of an open group does not run")
		}
		release := w.hold(stub)
		w.must("", "sc.exe", "start", service)
		waitService(t, svc.Running, 0)
		w.until(time.Minute, ipc.StateProtected)
		w.protected()
		if servers, _ := ruleIn(t, localRules); servers == "" || servers == "127.0.0.55" {
			t.Errorf("the rule names %q, where another program answers", servers)
		}
		if f := w.finding(platform.FindingPort53Busy); f == nil || f.Program == "" {
			t.Errorf("the diagnosis does not name the program: %+v", f)
		}
		release()
	})
	part("closed and strict", func(t *testing.T) {
		if foreign != "" {
			w.allowed("query", foreign, "example.com")
		}
		w.policy(func(p *deviceproto.Policy) { p.FailMode, p.Strict = deviceproto.FailClosed, true })
		lasting(t, localRules, true)
		w.protected()
		if foreign == "" {
			t.Log("not tested: the filters of strict mode, because this machine has no second address")
			return
		}
		time.Sleep(2 * time.Second)
		w.refused("query", foreign, "example.com")
		// The same file, started by a user, is not the agent (12). The running program can
		// get another name, so the helper takes its place on the disk for a moment.
		aside := installed + ".aside"
		if err := os.Rename(installed, aside); err != nil {
			t.Fatal(err)
		}
		copyFile(t, filepath.Join(other.public, "helper.exe"), installed)
		p, out := w.startAsUser(installed, "query", foreign, "example.com")
		if r := wait(t, p, out); r.code != helperFailed && r.code != helperDenied {
			t.Errorf("a user got past strict mode with the file of the agent: %d %s", r.code, r.out)
		}
		if err := errors.Join(os.Remove(installed), os.Rename(aside, installed)); err != nil {
			t.Fatal(err)
		}
	})
	part("removal with a code", func(t *testing.T) {
		w.policy(func(p *deviceproto.Policy) { p.FailMode, p.Strict, p.Protected = deviceproto.FailOpen, false, true })
		w.untilStatus(2*time.Minute, "in a protected group", func(s ipc.Status) bool { return s.Protected && s.State == ipc.StateProtected })
		if foreign != "" {
			w.allowed("query", foreign, "example.com")
		}
		if r := w.run("", w.agent, "uninstall", "--code", "AAAA-AAAA-AAAA"); r.code == 0 {
			t.Fatal("removed with a wrong code")
		}
		w.protected()
		// With the installed program, as a person does: it cannot delete itself.
		w.must("", installed, "uninstall", "--code", w.server.RemovalCode(w.server.Devices()[0].ID))
		if _, _, exists := serviceState(t); exists {
			t.Error("the service is still registered")
		}
		same(t, "after the removal", before, picture(t))
		w.open()
		for _, left := range []string{state, installed} {
			if _, err := os.Stat(left); err == nil {
				t.Errorf("%s is still there", left)
			}
		}
		// Windows deletes the rest at its next start, by name. A new installation before that
		// has a program of the same name, which has to stay.
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager`, registry.QUERY_VALUE)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = k.Close() }()
		b := make([]byte, 1<<20)
		n, _, err := k.GetValue("PendingFileRenameOperations", b)
		if err != nil && !errors.Is(err, registry.ErrNotExist) {
			t.Fatal(err)
		}
		if later := text16(b[:n]); strings.Contains(strings.ToLower(later), strings.ToLower(installed)+"\x00") {
			t.Error("Windows deletes the program of the next installation at its next start")
		}
		w.must("", w.agent, install...)
		waitService(t, svc.Running, 0)
		w.must("", w.agent, "uninstall")
		if err := os.RemoveAll(programs); err != nil { // what waits for the restart
			t.Error(err)
		}
	})
}

// msi runs the installer without a window and returns its exit code and its log.
func (w *world) msi(args ...string) (code int, log string) {
	w.t.Helper()
	file := filepath.Join(other.public, rand.Text()+".log")
	r := w.run("", "msiexec.exe", append(args, "/qn", "/norestart", "/l*v", file)...)
	return r.code, readLog(w.t, file)
}

func readLog(t *testing.T, file string) string {
	t.Helper()
	b, err := os.ReadFile(file) //nolint:gosec // G304: made by the installer
	if err != nil {
		t.Logf("no log: %v", err)
		return ""
	}
	if len(b) < 2 || b[0] != 0xff || b[1] != 0xfe {
		return string(b)
	}
	return text16(b[2:])
}

// text16 reads the characters of Windows.
func text16(b []byte) string {
	u := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		u = append(u, uint16(b[i])|uint16(b[i+1])<<8)
	}
	return string(utf16.Decode(u))
}

func TestWindowsInstaller(t *testing.T) {
	needed(t)
	pkg := os.Getenv("KUDURRU_AGENT_MSI")
	if pkg == "" {
		t.Skip("KUDURRU_AGENT_MSI is not set, so the installer package is not tested")
	}
	if _, _, exists := serviceState(t); exists {
		t.Fatal("the agent is installed already; this test is for a fresh machine")
	}
	programs := filepath.Join(folder(t, windows.FOLDERID_ProgramFiles), "Kudurru Agent")
	installed := filepath.Join(programs, "kudurru-agent.exe")
	state := filepath.Join(folder(t, windows.FOLDERID_ProgramData), "Kudurru Agent")
	w := newWorld(t, installed)
	makePerson(w)
	place := func(name, env string) string {
		p := os.Getenv(env)
		if p == "" {
			return ""
		}
		copyFile(t, p, filepath.Join(other.public, name))
		return filepath.Join(other.public, name)
	}
	first, newer := place("first.msi", "KUDURRU_AGENT_MSI"), place("newer.msi", "KUDURRU_AGENT_MSI_NEWER")
	allow := []string{}
	if isServer() {
		allow = append(allow, "ALLOW_SERVER=1")
	}
	before, secret := picture(t), link(w.server)
	t.Cleanup(func() {
		if _, _, exists := serviceState(t); exists {
			w.t = t
			w.run("", "sc.exe", "stop", service)
			w.run("", installed, "uninstall", "--package")
			w.msi("/x", first)
			w.run("", "sc.exe", "delete", service)
		}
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
	// noSecret looks into the log of the installer, which has to be about the action.
	noSecret := func(t *testing.T, log, action, secret string) {
		t.Helper()
		if !strings.Contains(log, action) {
			t.Errorf("the log does not tell about %s, so it proves nothing", action)
		}
		if strings.Contains(log, strings.TrimPrefix(secret, deviceproto.LinkPrefix)[:min(len(secret)-len(deviceproto.LinkPrefix), 20)]) {
			t.Error("the log of the installer holds a secret")
		}
	}
	// eventLog is what Windows Installer has told the event log. Every user can read that.
	eventLog := func() string {
		return w.must("", "wevtutil.exe", "qe", "Application", "/c:100", "/rd:true", "/f:text", "/q:*[System[Provider[@Name='MsiInstaller']]]")
	}

	if isServer() {
		part("a Windows Server needs a permission", func(t *testing.T) {
			if code, _ := w.msi("/i", first); code == 0 {
				t.Error("installed on a Windows Server without a question")
			}
		})
	}
	part("a state folder of a user is refused", func(t *testing.T) {
		w.allowed("mkdir", state)
		// The action fails, and Windows Installer writes about that in its log and in the
		// event log, which every user can read.
		code, log := w.msi(append([]string{"/i", first, "ENROLL_LINK=" + secret}, allow...)...)
		if code == 0 {
			t.Error("installed with a state folder that belongs to a user")
		}
		noSecret(t, log, "AgentInstall", secret)
		noSecret(t, eventLog(), "Kudurru Agent", secret)
		if _, _, exists := serviceState(t); exists {
			t.Error("the service stayed after the failed installation")
		}
		if err := os.RemoveAll(state); err != nil {
			t.Fatal(err)
		}
	})
	part("a normal user cannot install", func(t *testing.T) {
		r := w.asUser("run", "msiexec.exe", "/i", first, "/qn", "ENROLL_LINK="+secret, "ALLOW_SERVER=1")
		if _, _, exists := serviceState(t); exists || r.code == 0 {
			t.Errorf("installed by a normal user: exit %d", r.code)
		}
	})
	part("install", func(t *testing.T) {
		code, log := w.msi(append([]string{"/i", first, "ENROLL_LINK=" + secret, "HIDE_TRAY=1"}, allow...)...)
		if code != 0 {
			t.Fatalf("exit %d\n%s", code, log)
		}
		noSecret(t, log, "AgentInstall", secret)
		waitService(t, svc.Running, 0)
		// Without the quotation marks Windows would also try C:\Program.exe.
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Services\`+service, registry.QUERY_VALUE)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = k.Close() }()
		if path, _, err := k.GetStringValue("ImagePath"); err != nil || !strings.EqualFold(path, `"`+installed+`" run`) {
			t.Errorf("the service starts %s, %v", path, err)
		}
		w.until(2*time.Minute, ipc.StateProtected)
		w.protected()
		start, err := registry.OpenKey(registry.LOCAL_MACHINE, runKey, registry.QUERY_VALUE)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = start.Close() }()
		if _, _, err := start.GetStringValue("Kudurru Agent"); err == nil {
			t.Error("the icon starts although HIDE_TRAY=1")
		}
		w.refused("write", installed)
		w.refused("create", filepath.Join(programs, "version.dll"))
	})
	part("a repair with a foreign link", func(t *testing.T) {
		stranger := newServer(t)
		for _, args := range [][]string{
			{"/fa", first, "/qn", "ENROLL_LINK=" + link(stranger), "REENROLL=1"},
			{"/i", first, "/qn", "REINSTALL=ALL", "REINSTALLMODE=amus", "ENROLL_LINK=" + link(stranger), "REENROLL=1"},
			{"/i", first, "/qn", "ADDLOCAL=ALL", "ENROLL_LINK=" + link(stranger), "REENROLL=1"},
		} {
			w.asUser("run", append([]string{"msiexec.exe"}, args...)...)
		}
		// The same as an administrator, whom Windows lets repair without a question. A file that
		// comes back shows that this was a repair.
		tray := filepath.Join(programs, "kudurru-agent-tray.exe")
		if err := os.Remove(tray); err != nil {
			t.Fatal(err)
		}
		if code, log := w.msi("/fa", first, "ENROLL_LINK="+link(stranger), "REENROLL=1"); code != 0 && code != 3010 { // 3010: a restart is left
			t.Errorf("the repair failed: exit %d\n%s", code, log)
		}
		if _, err := os.Stat(tray); err != nil {
			t.Errorf("nothing was repaired: %v", err)
		}
		waitService(t, svc.Running, 0)
		w.until(2*time.Minute, ipc.StateProtected)
		w.protected()
		if n := len(stranger.Requests()); n != 0 {
			t.Errorf("the agent went to the server of the foreign link: %d requests", n)
		}
	})
	part("no other way around the code", func(t *testing.T) {
		w.policy(func(p *deviceproto.Policy) { p.Protected = true })
		w.untilStatus(2*time.Minute, "in a protected group", func(s ipc.Status) bool { return s.Protected && s.State == ipc.StateProtected })
		// Advertising would take the service away without any action. Windows makes a removal of
		// both, and that needs the code.
		for _, way := range []string{"ADVERTISE=ALL", "REMOVE=Agent"} {
			code, log := w.msi("/i", first, way)
			if code == 0 {
				t.Errorf("%s: removed without a code", way)
			}
			if !strings.Contains(log, "AgentRemove") {
				t.Errorf("%s did not run the action of a removal:\n%s", way, log)
			}
			waitService(t, svc.Running, 0)
			w.protected()
		}
		w.policy(func(p *deviceproto.Policy) { p.Protected = false })
		w.untilStatus(2*time.Minute, "in a group without protection", func(s ipc.Status) bool { return !s.Protected })
	})
	part("a normal user cannot remove", func(t *testing.T) {
		if r := w.asUser("run", "msiexec.exe", "/x", first, "/qn"); r.code == 0 {
			t.Error("removed by a normal user")
		}
		w.protected()
	})
	part("an upgrade that fails", func(t *testing.T) {
		if newer == "" {
			t.Log("not tested: KUDURRU_AGENT_MSI_NEWER is not set")
			return
		}
		// Another server without the removal code: the action refuses, when the old version is
		// gone already. Windows Installer has to bring it back.
		w.policy(func(p *deviceproto.Policy) { p.Protected = true })
		old := w.untilStatus(2*time.Minute, "in a protected group", func(s ipc.Status) bool { return s.Protected && s.State == ipc.StateProtected })
		stranger := newServer(t)
		foreign := link(stranger)
		code, log := w.msi(append([]string{"/i", newer, "ENROLL_LINK=" + foreign, "REENROLL=1"}, allow...)...)
		if code == 0 {
			t.Fatal("moved to another server without the removal code")
		}
		noSecret(t, log, "AgentInstall", foreign)
		noSecret(t, eventLog(), "Kudurru Agent", foreign)
		waitService(t, svc.Running, 0)
		if s := w.until(2*time.Minute, ipc.StateProtected); s.Version != old.Version {
			t.Errorf("version %s after the failure, before it %s", s.Version, old.Version)
		}
		w.protected()
		if n := len(stranger.Requests()); n != 0 {
			t.Errorf("the agent went to the other server: %d requests", n)
		}
		// Windows still starts it again after a crash.
		_, pid, _ := serviceState(t)
		kill(t, pid)
		waitService(t, svc.Running, pid)
		w.until(time.Minute, ipc.StateProtected)
		w.protected()
		w.policy(func(p *deviceproto.Policy) { p.Protected = false })
		w.untilStatus(2*time.Minute, "in a group without protection", func(s ipc.Status) bool { return !s.Protected })
	})
	part("upgrade", func(t *testing.T) {
		if newer == "" {
			t.Log("not tested: KUDURRU_AGENT_MSI_NEWER is not set")
			return
		}
		devices := len(w.server.Devices())
		old, err := w.status()
		if err != nil {
			t.Fatal(err)
		}
		if code, log := w.msi(append([]string{"/i", newer}, allow...)...); code != 0 {
			t.Fatalf("exit %d\n%s", code, log)
		}
		waitService(t, svc.Running, 0)
		if s := w.until(2*time.Minute, ipc.StateProtected); s.Version == old.Version {
			t.Errorf("still version %s", s.Version)
		}
		w.protected()
		if n := len(w.server.Devices()); n != devices {
			t.Errorf("%d devices, before the upgrade %d", n, devices)
		}
	})
	part("removal with a code", func(t *testing.T) {
		present := first
		if newer != "" {
			present = newer
		}
		w.policy(func(p *deviceproto.Policy) { p.Protected = true })
		w.untilStatus(2*time.Minute, "in a protected group", func(s ipc.Status) bool { return s.Protected })
		if code, _ := w.msi("/x", present); code == 0 {
			t.Fatal("removed without a code")
		}
		waitService(t, svc.Running, 0)
		w.protected()
		// A code with a mistake says almost as much as the right one, and this action fails.
		const wrong = "ZZZZ-YYYY-XXXX"
		code, log := w.msi("/x", present, "REMOVAL_CODE="+wrong)
		if code == 0 {
			t.Fatal("removed with a wrong code")
		}
		for _, l := range []string{log, eventLog()} {
			if strings.Contains(l, wrong) {
				t.Error("a log of Windows holds the removal code of an attempt that failed")
			}
		}
		if !strings.Contains(log, "AgentRemove") {
			t.Error("the log does not tell about the removal, so it proves nothing")
		}
		waitService(t, svc.Running, 0)
		w.protected()
		secret := w.server.RemovalCode(w.server.Devices()[0].ID)
		if code, log = w.msi("/x", present, "REMOVAL_CODE="+secret); code != 0 {
			t.Fatalf("exit %d\n%s", code, log)
		}
		if strings.Contains(log, secret) {
			t.Error("the log of the installer holds the removal code")
		}
		if _, _, exists := serviceState(t); exists {
			t.Error("the service is still registered")
		}
		same(t, "after the removal", before, picture(t))
		w.open()
		for _, left := range []string{state, programs} {
			if _, err := os.Stat(left); err == nil {
				t.Errorf("%s is still there", left)
			}
		}
	})
	part("the command leaves the package alone", func(t *testing.T) {
		if code, log := w.msi(append([]string{"/i", first}, allow...)...); code != 0 {
			t.Fatalf("exit %d\n%s", code, log)
		}
		if r := w.run("", installed, "uninstall"); r.code != 0 || !strings.Contains(r.out, "msiexec /x {") {
			t.Errorf("exit %d\n%s", r.code, r.out)
		}
		if _, _, exists := serviceState(t); !exists {
			t.Error("the service of the package is gone")
		}
		if code, log := w.msi("/x", first); code != 0 {
			t.Errorf("exit %d\n%s", code, log)
		}
		if _, err := os.Stat(programs); err == nil {
			t.Error("the program is still there")
		}
	})
}
