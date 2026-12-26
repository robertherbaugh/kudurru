package e2e

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
)

const adminName = "admin.home.example"

// authority makes a certificate authority that the laptop trusts, as it trusts the public
// ones, and a certificate of it for both names of the server.
func (w *world) authority(dir string) (certFile, keyFile string) {
	w.t.Helper()
	made := func(parent *x509.Certificate, sign *ecdsa.PrivateKey, c *x509.Certificate) ([]byte, *ecdsa.PrivateKey) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		w.check(err)
		if parent == nil {
			parent, sign = c, key
		}
		der, err := x509.CreateCertificate(rand.Reader, c, parent, &key.PublicKey, sign)
		w.check(err)
		return der, key
	}
	from, to := time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour)
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "End to end CA"}, NotBefore: from, NotAfter: to,
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	root, rootKey := made(nil, nil, ca)
	leaf, key := made(ca, rootKey, &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: serverName}, NotBefore: from, NotAfter: to,
		DNSNames: []string{serverName, adminName}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}})
	raw, err := x509.MarshalPKCS8PrivateKey(key)
	w.check(err)
	w.check(os.MkdirAll(dir, 0o755)) //nolint:gosec // G301: certificates
	certFile, keyFile = filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
	w.check(os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leaf}), 0o644)) //nolint:gosec // G306: public
	w.check(os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw}), 0o600))
	system, err := os.OpenFile("/etc/ssl/certs/ca-certificates.crt", os.O_APPEND|os.O_WRONLY, 0)
	w.check(err)
	_, err = system.Write(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: root}))
	w.check(errors.Join(err, system.Close()))
	return certFile, keyFile
}

// startEdge runs dnsdist with the real supervisor in front of a server. mode is its rule for
// managed devices; an edge that knows nothing of them does what "off" does.
func (n *node) startEdge(backend *node, secretFile, tlsDir, mode string) {
	n.w.t.Helper()
	// The program and its libraries are those of the dnsdist image.
	root := filepath.Join(n.w.dir, "dnsdist")
	libs, err := filepath.Glob(filepath.Join(root, "usr/lib/*-linux-gnu"))
	n.w.check(err)
	if len(libs) != 1 {
		n.w.t.Fatalf("the libraries of dnsdist: %q", libs)
	}
	named := filepath.Join(strings.TrimPrefix(libs[0], root), "libdnsdist-quiche.so") // the program has its whole path
	if err := os.Symlink(root+named, named); err != nil && !errors.Is(err, fs.ErrExist) {
		n.w.t.Fatal(err)
	}
	wrapper := filepath.Join(n.dir(), "dnsdist")
	script := fmt.Appendf(nil, `#!/bin/sh
exec %[1]s/ld-linux*.so.* --library-path %[1]s %[2]s/usr/local/bin/dnsdist "$@"
`, libs[0], root)
	n.w.check(os.WriteFile(wrapper, script, 0o755)) //nolint:gosec // G306: a program
	conf := filepath.Join(n.dir(), "conf")
	n.w.check(os.MkdirAll(conf, 0o700))
	c, err := n.spawn("edge", "run", "--backends", backend.name+"="+backend.addr+":53", "--tls-dir", tlsDir, "--protocols", "doh", "--acl", "0.0.0.0/0,::/0",
		"--proxy-protocol-secret-file", secretFile, "--devices", mode, "--config-dir", conf, "--dnsdist-bin", wrapper, "--health-address", "127.0.0.1:8084",
		"--poll-zones=false", "--internal-port", "0", "--log-format", "text")
	n.w.check(err)
	n.cmd, n.done = c, make(chan struct{})
	go func(done chan struct{}) { _ = c.Wait(); close(done) }(n.done)
	for at := time.Now(); ; time.Sleep(100 * time.Millisecond) {
		if code, err := n.get("http://127.0.0.1:8084/healthz/ready"); err == nil && code == http.StatusOK {
			return
		}
		if !n.running() || time.Since(at) > time.Minute {
			n.w.t.Fatalf("the edge is not ready:\n%s", tail(n.log.String(), 6000))
		}
	}
}

