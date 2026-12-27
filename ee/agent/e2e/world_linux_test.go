package e2e

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
	"golang.org/x/sys/unix"
)

// The places of the test. The addresses are for documentation, so nothing real answers.
const (
	router     = "kdr-router" // the namespace with both routers and all their DNS servers
	serverName = "dns.home.example"
	publicIP   = "203.0.113.10" // of the router at home; port 8443 leads to the server
	cafeIP     = "203.0.113.99" // of the router of the café; the server sees it there
	upstreamIP = "203.0.113.53" // the resolver that only the server asks
	devicePort = "8443"

	viaServer  = "198.51.100.1" // every name, when the owner's server answered
	viaNetwork = "192.0.2.50"   // every name in the DNS of the networks
)

// place is a network that the laptop can be in.
type place struct{ link, peer, laptop, router, prefix string }

var (
	home = place{"kdr-home", "kdr-home-r", "192.168.50.2", "192.168.50.1", "24"}
	cafe = place{"kdr-cafe", "kdr-cafe-r", "192.168.60.2", "192.168.60.1", "24"}
	six  = place{"kdr-six", "kdr-six-r", "2001:db8:6::2", "2001:db8:6::1", "64"} // IPv6 only
)

// world is one laptop with everything around it.
type world struct {
	t     *testing.T // of the present step
	whole *testing.T
	dir   string // with the programs
	work  string
	mode  string // file or resolved
	names map[place]*nameserver
	// upstream answers the server of the owner. A name that is in it went to the server and
	// was not blocked there.
	upstream *nameserver
	token    string // of the administrator, the same on every node of a cluster
	key      string // the encryption key, the same on every node
	agent    *supervisor
	program  string // the agent outside its place
	before   string // the DNS settings before the installation
	secrets  []string
	nodes    []*node
}

func newWorld(t *testing.T) *world {
	t.Helper()
	if os.Getenv("KUDURRU_AGENT_SYSTEM_TESTS") != "1" {
		t.Skip("KUDURRU_AGENT_SYSTEM_TESTS=1 is not set; hack/agent-server-e2e.sh runs this test in a container")
	}
	w := &world{t: t, whole: t, dir: os.Getenv("KUDURRU_AGENT_E2E"), mode: os.Getenv("KUDURRU_AGENT_MODE"), work: t.TempDir(), names: map[place]*nameserver{}}
	if os.Geteuid() != 0 || !exists(filepath.Join(w.dir, "kudurru")) || !slices.Contains([]string{"file", "resolved"}, w.mode) {
		t.Fatal("this test needs root, KUDURRU_AGENT_E2E and KUDURRU_AGENT_MODE; use hack/agent-server-e2e.sh")
	}
	if exists(agentProgram) || exists(agentState) {
		t.Fatal("the agent is installed here already; this test is for a fresh machine")
	}
	w.program = filepath.Join(w.dir, "kudurru-agent")
	w.token = strings.TrimSpace(w.must("", filepath.Join(w.dir, "kudurru"), "token", "generate"))
	w.key = randomKey()
	w.secrets = []string{w.token, w.key}

	// The router forwards between its networks. The café does not reach the home network,
	// and the server sees the public address of the café's own router.
	w.sh(`sysctl -qw net.ipv6.conf.all.disable_ipv6=0 net.ipv6.conf.default.disable_ipv6=0
ip netns add ` + router)
	w.in(router, fmt.Sprintf(`ip link set lo up
sysctl -qw net.ipv4.ip_forward=1 net.ipv6.conf.all.forwarding=1
ip addr add %[1]s/32 dev lo
ip addr add %[2]s/32 dev lo
ip addr add %[3]s/32 dev lo
ip link add br-home type bridge
ip addr add %[4]s/24 dev br-home
ip link set br-home up
nft -f - <<'END'
table ip router {
  map ports { type ipv4_addr . inet_service : ipv4_addr . inet_service; }
  chain in { type nat hook prerouting priority dstnat; dnat ip to ip daddr . tcp dport map @ports; }
  chain out {
    type nat hook postrouting priority srcnat
    ip saddr 192.168.60.0/24 snat to %[2]s
    ct status dnat masquerade
  }
  chain through {
    type filter hook forward priority filter
    iifname "%[5]s" ip daddr 192.168.0.0/16 ct status dnat accept
    iifname "%[5]s" ip daddr 192.168.0.0/16 drop
  }
}
END`, publicIP, cafeIP, upstreamIP, home.router, cafe.peer))
	for _, p := range []place{home, cafe, six} {
		w.sh(fmt.Sprintf(`ip link add %[1]s type veth peer name %[2]s netns %[3]s
ip addr add %[4]s/%[5]s dev %[1]s nodad`, p.link, p.peer, router, p.laptop, p.prefix))
		if p == home {
			w.in(router, "ip link set "+p.peer+" master br-home up")
		} else {
			w.in(router, fmt.Sprintf("ip addr add %s/%s dev %s nodad; ip link set %[3]s up", p.router, p.prefix, p.peer))
		}
		w.names[p] = &nameserver{reply: viaNetwork, names: map[string][]string{serverName + ".": {publicIP}}}
	}
	t.Cleanup(func() { _ = exec.CommandContext(context.Background(), "ip", "netns", "del", router).Run() })
	w.names[home].start(t, home.router)
	w.names[cafe].start(t, cafe.router)
	w.names[six].start(t, six.router)
	w.upstream = &nameserver{reply: viaServer}
	w.upstream.start(t, upstreamIP)
	if w.mode == "file" {
		w.check(errors.Join(os.Remove(resolvConf), os.WriteFile(resolvConf, nil, 0o644))) //nolint:gosec // G306: everybody reads it
	}
	w.join(home)
	w.through(viaNetwork)
	w.before = w.picture()
	return w
}

