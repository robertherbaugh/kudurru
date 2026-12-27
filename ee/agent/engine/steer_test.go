package engine_test

import (
	"context"
	"errors"
	"maps"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/ee/agent/platform/fake"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// dying is an OS whose process ends in the middle of Steer or Release: from then on
// nothing it does has an effect, and the files are those of that moment.
type dying struct {
	platform.OS
	from string // the state folder
	kept string // its copy

	mu   sync.Mutex
	dead bool
}

var errDead = errors.New("the process is dead")

func (d *dying) run(f func() error) (err error) {
	d.mu.Lock()
	dead := d.dead
	d.mu.Unlock()
	if dead {
		return errDead
	}
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(fake.Killed); !ok {
				panic(r)
			}
			err = errors.Join(errDead, os.CopyFS(d.kept, os.DirFS(d.from)))
			d.mu.Lock()
			d.dead = true
			d.mu.Unlock()
		}
	}()
	return f()
}

func (d *dying) Steer(ctx context.Context, t platform.Target) error {
	return d.run(func() error { return d.OS.Steer(ctx, t) })
}
func (d *dying) Release(ctx context.Context) error {
	return d.run(func() error { return d.OS.Release(ctx) })
}

// TestKilledAtEveryStep ends the process after every change of a setting and of the
// journal, while it steers and while it releases. The next process puts everything in
// order, and a removal leaves the machine as it was.
func TestKilledAtEveryStep(t *testing.T) {
	steps := 0
	life := func(t *testing.T, kill int) {
		inWorld(t, func(t *testing.T, w *world) {
			w.policy(func(p *deviceproto.Policy) { p.FailMode, p.Strict = deviceproto.FailClosed, true })
			n := network("home")
			n.Links = append(n.Links, platform.Link{Index: 9, Name: "tun0", Kind: platform.LinkVPN, Resolvers: n.Links[0].Resolvers, Suffixes: []string{"corp.example"}})
			w.machine.SetNetwork(n)
			before := w.machine.Settings()
			var proc *dying
			w.wrap = func(o platform.OS) platform.OS {
				proc = &dying{OS: o, from: w.dir, kept: t.TempDir()}
				return proc
			}
			w.start()
			w.machine.KillAt(kill)
			w.request(w.server.Link(w.server.Token(tokenOnce)))
			dead := func() bool {
				proc.mu.Lock()
				defer proc.mu.Unlock()
				return proc.dead
			}
			w.wait(10*time.Second, "protected or dead", func(s ipc.Status) bool { return s.State == ipc.StateProtected || dead() })
			if dead() {
				w.agent.Stop()
			} else {
				w.eventually(time.Minute, "strict steering", func() bool { return w.machine.Settings()[fake.SettingStrict] == "on" })
				_, _ = w.admin(ipc.Request{Op: ipc.OpStop})
			}
			<-w.ended
			w.agent = nil
			if n := w.machine.KillAt(0); kill == 0 {
				steps = n
				w.untouched()
				return
			}
			if !proc.dead {
				t.Fatalf("there is no step %d", kill)
			}
			w.must(os.RemoveAll(w.dir))
			w.must(os.CopyFS(w.dir, os.DirFS(proc.kept)))

			w.wrap = nil
			w.start()
			w.until(time.Minute, ipc.StateProtected)
			w.expect("a.example", "server")
			_, err := w.admin(ipc.Request{Op: ipc.OpLeave})
			w.must(err)
			after := w.machine.Settings()
			for k, v := range before {
				if after[k] != v {
					t.Fatalf("%s is %q and was %q", k, after[k], v)
				}
			}
		})
	}
	life(t, 0)
	if steps < 12 {
		t.Fatalf("only %d steps", steps)
	}
	for i := 1; i <= steps; i++ {
		life(t, i)
		if t.Failed() {
			t.Fatalf("killed at step %d of %d", i, steps)
		}
	}
}

// TestBypassed: another program takes the queries. The state says so and names it, the
// repairs are limited, and protection returns with the program's end.
func TestBypassed(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		w.machine.Hijack("SuperVPN")
		s := w.until(2*time.Minute, ipc.StateBypassed)
		if s.Message != "Another program (SuperVPN) handles DNS." || s.Reason != deviceproto.ReasonLoopbackBlocked {
			t.Fatalf("status = %+v", s)
		}
		w.eventually(time.Minute, "a report", func() bool {
			r, _ := w.lastStatus()
			return r.Protection == deviceproto.ProtectionUnprotected && r.Reason == deviceproto.ReasonLoopbackBlocked
		})
		r, err := w.user(ipc.Request{Op: ipc.OpDoctor})
		w.must(err)
		if !hasFinding(r.Findings, platform.FindingLoopbackBlocked) {
			t.Fatalf("findings = %+v", r.Findings)
		}
		w.machine.Hijack("")
		w.until(2*time.Minute, ipc.StateProtected)
	})
}