// TestEdge has the dnsdist edge between the laptop and the server: DNS goes through it with
// the credential, the agent API goes to the API server under another name, and both show
// certificates that the operating system trusts (dev-docs/device-agent.md 5.13).
func TestEdge(t *testing.T) {
	w := newWorld(t)
	var n, edge *node
	var secretFile, tlsDir string
	start := func(mode string) { w.t.Helper(); edge.startEdge(n, secretFile, tlsDir, mode) }
	w.step("a server behind an edge", func() {
		n, edge = w.newNode("kdr-dns1", "192.168.50.10"), w.newNode("kdr-edge", "192.168.50.20")
		tlsDir, secretFile = filepath.Join(w.work, "tls"), filepath.Join(w.work, "proxy-secret")
		certFile, keyFile := w.authority(tlsDir)
		secret := strings.ReplaceAll(randomKey(), "=", "")
		w.secrets = append(w.secrets, secret)
		w.check(os.WriteFile(secretFile, []byte(secret), 0o600))
		listeners := n.section("listeners")
		listeners["proxyProtocolFrom"], listeners["proxyProtocolSecretFile"] = []string{edge.addr + "/32"}, secretFile
		listeners["api"] = object{"address": "0.0.0.0:8080", "tls": object{"certFile": certFile, "keyFile": keyFile}}
		n.base = "https://127.0.0.1:8080"
		n.client.Transport.(*http.Transport).TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // G402: the administrator's own way, inside the server
		n.start()
		key := w.license(5, 1, longLicense)
		n.prepare(key)
		edge.setenv("KUDURRU_LICENSE_KEY", key)
		start("allow")
		n.expose("9443", "8080")
		edge.expose("443", "443")
		w.in(router, fmt.Sprintf("nft delete element ip router ports '{ %s . %s }'", publicIP, devicePort)) // the devices listener is not reachable from outside
		for _, names := range w.names {
			names.set(adminName, publicIP)
		}
		n.settings(object{"endpoints": []object{{"id": "edge", "dns": "https://" + serverName + "/dns-query", "api": "https://" + adminName + ":9443/kudurru-agent/v1", "scope": "public"}}})
		w.install()
	})
	w.step("enrollment through both names", func() {
		w.connect(n.link(nil))
		w.reported(n, "protected", "edge")
		w.policy(blockedForLaptops)
		if s := n.device().Status; s.Address != home.router && s.Address != home.laptop {
			w.t.Errorf("the server saw %s", s.Address)
		}
	})
	w.step("the café", func() {
		w.move(home, cafe)
		w.back(backOnMove)
		w.policy(blockedForLaptops)
		w.move(cafe, home)
		w.back(backOnMove)
	})
	w.step("another group, disabled and enabled", func() {
		n.patch(object{"group": "default/kids"})
		w.policy(blockedForKids)
		n.patch(object{"group": "default/laptops", "state": "disabled"})
		name := unique("disabled")
		if got, _ := w.ask(name, 5*time.Second); got != viaNetwork {
			w.t.Errorf("%q", got)
		}
		w.until(20*time.Second, ipc.StateDegraded)
		if s, _ := w.status(); s.Reason != "device_disabled" {
			w.t.Errorf("%+v", s)
		}
		n.patch(object{"state": "active"})
		w.until(35*time.Second, ipc.StateProtected)
		w.through(viaServer)
	})
	w.step("an edge that does not look at the credential", func() {
		edge.stop()
		start("off")
		// It answers every name, and that is no protection by the policy of this device.
		w.eventually(40*time.Second, "the agent notices", func() bool {
			w.ask(unique("ignored"), 5*time.Second)
			s, _ := w.status()
			return s.State == ipc.StateDegraded && s.Reason == "credential_ignored"
		})
		w.through(viaNetwork)
		edge.stop()
		start("only")
		w.back(backAlone)
		w.until(10*time.Second, ipc.StateProtected)
		w.policy(blockedForLaptops)
	})
	w.step("nobody else is served at an edge for devices", func() {
		roots, err := x509.SystemCertPool()
		w.check(err)
		client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}}
		r, err := http.NewRequestWithContext(w.t.Context(), http.MethodGet, "https://"+serverName+"/dns-query?dns=AAABAAABAAAAAAAAA3d3dwdleGFtcGxlA2NvbQAAAQAB", nil)
		w.check(err)
		client.Transport.(*http.Transport).DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", publicIP+":443")
		}
		res, err := client.Do(r)
		w.check(err)
		defer func() { _ = res.Body.Close() }()
		if body, _ := io.ReadAll(res.Body); res.StatusCode != http.StatusForbidden {
			w.t.Errorf("status %d %q", res.StatusCode, body)
		}
	})
	w.step("removal", func() { w.noSecrets(nil); w.remove() })
}