// step runs a part of a test. The rest makes no sense when it fails.
func (w *world) step(name string, f func()) {
	w.whole.Helper()
	at := time.Now()
	if !w.whole.Run(name, func(sub *testing.T) {
		w.t = sub
		defer func() { w.t = w.whole }()
		f()
	}) {
		w.whole.FailNow()
	}
	w.whole.Logf("%s: %s", name, time.Since(at).Round(time.Millisecond))
}

func (w *world) check(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

// run starts a program on the laptop.
func (w *world) run(stdin, name string, args ...string) (out string, code int) {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(w.t.Context(), 3*time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, name, args...) //nolint:gosec // G204: programs of this test
	c.Stdin = strings.NewReader(stdin)
	var b bytes.Buffer
	c.Stdout, c.Stderr = &b, &b
	err := c.Run()
	if e := (*exec.ExitError)(nil); err != nil && !errors.As(err, &e) {
		w.t.Fatalf("%s: %v", name, err)
	}
	return b.String(), c.ProcessState.ExitCode()
}

func (w *world) must(stdin, name string, args ...string) string {
	w.t.Helper()
	out, code := w.run(stdin, name, args...)
	if code != 0 {
		w.t.Fatalf("%s %s: exit %d\n%s", name, strings.Join(args, " "), code, out)
	}
	return out
}

func (w *world) sh(line string) string { w.t.Helper(); return w.must("", "/bin/sh", "-ec", line) }

// in runs a shell line in another network namespace.
func (w *world) in(ns, line string) string {
	w.t.Helper()
	return w.must("", "ip", "netns", "exec", ns, "/bin/sh", "-ec", line)
}

func (w *world) eventually(limit time.Duration, what string, f func() bool) time.Duration {
	w.t.Helper()
	at := time.Now()
	for time.Since(at) < limit {
		if f() {
			return time.Since(at)
		}
		time.Sleep(100 * time.Millisecond)
	}
	w.t.Fatalf("not within %s: %s\n%s\n%s", limit, what, w.picture(), w.agentLog())
	return 0
}

func exists(path string) bool { _, err := os.Lstat(path); return err == nil } //nolint:gosec // G703: a path of this test

// there calls f in a network namespace. A socket that f opens, and a program that it
// starts, stays there.
func there(ns string, f func() error) error {
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()                   // and never unlocked: the thread ends with the goroutine
		file, err := os.Open("/run/netns/" + ns) //nolint:gosec // G304: a namespace of this test
		if err == nil {
			err = unix.Setns(int(file.Fd()), unix.CLONE_NEWNET) //nolint:gosec // G115: a file descriptor
			_ = file.Close()
		}
		if err == nil {
			err = f()
		}
		done <- err
	}()
	return <-done
}

// nameserver is a DNS server that knows every name.
type nameserver struct {
	reply string // the A record of every name
	mu    sync.Mutex
	names map[string][]string // name to addresses, instead of reply
	dns64 string              // the prefix with which it makes AAAA answers of A records (RFC 6147)
	asked []string
}

func (n *nameserver) ServeDNS(out dns.ResponseWriter, q *dns.Msg) {
	r := new(dns.Msg)
	r.SetReply(q)
	question := q.Question[0]
	name := strings.ToLower(question.Name)
	n.mu.Lock()
	n.asked = append(n.asked, name)
	addresses, known := n.names[name]
	prefix := n.dns64
	n.mu.Unlock()
	if !known {
		addresses = []string{n.reply}
	}
	var four, sixes []net.IP
	for _, a := range addresses {
		if ip := net.ParseIP(a); ip.To4() != nil {
			four = append(four, ip)
		} else {
			sixes = append(sixes, ip)
		}
	}
	if prefix != "" && len(sixes) == 0 {
		for _, ip := range four {
			mapped := net.ParseIP(prefix)
			copy(mapped[12:], ip.To4())
			sixes = append(sixes, mapped)
		}
	}
	ttl := uint32(300)
	if known {
		ttl = 1 // of a machine at home whose address changes
	}
	header := dns.RR_Header{Name: question.Name, Rrtype: question.Qtype, Class: dns.ClassINET, Ttl: ttl}
	switch question.Qtype {
	case dns.TypeA:
		for _, ip := range four {
			r.Answer = append(r.Answer, &dns.A{Hdr: header, A: ip})
		}
	case dns.TypeAAAA:
		for _, ip := range sixes {
			r.Answer = append(r.Answer, &dns.AAAA{Hdr: header, AAAA: ip})
		}
	}
	_ = out.WriteMsg(r)
}