// refusing is a system where somebody else's setting keeps the agent from steering, although
// some queries still arrive: the system has not noticed the new setting everywhere yet.
type refusing struct {
	platform.OS
	on   atomic.Bool
	busy atomic.Bool // another program has every address of the stub as well
}

func (r *refusing) Listen(ctx context.Context, at netip.AddrPort) (net.PacketConn, net.Listener, error) {
	if r.busy.Load() {
		return nil, nil, errors.New("another program uses the address")
	}
	return r.OS.Listen(ctx, at)
}

func (r *refusing) Steer(ctx context.Context, t platform.Target) error {
	if r.on.Load() {
		return errors.New("a rule of another program sends every name elsewhere")
	}
	return r.OS.Steer(ctx, t)
}

// TestRefusedSteering: the state keeps the name of the program that is in the way, also
// after a probe that arrived at the agent all the same.
func TestRefusedSteering(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		r := &refusing{}
		w.wrap = func(o platform.OS) platform.OS { r.OS = o; return r }
		w.start()
		w.enroll()
		r.on.Store(true)
		w.machine.SetFindings(platform.Finding{Code: platform.FindingNRPTForeignCatchall, Severity: platform.SeverityError, Program: "Corporate DNS"})
		w.machine.Change(fake.SettingDomains, "corp.example") // a look at the settings
		w.until(10*time.Minute, ipc.StateBypassed)
		for range 20 {
			time.Sleep(10 * time.Second)
			if s := w.wait(time.Second, "a status", func(ipc.Status) bool { return true }); s.State != ipc.StateBypassed || s.Message != "Another program (Corporate DNS) handles DNS." {
				t.Fatalf("status = %+v", s)
			}
		}
		r.on.Store(false)
		w.machine.SetFindings()
		w.until(2*time.Minute, ipc.StateProtected)
	})
	// The port was taken as well, and is free again. It is no reason any more.
	inWorld(t, func(_ *testing.T, w *world) {
		r := &refusing{}
		w.wrap = func(o platform.OS) platform.OS { r.OS = o; return r }
		r.on.Store(true)
		r.busy.Store(true)
		w.start()
		w.request(w.server.Link(w.server.Token(tokenOnce)))
		w.wait(time.Minute, "the port as the reason", func(s ipc.Status) bool { return s.Reason == deviceproto.ReasonPort53Busy })
		r.busy.Store(false)
		w.wait(10*time.Minute, "another reason", func(s ipc.Status) bool {
			return s.State == ipc.StateBypassed && s.Reason == deviceproto.ReasonDNSBypassed
		})
	})
}

// TestFightOverSettings: a program that keeps writing its own server. The agent repairs
// it 5 times within 10 minutes and then shows it, instead of keeping the machine busy.
func TestFightOverSettings(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		repairs := 0
		end := time.Now().Add(4 * time.Minute)
		for time.Now().Before(end) {
			if w.machine.Settings()[fake.SettingDNS] != "network" {
				repairs++
				w.machine.Change(fake.SettingDNS, "network")
			}
			time.Sleep(500 * time.Millisecond)
		}
		if repairs > 7 {
			t.Fatalf("%d repairs in 4 minutes", repairs)
		}
		w.until(time.Second, ipc.StateBypassed)
		w.until(20*time.Minute, ipc.StateProtected) // the other program has ended
	})
}

// TestPort53Busy: the next address of the loopback network, and without any free one a
// clear word and no steering to an address that does not answer.
func TestPort53Busy(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.machine.Take(stubAddr)
		w.start()
		w.enroll()
		if got := w.machine.Settings()[fake.SettingDNS]; got != "127.0.0.56:53" {
			t.Fatalf("the system asks %q", got)
		}
	})
	inWorld(t, func(t *testing.T, w *world) {
		for _, a := range []string{"127.0.0.55:53", "127.0.0.56:53", "127.0.0.57:53", "127.53.0.55:53"} {
			w.machine.Take(netip.MustParseAddrPort(a))
		}
		w.start()
		w.request(w.server.Link(w.server.Token(tokenOnce)))
		s := w.until(time.Minute, ipc.StateBypassed)
		if s.Reason != deviceproto.ReasonPort53Busy {
			t.Fatalf("status = %+v", s)
		}
		w.untouched()
		w.expect("a.example", "network")
	})
}