// TestIPv6Only takes the laptop into a network without IPv4: once the server has an IPv6
// address, and once only IPv4 and the network translates (NAT64 and DNS64).
func TestIPv6Only(t *testing.T) {
	const inside, outer, prefix = "2001:db8:50::10", "2001:db8:50::1", "64:ff9b::"
	w := newWorld(t)
	var n *node
	w.step("a server with both", func() {
		n = w.newNode("kdr-dns1", "192.168.50.10")
		w.in(router, "ip addr add "+outer+"/64 dev br-home nodad")
		w.in(n.name, "sysctl -qw net.ipv6.conf.all.disable_ipv6=0; ip addr add "+inside+"/64 dev eth0 nodad; ip route add default via "+outer)
		n.section("listeners")["devices"] = object{"address": "[::]:" + devicePort}
		n.start()
		n.prepare(w.license(5, 1, longLicense))
		w.names[six].set(serverName, inside)
		w.install()
		w.connect(n.link(nil))
	})
	w.step("the server has an IPv6 address", func() {
		w.move(home, six)
		w.t.Logf("the first name through the server %s after the change of the network", w.back(backOnMove).Round(time.Millisecond))
		w.through(viaServer)
		w.policy(blockedForLaptops)
		w.reported(n, "protected", "away")
		if a := n.device().Status.Address; a != six.laptop {
			w.t.Errorf("the server saw %s", a)
		}
	})
	w.step("the network of a phone", func() {
		w.move(six, home)
		w.back(backOnMove)
		w.names[six].set(serverName, publicIP)
		w.names[six].set("ipv4only.arpa", "192.0.0.170", "192.0.0.171")
		w.names[six].translate(prefix)
		stop := w.translator(prefix, n)
		defer stop()
		w.move(home, six)
		w.t.Logf("the first name through the server %s after the change of the network", w.back(backOnMove).Round(time.Millisecond))
		w.reported(n, "protected", "away")
		// The owner's server knows only the IPv4 address of a name, which the laptop cannot
		// reach here; the agent adds the one that it can.
		want := netip.MustParsePrefix("64:ff9b::/96")
		w.eventually(15*time.Second, "names have an address of this network", func() bool {
			out, code := w.run("", "getent", "ahostsv6", unique("translated"))
			addr, err := netip.ParseAddr(strings.Fields(out + " -")[0])
			return code == 0 && err == nil && want.Contains(addr)
		})
	})
	w.step("removal", func() {
		w.move(six, home)
		w.back(backOnMove)
		w.remove()
	})
}

func (n *nameserver) translate(prefix string) { n.mu.Lock(); defer n.mu.Unlock(); n.dns64 = prefix }

