package oslinux_test

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/miekg/dns"
	"golang.org/x/sys/unix"

	"github.com/robertherbaugh/kudurru/ee/agent/agenttest"
	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/packaging/linux"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// The system test runs the real program on a real Linux that nobody needs any more
// afterwards (dev-docs/device-agent.md 16.1 and 16.2): hack/agent-linux-e2e.sh starts it in
// containers, and with systemd as process 1 in a virtual machine. Another network namespace
// is the outside: two networks with a router, a DNS server and the way to the kudurru server
// each.
//
//	KUDURRU_AGENT_SYSTEM_TESTS=1   allows it to change the machine
//	KUDURRU_AGENT_PROGRAM          the program
//	KUDURRU_AGENT_MODE             resolved, file or mount
//
// "mount" is /etc/resolv.conf as Docker makes it: a file that is mounted there, which can be
// written but not replaced.

const (
	outside  = "kdr-outside"
	state    = "/var/lib/kudurru-agent"
	program  = "/opt/kudurru-agent/bin/kudurru-agent"
	script   = "/usr/lib/kudurru-agent/restore-dns.sh"
	unit     = "kudurru-agent.service"
	resolv   = "/etc/resolv.conf"
	netReply = "203.0.113.50" // every name in the DNS of the networks
	vpnReply = "203.0.113.77" // and in that of the VPN
	nobody   = 65534
)

// linkAt is one of the two networks.
type linkAt struct{ link, peer, laptop, router, server string }

var (
	home = linkAt{"kdr-home", "kdr-home-r", "192.168.50.2", "192.168.50.1", "192.168.50.10"}
	cafe = linkAt{"kdr-cafe", "kdr-cafe-r", "192.168.60.2", "192.168.60.1", "192.168.60.10"}
	work = linkAt{"kdr-vpn", "kdr-vpn-r", "10.99.0.2", "10.99.0.1", ""}
)

type machine struct {
	t       *testing.T // of the present step
	whole   *testing.T
	mode    string
	systemd bool
	server  *agenttest.Server
	names   map[linkAt]*nameserver
	service *supervisor // without systemd
	first   string      // the program outside its place
}

func (m *machine) run(stdin, name string, args ...string) (out string, code int) {
	m.t.Helper()
	ctx, cancel := context.WithTimeout(m.t.Context(), 3*time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, name, args...) //nolint:gosec // G204: programs of this test
	c.Stdin = strings.NewReader(stdin)
	var b bytes.Buffer
	c.Stdout, c.Stderr = &b, &b
	err := c.Run()
	if e := (*exec.ExitError)(nil); err != nil && !errors.As(err, &e) {
		m.t.Fatalf("%s: %v", name, err)
	}
	return b.String(), c.ProcessState.ExitCode()
}

func (m *machine) must(stdin, name string, args ...string) string {
	m.t.Helper()
	out, code := m.run(stdin, name, args...)
	if code != 0 {
		m.t.Fatalf("%s %s: exit %d\n%s", name, strings.Join(args, " "), code, out)
	}
	return out
}

func (m *machine) sh(line string) string { m.t.Helper(); return m.must("", "/bin/sh", "-ec", line) }

func (m *machine) check(err error) {
	m.t.Helper()
	if err != nil {
		m.t.Fatal(err)
	}
}

// there calls f in the network outside. A socket that f opens stays there.
func there(t *testing.T, f func() error) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread() // and never unlocked: the thread ends with the goroutine
		ns, err := os.Open("/run/netns/" + outside)
		if err == nil {
			err = unix.Setns(int(ns.Fd()), unix.CLONE_NEWNET) //nolint:gosec // G115: a file descriptor
		}
		if err == nil {
			err = f()
		}
		done <- err
	}()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// nameserver is the DNS server of a network. It knows every name.
type nameserver struct {
	reply string
	mu    sync.Mutex
	names map[string]string // name to address, instead of reply
	asked []string
}

func (n *nameserver) ServeDNS(w dns.ResponseWriter, q *dns.Msg) {
	r := new(dns.Msg)
	r.SetReply(q)
	name := strings.ToLower(q.Question[0].Name)
	n.mu.Lock()
	n.asked = append(n.asked, name)
	addr := n.names[name]
	if addr == "" {
		addr = n.reply
	}
	n.mu.Unlock()
	if q.Question[0].Qtype == dns.TypeA {
		r.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET}, A: net.ParseIP(addr)}}
	}
	_ = w.WriteMsg(r)
}