// listening records what the system used for DNS while the agent opened an address.
type listening struct {
	platform.OS
	machine *fake.Machine

	mu   sync.Mutex
	seen []string // "address: what the system uses"
}

func (l *listening) Listen(ctx context.Context, at netip.AddrPort) (net.PacketConn, net.Listener, error) {
	l.mu.Lock()
	l.seen = append(l.seen, at.String()+": "+l.machine.Settings()[fake.SettingDNS])
	l.mu.Unlock()
	return l.OS.Listen(ctx, at)
}

// TestStubAddressTaken: while the agent of a closed group is not running, another
// program takes its address and could answer for the whole machine. The next process
// takes the system away from there before it opens another address, stays with that one,
// and steers nothing when none is free (section 12).
func TestStubAddressTaken(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.policy(func(p *deviceproto.Policy) { p.FailMode = deviceproto.FailClosed })
		w.start()
		w.enroll()
		w.eventually(time.Minute, "a lasting steering", func() bool { return w.machine.Settings()[fake.SettingSticky] == "yes" })
		w.crash()
		w.machine.Take(stubAddr)
		var l *listening
		w.wrap = func(o platform.OS) platform.OS {
			l = &listening{OS: o, machine: w.machine}
			return l
		}
		w.start()
		w.until(time.Minute, ipc.StateProtected)
		w.expect("a.example", "server")
		if want := []string{"127.0.0.55:53: 127.0.0.55:53", "127.0.0.56:53: network"}; !slices.Equal(l.seen, want) {
			t.Fatalf("listened with %q, want %q", l.seen, want)
		}
		w.restart()
		w.until(time.Minute, ipc.StateProtected)
		if want := []string{"127.0.0.56:53: 127.0.0.56:53"}; !slices.Equal(l.seen, want) {
			t.Fatalf("listened with %q, want %q", l.seen, want)
		}
		w.crash()
		for _, a := range []string{"127.0.0.56:53", "127.0.0.57:53", "127.53.0.55:53"} {
			w.machine.Take(at(a))
		}
		w.start()
		if s := w.until(time.Minute, ipc.StateBypassed); s.Reason != deviceproto.ReasonPort53Busy {
			t.Fatalf("status = %+v", s)
		}
		w.untouched()
	})
}

// TestCrashLoop: 5 crashes within 3 minutes in an open group. DNS is released for 5
// minutes, because the agent itself may be what breaks the network (11.9).
func TestCrashLoop(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		for range 5 {
			w.crash()
			time.Sleep(time.Second)
			w.start()
			time.Sleep(time.Second)
		}
		w.eventually(time.Second, "released DNS", func() bool { return w.machine.Settings()[fake.SettingDNS] == "network" })
		s := w.until(10*time.Second, ipc.StateBypassed)
		if !strings.Contains(s.Message, "5 minutes") {
			t.Fatalf("message = %q", s.Message)
		}
		time.Sleep(4 * time.Minute)
		w.untouched()
		w.until(2*time.Minute, ipc.StateProtected)
		w.expect("a.example", "server")
	})
}

// TestRestartAfterCrashLoop: an administrator who has repaired the cause starts the service
// again and does not wait for the end of the 5 minutes.
func TestRestartAfterCrashLoop(t *testing.T) {
	inWorld(t, func(_ *testing.T, w *world) {
		w.start()
		w.enroll()
		for range 5 {
			w.crash()
			w.start()
			time.Sleep(time.Second)
		}
		w.until(10*time.Second, ipc.StateBypassed)
		w.restart()
		w.until(10*time.Second, ipc.StateProtected)
		w.expect("a.example", "server")
		w.crash() // the count begins again
		w.start()
		w.until(10*time.Second, ipc.StateProtected)
	})
}

// TestFailLoop: a service that ends itself because it cannot go on. Nobody asked for that, so
// it is no clean end: it counts as a crash and does not end the rest after a crash loop.
func TestFailLoop(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		fail := func() {
			w.agent.Fail()
			w.restart()
			time.Sleep(time.Second)
		}
		w.start()
		w.enroll()
		for range 5 {
			fail()
		}
		w.until(10*time.Second, ipc.StateBypassed)
		fail()
		w.until(10*time.Second, ipc.StateBypassed)
		w.untouched()
		w.until(6*time.Minute, ipc.StateProtected)
		reported := func(k deviceproto.TamperKind) bool {
			kinds, _ := w.tampered()
			return slices.Contains(kinds, k)
		}
		w.inUse(6*time.Minute, "a report", func() bool { return reported(deviceproto.TamperAgentKilled) })
		if reported(deviceproto.TamperServiceStopped) {
			t.Error("the server hears that somebody stopped the service")
		}
	})
}