// translator is the NAT64 of a network, for the port of the server only: connections to an
// address below the prefix go to the IPv4 address in it.
func (w *world) translator(prefix string, to *node) (stop func()) {
	w.t.Helper()
	w.in(router, "ip -6 route add local "+prefix+"/96 dev lo")
	var l net.Listener
	w.check(there(router, func() (err error) {
		l, err = (&net.ListenConfig{}).Listen(context.Background(), "tcp", "[::]:"+devicePort)
		return err
	}))
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				at := c.LocalAddr().(*net.TCPAddr).IP.To16()
				if !net.IP(at[12:]).Equal(net.ParseIP(publicIP)) {
					return
				}
				var on net.Conn
				if there(router, func() (err error) {
					on, err = (&net.Dialer{Timeout: 5 * time.Second}).DialContext(context.Background(), "tcp", to.addr+":"+devicePort)
					return err
				}) != nil {
					return
				}
				defer func() { _ = on.Close() }()
				go func() { _, _ = io.Copy(on, c); _ = on.Close() }()
				_, _ = io.Copy(c, on)
			}()
		}
	}()
	return func() {
		_ = l.Close()
		w.in(router, "ip -6 route del local "+prefix+"/96 dev lo")
	}
}

// slowLine puts a line with a round trip in front of the server, such as one over a
// satellite: the port of the router leads to the server over it.
func (n *node) slowLine(roundTrip time.Duration) {
	n.w.t.Helper()
	const near, far = "10.88.0.1", "10.88.0.2"
	open := func(ns string) (tunnel *os.File) {
		n.w.check(there(ns, func() error {
			fd, err := unix.Open("/dev/net/tun", unix.O_RDWR|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
			if err != nil {
				return err
			}
			r, err := unix.NewIfreq("slow0")
			if err != nil {
				return err
			}
			r.SetUint16(unix.IFF_TUN | unix.IFF_NO_PI)
			if err := unix.IoctlIfreq(fd, unix.TUNSETIFF, r); err != nil {
				return err
			}
			tunnel = os.NewFile(uintptr(fd), "slow0") //nolint:gosec // G115: a file descriptor
			return nil
		}))
		n.w.whole.Cleanup(func() { _ = tunnel.Close() })
		return tunnel
	}
	here, server := open(router), open(n.name)
	carry := func(from, to *os.File) {
		type packet struct {
			at   time.Time
			data []byte
		}
		line := make(chan packet, 10000)
		go func() {
			defer close(line)
			for {
				b := make([]byte, 1600)
				size, err := from.Read(b)
				if err != nil {
					return
				}
				line <- packet{time.Now().Add(roundTrip / 2), b[:size]}
			}
		}()
		go func() {
			for p := range line {
				time.Sleep(time.Until(p.at))
				_, _ = to.Write(p.data)
			}
		}()
	}
	carry(here, server)
	carry(server, here)
	n.w.in(router, "ip addr add "+near+" peer "+far+" dev slow0; ip link set slow0 up")
	n.w.in(n.name, "ip addr add "+far+" peer "+near+" dev slow0; ip link set slow0 up; ip route add "+cafeIP+" via "+near)
	n.w.in(router, fmt.Sprintf("nft add element ip router ports '{ %[1]s . %[2]s : %[3]s . %[2]s }' 2>/dev/null || nft 'delete element ip router ports { %[1]s . %[2]s }; add element ip router ports { %[1]s . %[2]s : %[3]s . %[2]s }'", publicIP, devicePort, far))
}

// TestSlowLine reaches the server over a line with a round trip of 700 ms, as over a
// satellite. That is slow and not an outage.
func TestSlowLine(t *testing.T) {
	const roundTrip = 700 * time.Millisecond
	w := newWorld(t)
	var n *node
	w.step("the server", func() {
		n = w.household()
		n.slowLine(roundTrip)
		n.settings(object{"endpoints": []object{endpoint("away", serverName+":"+devicePort, "public")}})
		w.install()
		w.move(home, cafe)
		w.through(viaNetwork)
	})
	w.step("enrollment", func() {
		at := time.Now()
		w.connect(n.link(nil))
		w.t.Logf("protected after %s", time.Since(at).Round(time.Millisecond))
	})
	w.step("a name takes one round trip", func() {
		for range 10 {
			name := unique("slow")
			got, took := w.ask(name, 5*time.Second)
			if got != viaServer || took < roundTrip || took > 2*roundTrip {
				w.t.Errorf("%q after %s", got, took.Round(time.Millisecond))
			}
			w.private(name, viaServer)
		}
		if s, _ := w.status(); s.State != ipc.StateProtected {
			w.t.Errorf("%+v", s)
		}
	})
	w.step("into the network again", func() {
		w.move(cafe, home)
		w.through(viaServer)
		w.move(home, cafe)
		// Nobody waits as long as a connection takes here; until it is there, an open group
		// uses the DNS of the network.
		first := time.Now()
		for i := range 5 {
			if _, took := w.ask(unique("early"), 10*time.Second); took > firstQuery {
				w.t.Errorf("query %d took %s", i, took)
			}
		}
		w.t.Logf("five names took %s, protected after %s", time.Since(first).Round(time.Millisecond), w.back(10*time.Second).Round(time.Millisecond))
		w.until(10*time.Second, ipc.StateProtected)
	})
	w.step("the server goes away and comes back", func() {
		n.fault(silent)
		w.answers("silent", viaNetwork, 4)
		n.heal()
		w.t.Logf("back after %s", w.back(backAlone+5*time.Second).Round(time.Millisecond))
	})
	w.step("removal", func() {
		w.move(cafe, home)
		w.back(backOnMove)
		w.remove()
	})
}

// TestFormats has an agent and a server that do not know the same formats of the protocol
// (dev-docs/device-agent.md 5.4). "next" knows one more, "later" does not know the first one
// any more.
func TestFormats(t *testing.T) {
	w := newWorld(t)
	var n *node
	program := func(name string) { n.stop(); n.program = filepath.Join(w.dir, name); n.start(); n.listening() }
	w.step("a server that is one format ahead", func() {
		n = w.newNode("kdr-dns1", "192.168.50.10")
		n.program = filepath.Join(w.dir, "kudurru-next")
		n.start()
		n.prepare(w.license(5, 1, longLicense))
		w.install()
		w.connect(n.link(nil))
		w.reported(n, "protected", "home")
		if !w.config(`"format":1`) {
			w.t.Error("the settings do not have the format of the agent")
		}
	})
	w.step("a server that does not know the format any more", func() {
		program("kudurru-later")
		w.back(backAlone)
		n.edit("laptops", object{"notice": "new"})
		w.told("the agent says that it is too old", func() bool {
			s, _ := w.status()
			return s.Reason == "config_unsupported" || strings.Contains(s.Message, "update the agent")
		})
		s, _ := w.status()
		w.t.Logf("%s: %s", s.State, s.Message)
		w.through(viaServer)
		w.policy(blockedForLaptops)
		w.restart()
		w.back(backAlone)
		w.policy(blockedForLaptops)
	})
	w.step("a newer agent", func() {
		w.agent.stop()
		w.run("", filepath.Join(w.dir, "kudurru-agent-next"), "install")
		w.agent.start(agentProgram)
		w.back(backAlone)
		w.eventually(90*time.Second, "it has the new settings", func() bool { s, _ := w.status(); return s.Notice == "new" && w.config(`"format":2`) })
		w.reported(n, "protected", "home")
	})
	w.step("the newer agent and an older server", func() {
		program("kudurru")
		w.back(backAlone)
		n.edit("laptops", object{"notice": "old"})
		w.told("it has the new settings", func() bool { s, _ := w.status(); return s.Notice == "old" && w.config(`"format":1`) })
		w.through(viaServer)
		w.reported(n, "protected", "home")
	})
	w.step("removal", func() { w.remove() })
}