func (n *nameserver) saw(name string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Contains(n.asked, dns.Fqdn(name))
}

func (n *nameserver) start(t *testing.T, at string) {
	there(t, func() error {
		pc, err := net.ListenPacket("udp", at+":53")
		if err != nil {
			return err
		}
		l, err := net.Listen("tcp", at+":53")
		if err != nil {
			return err
		}
		for _, s := range []*dns.Server{{PacketConn: pc, Handler: n}, {Listener: l, Handler: n}} {
			go func() { _ = s.ActivateAndServe() }()
			t.Cleanup(func() { _ = s.Shutdown() })
		}
		return nil
	})
}

const serverName = "dns.home.example"

// connect makes the networks. The first one is on, the second one off.
func (m *machine) connect() {
	m.t.Helper()
	m.sh("ip netns del " + outside + " 2>/dev/null || true; ip netns add " + outside + "; ip -n " + outside + " link set lo up")
	m.names = map[linkAt]*nameserver{}
	for _, n := range []linkAt{home, cafe, work} {
		m.sh(fmt.Sprintf(`ip link add %[1]s type veth peer name %[2]s netns %[6]s
ip addr add %[3]s/24 dev %[1]s
ip -n %[6]s addr add %[4]s/24 dev %[2]s
ip -n %[6]s link set %[2]s up`, n.link, n.peer, n.laptop, n.router, "", outside))
		s := &nameserver{reply: netReply}
		if n.server != "" {
			m.sh("ip -n " + outside + " addr add " + n.server + "/24 dev " + n.peer)
			s.names = map[string]string{serverName + ".": n.server}
		} else {
			s.reply = vpnReply
		}
		s.start(m.t, n.router)
		m.names[n] = s
	}
	m.t.Cleanup(func() {
		_ = exec.CommandContext(context.Background(), "ip", "netns", "del", outside).Run()
	})
	m.server = agenttest.New("https://" + serverName + ":8443/dns-query")
	m.server.SetIntervals(60, 60)
	there(m.t, func() error {
		l, err := net.Listen("tcp", ":8443") //nolint:gosec // G102: in the network of the test
		if err == nil {
			m.t.Cleanup(m.server.Serve(l))
		}
		return err
	})
	m.join(home)
}

// join is what a network manager does when the laptop comes into a network.
func (m *machine) join(n linkAt) {
	m.t.Helper()
	m.sh(fmt.Sprintf("ip link set %[1]s up; ip route replace default via %[2]s dev %[1]s metric 50", n.link, n.router))
	if m.mode == "resolved" {
		// A network may ask for more names than it should.
		m.sh(fmt.Sprintf("resolvectl dns %[1]s %[2]s; resolvectl domain %[1]s home.example '~org'; resolvectl default-route %[1]s true", n.link, n.router))
		return
	}
	text := "# Generated by NetworkManager\nsearch home.example\nnameserver " + n.router + "\n"
	if m.mode == "mount" {
		m.check(os.WriteFile(resolv, []byte(text), 0o644)) //nolint:gosec // G306: everybody reads it
		return
	}
	m.check(os.WriteFile(resolv+".new", []byte(text), 0o644)) //nolint:gosec // G306: everybody reads it
	m.check(os.Rename(resolv+".new", resolv))
}

func (m *machine) part(n linkAt) {
	m.t.Helper()
	if m.mode == "resolved" {
		m.sh("resolvectl revert " + n.link)
	}
	m.sh("ip link set " + n.link + " down")
}

// picture is everything that the agent may change, as text.
func (m *machine) picture() string {
	m.t.Helper()
	var b strings.Builder
	info, err := os.Lstat(resolv)
	m.check(err)
	fmt.Fprintf(&b, "%s %v\n", resolv, info.Mode())
	if to, err := os.Readlink(resolv); err == nil {
		b.WriteString("-> " + to + "\n")
	}
	text, err := os.ReadFile(resolv)
	m.check(err)
	b.Write(text)
	left, _ := filepath.Glob(resolv + "*")
	fmt.Fprintf(&b, "files %v\n", left)
	b.WriteString(m.sh("ip -br link | sed 's/@.*//' | awk '{print $1}' | sort; nft list ruleset"))
	if m.mode == "resolved" {
		b.WriteString(m.sh("resolvectl dns; resolvectl domain; resolvectl default-route"))
	}
	return b.String()
}