// TestHangLoop: an agent that hangs is ended by the watchdog after 30 seconds each time.
// That is a crash loop, too. One more crash does not end the time without steering, and
// one after it counts from the start.
func TestHangLoop(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		for range 5 {
			time.Sleep(30 * time.Second)
			w.crash()
			time.Sleep(time.Second)
			w.start()
		}
		at := time.Now()
		w.eventually(time.Second, "released DNS", func() bool { return w.machine.Settings()[fake.SettingDNS] == "network" })
		for range 3 {
			time.Sleep(time.Minute)
			w.crash()
			w.start()
			time.Sleep(10 * time.Second)
			w.untouched()
			w.until(time.Second, ipc.StateBypassed)
		}
		w.until(2*time.Minute, ipc.StateProtected)
		if d := time.Since(at); d < 5*time.Minute || d > 6*time.Minute {
			t.Fatalf("steered again after %s", d)
		}
		w.crash()
		w.start()
		w.until(10*time.Second, ipc.StateProtected)
	})
}

// TestLostState: somebody deleted the state folder of an agent that steered. The next
// process has no enrollment and no journal, and the computer gets its DNS back all the same.
func TestLostState(t *testing.T) {
	for name, back := range map[string]func(w *world){
		"by the service": func(w *world) { w.start(); time.Sleep(time.Second) },
		"by a command":   func(w *world) { w.must(w.command(false).Restore(w.t.Context(), "")) },
	} {
		t.Run(name, func(t *testing.T) {
			inWorld(t, func(_ *testing.T, w *world) {
				w.policy(func(p *deviceproto.Policy) { p.FailMode = deviceproto.FailClosed })
				w.start()
				w.enroll()
				w.eventually(time.Minute, "a lasting steering", func() bool { return w.machine.Settings()[fake.SettingSticky] == "yes" })
				w.crash()
				files, err := os.ReadDir(w.dir)
				w.must(err)
				for _, f := range files {
					w.must(os.RemoveAll(filepath.Join(w.dir, f.Name())))
				}
				w.machine.Traces()
				back(w)
				w.untouched()
			})
		})
	}
}

// TestStrict: the status says what is in force.
func TestStrict(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.policy(func(p *deviceproto.Policy) { p.Strict = true })
		w.machine.SetStrictAvailable(false)
		w.start()
		w.enroll()
		w.eventually(time.Minute, "a report", func() bool { r, _ := w.lastStatus(); return r.Strict == deviceproto.StrictFailed })
		w.machine.SetStrictAvailable(true)
		w.eventually(10*time.Minute, "strict mode", func() bool { r, _ := w.lastStatus(); return r.Strict == deviceproto.StrictActive })
		if w.machine.Settings()[fake.SettingStrict] != "on" {
			t.Fatal("strict mode is not set")
		}
	})
}

// TestVPN: a VPN that wants one domain gets it, and one that wants every name does not.
func TestVPN(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		vpn, err := w.net.ServeDNS(at("10.8.0.1:53"), "*. 60 IN A 10.8.0.9")
		w.must(err)
		defer func() { w.must(vpn.Close()) }()
		w.start()
		w.enroll()
		n := network("home")
		n.Links = append(n.Links, platform.Link{Index: 9, Name: "tun0", Kind: platform.LinkVPN, Resolvers: []netip.AddrPort{at("10.8.0.1:53")}, Suffixes: []string{"", "corp.example"}})
		w.machine.SetNetwork(n)
		time.Sleep(5 * time.Second)
		w.expect("wiki.corp.example", "10.8.0.9")
		w.expect("a.example", "server")
		if vpn.Saw("a.example") {
			t.Fatal("the VPN got a name that it did not announce")
		}
		w.eventually(5*time.Second, "its domain at its link", func() bool { return strings.Contains(w.machine.Settings()[fake.SettingDomains], "corp.example") })
	})
}

// TestFlushes: the system's cache is emptied when the network's DNS was in use before.
func TestFlushes(t *testing.T) {
	inWorld(t, func(_ *testing.T, w *world) {
		w.start()
		w.enroll()
		time.Sleep(time.Second)
		n := w.machine.Flushes()
		_, err := w.user(ipc.Request{Op: ipc.OpPause, Minutes: 1})
		w.must(err)
		w.expect("a.example", "network")
		_, err = w.user(ipc.Request{Op: ipc.OpResume})
		w.must(err)
		w.expect("a.example", "server")
		w.eventually(time.Second, "an empty cache", func() bool { return w.machine.Flushes() > n })
	})
}