func (n *nameserver) set(name string, addresses ...string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.names == nil {
		n.names = map[string][]string{}
	}
	n.names[dns.Fqdn(name)] = addresses
}

func (n *nameserver) saw(name string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Contains(n.asked, dns.Fqdn(name))
}

// all returns the names that it was asked for and forgets them.
func (n *nameserver) all() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := n.asked
	n.asked = nil
	return out
}

func (n *nameserver) start(t *testing.T, at string) {
	t.Helper()
	at = net.JoinHostPort(at, "53")
	if err := there(router, func() error {
		pc, err := (&net.ListenConfig{}).ListenPacket(context.Background(), "udp", at)
		if err != nil {
			return err
		}
		l, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", at)
		if err != nil {
			return err
		}
		for _, s := range []*dns.Server{{PacketConn: pc, Handler: n}, {Listener: l, Handler: n}} {
			go func() { _ = s.ActivateAndServe() }()
			t.Cleanup(func() { _ = s.Shutdown() })
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// join is what a network manager does when the laptop comes into a network.
func (w *world) join(p place) {
	w.t.Helper()
	family := ""
	if netip.MustParseAddr(p.router).Is6() {
		family = "-6 "
	}
	w.sh(fmt.Sprintf(`ip link set %[1]s up
ip %[3]saddr replace %[4]s/%[5]s dev %[1]s nodad
ip %[3]sroute replace default via %[2]s dev %[1]s metric 50`, p.link, p.router, family, p.laptop, p.prefix))
	if w.mode == "resolved" {
		w.sh(fmt.Sprintf("resolvectl dns %[1]s %[2]s; resolvectl domain %[1]s home.example; resolvectl default-route %[1]s true", p.link, p.router))
		return
	}
	text := "# Generated by NetworkManager\nsearch home.example\nnameserver " + p.router + "\n"
	w.check(os.WriteFile(resolvConf+".new", []byte(text), 0o644)) //nolint:gosec // G306: everybody reads it
	w.check(os.Rename(resolvConf+".new", resolvConf))
}

func (w *world) part(p place) {
	w.t.Helper()
	if w.mode == "resolved" {
		w.sh("resolvectl revert " + p.link)
	}
	w.sh("ip link set " + p.link + " down")
}

// move carries the laptop from one network to another one.
func (w *world) move(from, to place) {
	w.t.Helper()
	w.part(from)
	w.join(to)
}

// picture is everything that the agent may change, as text.
func (w *world) picture() string {
	w.t.Helper()
	var b strings.Builder
	info, err := os.Lstat(resolvConf)
	w.check(err)
	fmt.Fprintf(&b, "%s %v\n", resolvConf, info.Mode())
	text, err := os.ReadFile(resolvConf)
	w.check(err)
	b.Write(text)
	left, _ := filepath.Glob(resolvConf + "*")
	fmt.Fprintf(&b, "files %v\n", left)
	b.WriteString(w.sh("ip -br link | sed 's/@.*//' | awk '{print $1}' | sort; nft list ruleset"))
	if w.mode == "resolved" {
		b.WriteString(w.sh("resolvectl dns; resolvectl domain; resolvectl default-route"))
	}
	return b.String()
}

var names atomic.Int64

// unique is a name that nobody has asked for.
func unique(what string) string {
	return fmt.Sprintf("%s-%d-%d.example.com", what, os.Getpid(), names.Add(1))
}

// ask resolves a name as every program does that uses the C library.
func (w *world) ask(name string, limit time.Duration) (addr string, took time.Duration) {
	w.t.Helper()
	database := "ahostsv4"
	at := time.Now()
	out, code := w.run("", "timeout", strconv.FormatFloat(limit.Seconds(), 'f', 3, 64), "getent", database, name+".")
	took = time.Since(at)
	if code != 0 {
		return "", took
	}
	addr, _, _ = strings.Cut(out, " ")
	return addr, took
}

// through checks who answers a new name of the system, and that nobody else heard of it.
func (w *world) through(want string) {
	w.t.Helper()
	var got, name string
	for range 20 {
		name = unique("ask")
		if got, _ = w.ask(name, 5*time.Second); got == want {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if got != want {
		w.t.Fatalf("%s has the address %q, not %q\n%s\n%s", name, got, want, w.picture(), w.agentLog())
	}
	w.private(name, want)
}

// private checks that only the owner's server heard of a name, or only the network.
func (w *world) private(name, by string) {
	w.t.Helper()
	if saw := w.upstream.saw(name); saw != (by == viaServer) {
		w.t.Errorf("the owner's server resolved %s: %v", name, saw)
	}
	for p, n := range w.names {
		if by != viaNetwork && n.saw(name) {
			w.t.Errorf("the DNS server of %s saw %s", p.link, name)
		}
	}
}