func (m *machine) same(when, before string) {
	m.t.Helper()
	var after string
	for range 20 { // systemd-resolved hears of links a moment later
		if after = m.picture(); after == before {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	m.t.Fatalf("%s the DNS settings differ.\nbefore:\n%s\nafter:\n%s", when, before, after)
}

var names atomic.Int64

func unique(what string) string {
	return fmt.Sprintf("%s-%d-%d.example.com", what, os.Getpid(), names.Add(1))
}

// ask resolves a name as every program does that uses the C library.
func (m *machine) ask(name string, limit time.Duration) string {
	m.t.Helper()
	out, code := m.run("", "timeout", strconv.FormatFloat(limit.Seconds(), 'f', 3, 64), "getent", "ahostsv4", name)
	if code != 0 {
		return ""
	}
	addr, _, _ := strings.Cut(out, " ")
	return addr
}

// through checks who answers new names of the system, below example.com and these domains.
func (m *machine) through(want string, domains ...string) {
	m.t.Helper()
	for _, domain := range append(domains, "example.com") {
		m.below(want, domain)
	}
}

// below checks who answers new names below one domain.
func (m *machine) below(want, domain string) {
	m.t.Helper()
	var got, name string
	for range 20 {
		name = strings.TrimSuffix(unique("ask"), "example.com") + domain
		if got = m.ask(name, 5*time.Second); got == want {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if got != want {
		m.t.Fatalf("%s has the address %q, not %s\n%s\n%s", name, got, want, m.picture(), m.log())
	}
	if want == agenttest.Answer {
		if !m.server.Saw(name) {
			m.t.Errorf("the server did not see %s", name)
		}
		for n, s := range m.names {
			if s.saw(name) {
				m.t.Errorf("the DNS server of %s saw %s", n.link, name)
			}
		}
	}
}

func (m *machine) log() string {
	if m.systemd {
		out, _ := m.run("", "journalctl", "-u", unit, "-n", "40", "--no-pager", "-o", "cat")
		return out
	}
	return m.service.tail()
}

func (m *machine) status() (ipc.Status, error) {
	ctx, cancel := context.WithTimeout(m.t.Context(), 5*time.Second)
	defer cancel()
	c, err := ipc.Dial(ctx, false)
	if err != nil {
		return ipc.Status{}, err
	}
	a, err := ipc.Do(ctx, c, ipc.Request{Op: ipc.OpStatus})
	if err != nil || a.Status == nil {
		return ipc.Status{}, errors.Join(errors.New("no status"), err)
	}
	return *a.Status, nil
}

func (m *machine) until(limit time.Duration, want ipc.State) {
	m.t.Helper()
	var s ipc.Status
	var err error
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if s, err = m.status(); err == nil && s.State == want {
			return
		}
	}
	m.t.Fatalf("not %s after %s: %+v, %v\n%s", want, limit, s, err, m.log())
}

func (m *machine) policy(f func(*deviceproto.Policy)) {
	m.t.Helper()
	m.server.SetPolicy(func(p *deviceproto.Policy, _ *deviceproto.Logging) { f(p) })
	m.ask(unique("policy"), 5*time.Second) // the answer names the new settings
}

func (m *machine) eventually(what string, f func() bool) {
	m.t.Helper()
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if f() {
			return
		}
		m.ask(unique("wait"), time.Second)
	}
	m.t.Fatalf("never: %s\n%s\n%s", what, m.picture(), m.log())
}

func (m *machine) finding(code string) *platform.Finding {
	m.t.Helper()
	out, _ := m.run("", program, "doctor", "--json")
	var answer struct {
		Findings []platform.Finding `json:"findings"`
		Result   string             `json:"result"`
		Fix      string             `json:"fix"`
	}
	if i := strings.IndexByte(out, '{'); i < 0 || json.Unmarshal([]byte(out[i:]), &answer) != nil {
		m.t.Fatalf("doctor says %q", out)
	}
	for _, f := range answer.Findings {
		if f.Code == code {
			return &f
		}
	}
	return nil
}

func exists(path string) bool { _, err := os.Lstat(path); return err == nil }

// supervisor does what systemd does with the unit, where systemd is not process 1.
type supervisor struct {
	t     *testing.T
	pause atomic.Int64 // between an end and the next start
	mu    sync.Mutex
	cmd   *exec.Cmd
	off   bool
	log   bytes.Buffer
	ended chan struct{}
}

func (s *supervisor) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.log.Write(p)
}

func (s *supervisor) tail() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.log.Bytes()
	return string(b[max(0, len(b)-6000):])
}