// TestSleep: the machine wakes up on the same network. The connection is checked at once.
func TestSleep(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		n := w.server.Count("POST /dns-query")
		w.machine.Wake()
		time.Sleep(time.Second)
		if w.server.Count("POST /dns-query") == n {
			t.Fatal("nothing was checked")
		}
		w.until(time.Second, ipc.StateProtected)
	})
}

// TestHealthy: what a watchdog asks.
func TestHealthy(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.must(w.agent.Healthy(t.Context()))
		w.enroll()
		w.must(w.agent.Healthy(t.Context()))
	})
}

// TestUnreadableJournal: the machine still asks the stub, and nobody knows what to undo. The
// agent changes nothing more, but it answers: otherwise the machine had no DNS until the
// file can be read. When it can be read again, everything goes on.
func TestUnreadableJournal(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.policy(func(p *deviceproto.Policy) { p.FailMode = deviceproto.FailClosed })
		w.start()
		w.enroll()
		w.eventually(time.Minute, "a lasting steering", func() bool { return w.machine.Settings()[fake.SettingSticky] == "yes" })
		w.crash()
		w.machine.Reboot()
		path := filepath.Join(w.dir, "journal.json")
		good, err := os.ReadFile(path) //nolint:gosec // G304: a file of this test
		w.must(err)
		w.must(errors.Join(os.Remove(path), os.Mkdir(path, 0o700)))
		before := w.machine.Settings()
		w.start()
		time.Sleep(10 * time.Second)
		w.expect("a.example", "server")
		s := w.until(time.Second, ipc.StateBypassed)
		r, err := w.user(ipc.Request{Op: ipc.OpDoctor})
		w.must(err)
		if !hasFinding(r.Findings, platform.FindingSteering) {
			t.Fatalf("status = %+v, findings = %+v", s, r.Findings)
		}
		w.quit() // a closed group stays steered; the next process answers again
		w.start()
		time.Sleep(10 * time.Second)
		w.expect("b.example", "server")
		if after := w.machine.Settings(); !maps.Equal(after, before) {
			t.Fatalf("the agent changed %v to %v", before, after)
		}
		w.must(os.Remove(path))
		w.must(os.WriteFile(path, good, 0o600)) //nolint:gosec // G703: a file of this test
		w.until(6*time.Minute, ipc.StateProtected)
		_, err = w.admin(ipc.Request{Op: ipc.OpLeave})
		w.must(err)
		w.untouched()
	})
}

// TestDamagedJournal: a journal that no process can read any more, as after a power cut on a
// disk that lies about writes, never keeps the agent from protecting the machine, nor
// anybody from removing it. The system finds the agent's changes by their names.
func TestDamagedJournal(t *testing.T) {
	for name, content := range map[string]string{"half": `{"version":1,"entries":[{"ki`, "zeros": strings.Repeat("\x00", 300), "empty": ""} {
		for how, f := range map[string]func(w *world){
			"service": func(w *world) {
				w.start()
				w.until(10*time.Second, ipc.StateProtected)
				w.expect("a.example", "server")
				_, err := w.admin(ipc.Request{Op: ipc.OpLeave})
				w.must(err)
				time.Sleep(time.Second)
			},
			"restore": func(w *world) { w.must(w.command(false).Restore(w.t.Context(), "")) },
			"removal": func(w *world) {
				w.must(w.command(true).Remove(w.t.Context(), ""))
				if left, err := os.ReadDir(w.dir); err != nil || len(left) > 0 {
					w.t.Errorf("left %v, %v", left, err)
				}
				if n := w.server.Count("DELETE /device"); n != 1 {
					w.t.Errorf("the server was told %d times", n)
				}
			},
		} {
			t.Run(name+"/"+how, func(t *testing.T) {
				inWorld(t, func(_ *testing.T, w *world) {
					w.policy(func(p *deviceproto.Policy) { p.FailMode = deviceproto.FailClosed })
					w.start()
					w.enroll()
					w.eventually(time.Minute, "a lasting steering", func() bool { return w.machine.Settings()[fake.SettingSticky] == "yes" })
					w.crash()
					w.must(os.WriteFile(filepath.Join(w.dir, "journal.json"), []byte(content), 0o600))
					w.machine.Traces()
					f(w)
					w.untouched()
				})
			})
		}
	}
}