func (s *supervisor) start() {
	s.off, s.ended = false, make(chan struct{})
	s.pause.Store(int64(time.Second))
	go func() {
		defer close(s.ended)
		for {
			s.mu.Lock()
			if s.off {
				s.mu.Unlock()
				return
			}
			c := exec.CommandContext(context.Background(), program, "run")
			c.Env, c.Stdout, c.Stderr = []string{}, s, s
			err := c.Start()
			s.cmd = c
			s.mu.Unlock()
			if err == nil {
				err = c.Wait()
			}
			_, _ = fmt.Fprintf(s, "ended: %v\n", err)
			out, _ := exec.CommandContext(context.Background(), script).CombinedOutput()
			_, _ = s.Write(out)
			time.Sleep(time.Duration(s.pause.Load()))
		}
	}()
}

func (s *supervisor) pid() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cmd == nil || s.cmd.Process == nil {
		return 0
	}
	return s.cmd.Process.Pid
}

func (s *supervisor) disable() { s.mu.Lock(); s.off = true; s.mu.Unlock() }

func (s *supervisor) stop() {
	s.disable()
	_ = syscall.Kill(s.pid(), syscall.SIGTERM)
	<-s.ended
}

func (m *machine) pid() int {
	m.t.Helper()
	if !m.systemd {
		return m.service.pid()
	}
	n, _ := strconv.Atoi(strings.TrimSpace(m.must("", "systemctl", "show", "-p", "MainPID", "--value", unit)))
	return n
}

// slow makes the time between a crash and the next start long enough to look.
func (m *machine) slow(pause time.Duration) {
	m.t.Helper()
	if !m.systemd {
		m.service.pause.Store(int64(pause))
		return
	}
	dir := "/run/systemd/system/" + unit + ".d"
	m.check(os.MkdirAll(dir, 0o755))                                                                                         //nolint:gosec // G301: of systemd
	m.check(os.WriteFile(dir+"/slow.conf", []byte("[Service]\nRestartSec="+strconv.Itoa(int(pause.Seconds()))+"\n"), 0o644)) //nolint:gosec // G306: of systemd
	m.must("", "systemctl", "daemon-reload")
}

// kill ends the agent as a crash does and returns when nothing of it is left.
func (m *machine) kill() (old int) {
	m.t.Helper()
	old = m.pid()
	if old == 0 {
		m.t.Fatal("the agent does not run")
	}
	m.check(syscall.Kill(old, syscall.SIGKILL))
	for syscall.Kill(old, 0) == nil {
		time.Sleep(time.Millisecond)
	}
	return old
}

// asNobody runs a program with the rights of a user without any.
func (m *machine) asNobody(name string, args ...string) (string, int) {
	m.t.Helper()
	id := strconv.Itoa(nobody)
	return m.run("", "setpriv", append([]string{"--reuid=" + id, "--regid=" + id, "--clear-groups", name}, args...)...)
}

func (m *machine) prepare() {
	m.t.Helper()
	m.first = os.Getenv("KUDURRU_AGENT_PROGRAM")
	m.mode = os.Getenv("KUDURRU_AGENT_MODE")
	_, err := os.Stat("/run/systemd/system")
	m.systemd = err == nil
	if m.first == "" || !slices.Contains([]string{"resolved", "file", "mount"}, m.mode) {
		m.t.Fatal("KUDURRU_AGENT_PROGRAM and KUDURRU_AGENT_MODE are not set")
	}
	if exists(program) || exists(state) {
		m.t.Fatal("the agent is installed already; this test is for a fresh machine")
	}
	if m.mode != "resolved" {
		if m.systemd {
			m.sh("systemctl disable --now systemd-resolved; systemctl mask --runtime systemd-resolved")
		}
		if m.mode == "file" {
			m.check(errors.Join(os.Remove(resolv), os.WriteFile(resolv, nil, 0o644))) //nolint:gosec // G306: everybody reads it
		}
	}
}

func (m *machine) install() {
	m.t.Helper()
	if m.systemd {
		m.must("", m.first, "install")
		return
	}
	out, code := m.run("", m.first, "install")
	if code == 0 || !strings.Contains(out, "systemd does not run here") || !exists(program) {
		m.t.Fatalf("exit %d: %s", code, out)
	}
	m.check(os.MkdirAll(filepath.Dir(script), 0o755))           //nolint:gosec // G301: of the system
	m.check(os.WriteFile(script, []byte(linux.Restore), 0o755)) //nolint:gosec // G306: a program
	m.service = &supervisor{t: m.t}
	m.service.start()
	m.whole.Cleanup(m.service.stop)
}

func TestLinux(t *testing.T) {
	if os.Getenv("KUDURRU_AGENT_SYSTEM_TESTS") != "1" {
		t.Skip("KUDURRU_AGENT_SYSTEM_TESTS=1 is not set; this test changes the machine")
	}
	if os.Geteuid() != 0 {
		t.Fatal("the system test needs root")
	}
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
	m.prepare()
	m.connect()
	t.Logf("mode %s, systemd %v", m.mode, m.systemd)
	m.through(netReply)
	before := m.picture()

	step("a folder that others can write", func() {
		m.check(os.MkdirAll("/opt", 0o755)) //nolint:gosec // G301: of the system
		m.check(os.Chmod("/opt", 0o777))    //nolint:gosec // G302: the mistake that the agent has to see
		if out, code := m.run("", m.first, "install"); code == 0 || exists("/opt/kudurru-agent") {
			m.t.Errorf("installed: %s", out)
		}
		m.check(os.Chmod("/opt", 0o755)) //nolint:gosec // G302: as usual
	})
	step("a state folder that is a link", func() {
		m.check(errors.Join(os.Mkdir("/tmp/elsewhere", 0o700), os.Symlink("/tmp/elsewhere", state)))
		if out, code := m.run("", m.first, "install"); code == 0 || !strings.Contains(out, "is a link") {
			m.t.Errorf("exit %d: %s", code, out)
		}
		if left, _ := os.ReadDir("/tmp/elsewhere"); len(left) > 0 {
			m.t.Errorf("wrote %v", left)
		}
		m.check(errors.Join(os.Remove(state), os.Remove("/tmp/elsewhere")))
	})
	step("installation", func() {
		m.install()
		m.until(30*time.Second, ipc.StateUnenrolled)
		m.same("after the installation", before)
		m.through(netReply)
	})
	step("a policy that is a link", func() {
		m.check(os.MkdirAll("/etc/kudurru-agent", 0o755))                                             //nolint:gosec // G301: of the system
		m.check(os.WriteFile("/tmp/policy.json", []byte(`{"EnrollmentLink":"`+m.link()+`"}`), 0o600)) //nolint:gosec // G303: a folder where others can write is the point
		m.check(os.Symlink("/tmp/policy.json", "/etc/kudurru-agent/managed.json"))
		m.eventually("the diagnosis tells", func() bool { return m.finding(platform.FindingPolicyRefused) != nil })
		if len(m.server.Devices()) > 0 {
			m.t.Error("enrolled with it")
		}
		m.check(errors.Join(os.Remove("/etc/kudurru-agent/managed.json"), os.Remove("/tmp/policy.json")))
	})
	step("enrollment without a trace of the link", func() {
		link := m.link()
		secret := link[strings.Index(link, "#")+1:]
		stop, seen := make(chan struct{}), make(chan string, 1)
		go func() {
			found := ""
			for {
				select {
				case <-stop:
					seen <- found
					return
				default:
				}
				lines, _ := filepath.Glob("/proc/[0-9]*/cmdline")
				for _, p := range lines {
					if b, _ := os.ReadFile(p); bytes.Contains(b, []byte(secret[:20])) { //nolint:gosec // G304: of a process
						found = p + " " + string(b[:min(len(b), 60)])
					}
				}
			}
		}()
		m.check(os.WriteFile("/etc/sudoers.d/kdr-test", []byte("Defaults logfile=/var/log/kdr-sudo.log, log_input, iolog_dir=/tmp/kdr-io\n"), 0o440)) //nolint:gosec // G306: sudo wants this mode
		m.must(link, "sudo", program, "enroll", "--yes", "-")
		close(stop)
		if at := <-seen; at != "" {
			m.t.Errorf("the link is in %s", at)
		}
		b, err := os.ReadFile("/var/log/kdr-sudo.log")
		if err != nil || !bytes.Contains(b, []byte("enroll")) {
			m.t.Errorf("sudo wrote no log: %q %v", b, err)
		}
		if bytes.Contains(b, []byte(secret[:20])) {
			m.t.Error("the link is in the log of sudo")
		}
		m.check(errors.Join(os.Remove("/etc/sudoers.d/kdr-test"), os.RemoveAll("/tmp/kdr-io")))
		m.until(30*time.Second, ipc.StateProtected)
		if strings.Contains(m.log(), secret[:20]) {
			m.t.Error("the link is in the log of the agent")
		}
	})
	step("protection", func() {
		// The network claimed org, and more than that nobody can claim.
		m.through(agenttest.Answer, "org")
		if m.mode == "resolved" {
			if out := m.sh("resolvectl query --cache=no " + unique("direct")); !strings.Contains(out, agenttest.Answer) {
				m.t.Errorf("systemd-resolved says %s", out)
			}
		}
	})
	step("rights of another user", func() {
		if out, code := m.asNobody(program, "status"); code != 0 {
			m.t.Errorf("status: exit %d: %s", code, out)
		}
		for _, args := range [][]string{{"uninstall"}, {"restore"}, {"doctor", "--trace", "1m"}} {
			if out, code := m.asNobody(program, args...); code == 0 {
				m.t.Errorf("%v: %s", args, out)
			}
		}
		for _, path := range []string{state, "/run/kudurru-agent/admin.sock"} {
			if _, code := m.asNobody("test", "-w", path); code == 0 {
				m.t.Errorf("%s can be written", path)
			}
		}
		if _, code := m.asNobody("ls", state); code == 0 {
			m.t.Error("the state can be read")
		}
	})
	step("killed in an open group", func() {
		m.slow(6 * time.Second)
		for range 2 {
			old := m.kill()
			at := time.Now()
			name, got := unique("killed"), ""
			for got == "" && time.Since(at) < 3*time.Second {
				got = m.ask(name, time.Second)
			}
			m.t.Logf("the network's DNS answered %s after the kill", time.Since(at).Round(time.Millisecond))
			if got != netReply || m.pid() != 0 && m.pid() != old {
				m.t.Fatalf("got %q\n%s", got, m.picture())
			}
			m.until(30*time.Second, ipc.StateProtected)
			m.through(agenttest.Answer, "org")
		}
		m.slow(time.Second)
	})
	step("another network", func() {
		m.join(cafe)
		m.part(home)
		m.until(time.Minute, ipc.StateProtected)
		m.through(agenttest.Answer, "org")
		if !m.names[cafe].saw(serverName) {
			m.t.Error("nobody asked the new network for the server")
		}
		m.join(home)
		m.part(cafe)
		m.until(time.Minute, ipc.StateProtected)
		m.through(agenttest.Answer)
	})
	if m.mode == "resolved" {
		step("a VPN with names of its own", func() {
			m.policy(func(p *deviceproto.Policy) { p.InternalDomains = []string{"corp.example"} })
			m.sh(fmt.Sprintf("ip link set %[1]s up; resolvectl dns %[1]s %[2]s", work.link, work.router))
			time.Sleep(2 * time.Second) // until then the agent has looked at the link and has seen no domain
			m.sh("resolvectl domain " + work.link + " '~corp.example' '~.'")
			// It asks for every name and keeps only those of the policy. Until the agent has seen
			// that, systemd-resolved asks both.
			at := time.Now()
			m.eventually("the VPN has its own names and no others", func() bool {
				has := strings.Fields(m.sh("resolvectl domain " + work.link))
				return slices.Contains(has, "~corp.example") && !slices.Contains(has, "~.")
			})
			if d := time.Since(at); d > 8*time.Second {
				m.t.Errorf("the VPN had every name for %s", d)
			}
			m.below(vpnReply, "corp.example")
			m.through(agenttest.Answer, "org")
			m.policy(func(p *deviceproto.Policy) { p.InternalDomains = nil })
			m.sh("resolvectl revert " + work.link + "; ip link set " + work.link + " down")
			m.through(agenttest.Answer)
		})
	}
	step("somebody changes the settings", func() {
		if m.mode == "resolved" {
			m.sh("ip link del kudurru0")
			m.eventually("the link is back", func() bool { return exists("/sys/class/net/kudurru0") })
			m.sh("resolvectl dns kudurru0 " + home.router)
			m.eventually("the servers are ours again", func() bool { return !strings.Contains(m.sh("resolvectl dns kudurru0"), home.router) })
			if m.systemd {
				m.sh("systemctl restart systemd-resolved")
				m.sh(fmt.Sprintf("resolvectl dns %[1]s %[2]s; resolvectl domain %[1]s home.example '~org'", home.link, home.router))
			}
		} else {
			m.check(os.WriteFile(resolv, []byte("nameserver "+home.router+"\n"), 0o644)) //nolint:gosec // G306: everybody reads it
		}
		m.through(agenttest.Answer, "org")
	})
	direct := func() error {
		q := new(dns.Msg)
		q.SetQuestion(dns.Fqdn(unique("direct")), dns.TypeA)
		for _, proto := range []string{"udp", "tcp"} {
			c := dns.Client{Net: proto, Timeout: 2 * time.Second}
			if _, _, err := c.Exchange(q, home.router+":53"); err != nil {
				return err
			}
		}
		return nil
	}
	step("strict mode", func() {
		m.check(direct())
		m.policy(func(p *deviceproto.Policy) { p.Strict = true })
		m.eventually("other servers are out of reach", func() bool { return direct() != nil })
		m.through(agenttest.Answer, "org")
		m.sh("nft delete table inet kudurru_agent")
		m.eventually("the filter is back", func() bool { return direct() != nil })
		// The agent itself has to reach the DNS of a new network.
		m.join(cafe)
		m.part(home)
		m.until(time.Minute, ipc.StateProtected)
		m.through(agenttest.Answer)
		m.join(home)
		m.part(cafe)
		m.until(time.Minute, ipc.StateProtected)
		m.policy(func(p *deviceproto.Policy) { p.Strict = false })
		m.eventually("other servers are back", func() bool { return direct() == nil })
		if out := m.sh("nft list ruleset"); strings.Contains(out, "kudurru") {
			m.t.Errorf("left %s", out)
		}
	})
	step("killed in a closed group", func() {
		m.policy(func(p *deviceproto.Policy) { p.FailMode = deviceproto.FailClosed })
		m.eventually("the steering lasts", func() bool { return exists(state + "/sticky") })
		m.through(agenttest.Answer)
		// The kernel of a container host may have no driver "dummy", so that the link goes with
		// the process. The agent says so, and a machine with systemd shows the usual case.
		opens := m.finding(platform.FindingOpensInCrash) != nil
		if opens && (m.mode != "resolved" || m.systemd) {
			m.t.Error("the diagnosis says that a crash opens the group")
		}
		m.slow(6 * time.Second)
		m.kill()
		for range 3 {
			name := unique("closed")
			if got := m.ask(name, time.Second); !opens && (got != "" || m.names[home].saw(name)) {
				m.t.Fatalf("the name went out: %q\n%s", got, m.picture())
			}
			time.Sleep(300 * time.Millisecond)
		}
		if opens {
			m.t.Log("not tested here: the kernel has no driver \"dummy\", and the agent reports that")
		}
		m.until(30*time.Second, ipc.StateProtected)
		m.through(agenttest.Answer, "org")
		m.slow(time.Second)

		// The settings stay while the service is stopped, and then nobody can read any more what
		// they were before.
		if m.systemd {
			m.must("", "systemctl", "stop", unit)
		} else {
			m.service.stop()
		}
		m.sh("truncate -s 60 " + state + "/journal.json")
		if m.systemd {
			m.must("", "systemctl", "start", unit)
		} else {
			m.service.start()
		}
		m.until(30*time.Second, ipc.StateProtected)
		m.through(agenttest.Answer, "org")
		if !exists(state + "/journal.damaged.json") {
			m.t.Error("the damaged journal is gone")
		}
		m.join(home) // the domains of other links are lost with it
		m.through(agenttest.Answer, "org")

		m.policy(func(p *deviceproto.Policy) { p.FailMode = deviceproto.FailOpen })
		m.eventually("the steering does not last", func() bool { return !exists(state + "/sticky") })
		m.through(agenttest.Answer)
	})
	if m.systemd {
		m.underSystemd(step)
	}
	step("somebody deletes the state of a closed group", func() {
		m.policy(func(p *deviceproto.Policy) { p.FailMode = deviceproto.FailClosed })
		m.eventually("the steering lasts", func() bool { return exists(state + "/sticky") })
		m.slow(4 * time.Second)
		m.kill()
		m.sh("rm -rf " + state + "/*")
		m.until(30*time.Second, ipc.StateUnenrolled)
		m.through(netReply)
		if exists("/sys/class/net/kudurru0") {
			m.t.Error("the link of the agent is left")
		}
		m.join(home) // what a network manager set before is lost with the state
	})
	step("removal", func() {
		if m.service != nil {
			m.service.disable()
		}
		m.must("", program, "uninstall")
		m.same("after the removal", before)
		m.through(netReply)
		for _, path := range []string{state, "/opt/kudurru-agent", "/etc/systemd/system/" + unit, "/etc/udev/rules.d/80-kudurru-agent.rules", "/etc/systemd/network/00-kudurru-agent.network"} {
			if exists(path) {
				m.t.Errorf("%s is left", path)
			}
		}
	})
}

func (m *machine) link() string {
	return m.server.Link(m.server.Token(agenttest.TokenOptions{MaxUses: 100}))
}

// underSystemd is what only a machine with systemd as process 1 shows.
func (m *machine) underSystemd(step func(string, func())) {
	step("the unit", func() {
		if out := m.sh("systemd-analyze verify /etc/systemd/system/" + unit + " 2>&1"); strings.Contains(out, "kudurru") {
			m.t.Errorf("systemd says %s", out)
		}
		m.t.Log(strings.TrimSpace(m.sh("systemd-analyze security --no-pager " + unit + " | tail -1")))
		for key, want := range map[string]string{"NoNewPrivs": "1", "CapBnd": fmt.Sprintf("%016x", 1<<unix.CAP_NET_ADMIN|1<<unix.CAP_NET_BIND_SERVICE), "Seccomp": "2"} {
			if out := m.sh(fmt.Sprintf("awk '$1 == \"%s:\" {print $2}' /proc/%d/status", key, m.pid())); strings.TrimSpace(out) != want {
				m.t.Errorf("%s is %s", key, out)
			}
		}
		for _, path := range []string{"/usr/bin", "/var/lib", "/root", "/home", "/boot"} {
			if _, code := m.run("", "nsenter", "-t", strconv.Itoa(m.pid()), "-m", "test", "-w", path); code == 0 {
				m.t.Errorf("the service can write %s", path)
			}
		}
	})
	step("the watchdog", func() {
		old := m.pid()
		m.check(syscall.Kill(old, syscall.SIGSTOP)) // it hangs, as after a deadlock
		at := time.Now()
		for m.pid() == old || m.pid() == 0 {
			if time.Since(at) > 90*time.Second {
				m.t.Fatal("systemd did not notice")
			}
			time.Sleep(time.Second)
		}
		m.t.Logf("started again after %s", time.Since(at).Round(time.Second))
		m.until(30*time.Second, ipc.StateProtected)
		m.through(agenttest.Answer)
	})
	step("a restart of the service", func() {
		m.must("", "systemctl", "restart", unit)
		m.until(30*time.Second, ipc.StateProtected)
		m.through(agenttest.Answer)
		m.must("", "systemctl", "stop", unit)
		m.through(netReply) // an open group has the network's DNS while the service is stopped
		m.must("", "systemctl", "start", unit)
		m.until(30*time.Second, ipc.StateProtected)
	})
	step("readiness does not wait for the network", func() {
		m.part(home)
		at := time.Now()
		m.must("", "systemctl", "restart", unit)
		if d := time.Since(at); d > 10*time.Second {
			m.t.Errorf("ready after %s", d)
		}
		m.join(home)
		m.until(time.Minute, ipc.StateProtected)
		m.through(agenttest.Answer)
	})
	if m.mode == "resolved" {
		step("other programs that manage links", func() {
			conf := "/etc/systemd/network/10-kdr-test.network"
			m.check(os.WriteFile(conf, []byte("[Match]\nName=kudurru*\n[Network]\nDHCP=no\n"), 0o644)) //nolint:gosec // G306: of systemd
			m.sh("networkctl reload")
			nm := strings.TrimSpace(m.sh("command -v nmcli >/dev/null && systemctl is-active systemd-udevd || true")) == "active"
			if nm {
				m.sh("systemctl start NetworkManager")
			} else {
				m.t.Log("not tested here: NetworkManager needs udev")
			}
			m.must("", "systemctl", "restart", unit)
			m.until(30*time.Second, ipc.StateProtected)
			m.through(agenttest.Answer, "org")
			if out := m.sh("networkctl list --no-legend kudurru0"); !strings.Contains(out, "unmanaged") {
				m.t.Errorf("systemd-networkd says %s", out)
			}
			if nm {
				if out := m.sh("nmcli -g GENERAL.STATE device show kudurru0"); !strings.Contains(out, "unmanaged") {
					m.t.Errorf("NetworkManager says %s", out)
				}
				m.sh("systemctl stop NetworkManager")
			}
			m.check(os.Remove(conf))
			m.sh("networkctl reload")
		})
	}
	step("restore without the service", func() {
		m.must("", program, "restore")
		m.through(netReply)
		m.must("", "systemctl", "start", unit)
		m.until(30*time.Second, ipc.StateProtected)
	})
}
