package engine_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/agenttest"
	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/ee/agent/platform/fake"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// TestLife is the whole agent on platform/fake against agenttest: enroll, protect, lose
// the server, degrade, recover, rotate, revoke, uninstall.
func TestLife(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.until(time.Second, ipc.StateUnenrolled)
		w.expect("a.example", "network")
		w.untouched()

		// Enroll and protect.
		link := w.enroll()
		s := w.agent.Status()
		if s.Message != "Protected by dns1." || s.Device != "Danas Laptop" || s.Endpoint != serverURL {
			t.Fatalf("status = %+v", s)
		}
		w.expect("b.example", "server")
		if got := w.machine.Settings()[fake.SettingDNS]; got != stubAddr.String() {
			t.Fatalf("the system asks %q", got)
		}
		d := w.server.Devices()
		if len(d) != 1 || d[0].Facts.Hostname != "Danas Laptop" || d[0].Facts.Platform != deviceproto.PlatformLinux {
			t.Fatalf("devices = %+v", d)
		}
		w.eventually(time.Minute, "a status report", func() bool {
			r, ok := w.lastStatus()
			return ok && r.Protection == deviceproto.ProtectionProtected && r.Endpoint == "e1"
		})

		// Lose the server and degrade: the network's DNS is in use, and everybody sees it.
		w.net.Set(serverAddr, fake.Drop)
		w.expect("c.example", "network")
		s = w.until(10*time.Second, ipc.StateDegraded)
		if s.Reason != deviceproto.ReasonServerUnreachable || s.Alert == nil {
			t.Fatalf("status = %+v", s)
		}

		// Recover, in the background and without a query.
		w.net.Set(serverAddr, fake.Up)
		w.until(40*time.Second, ipc.StateProtected)
		w.expect("d.example", "server")
		w.eventually(2*time.Minute, "a report of the gap", func() bool {
			_, gaps := w.tampered()
			return hasGap(gaps, deviceproto.ReasonServerUnreachable)
		})

		// Rotate the credential.
		before := w.server.Requests()[len(w.server.Requests())-1].Authorization
		w.server.Update("", func(d *agenttest.Device) { d.Rotate = true })
		w.eventually(20*time.Minute, "a rotation", func() bool { return w.server.Count("POST /rotate") == 1 })
		w.expect("e.example", "server")
		if after := w.server.Requests()[len(w.server.Requests())-1].Authorization; after == before || after == "" {
			t.Fatal("the agent still uses the old credential")
		}
		time.Sleep(48 * time.Hour) // the old one is over
		w.until(time.Minute, ipc.StateProtected)
		w.expect("f.example", "server")

		// Revoke: not believed at once, then DNS is released.
		restore := w.server.Revoke(w.server.Devices()[0].ID)
		w.expect("g.example", "network")
		w.until(10*time.Second, ipc.StateDegraded)
		if s := w.until(5*time.Minute+15*time.Second, ipc.StateRevoked); s.Alert == nil {
			t.Fatal("nobody was told about the removal")
		}
		w.eventually(time.Second, "a released system", func() bool { return w.machine.Settings()[fake.SettingDNS] == "network" })
		w.untouched()
		w.expect("h.example", "network")

		// A server that was restored from a backup knows it again.
		restore()
		w.until(70*time.Minute, ipc.StateProtected)
		w.expect("i.example", "server")

		// Enrolling again with the same link changes nothing.
		r, err := w.admin(ipc.Request{Op: ipc.OpEnroll, Bundle: link})
		w.must(err)
		if r.Code != ipc.CodeAlready || w.server.Count("POST /enroll") != 1 {
			t.Fatalf("code %q, %d enrollments", r.Code, w.server.Count("POST /enroll"))
		}

		// Uninstall: the server forgets the device, and the machine is as before.
		_, err = w.admin(ipc.Request{Op: ipc.OpLeave})
		w.must(err)
		w.untouched()
		if n := len(w.server.Devices()); n != 0 {
			t.Fatalf("the server still has %d devices", n)
		}
		w.until(time.Second, ipc.StateUnenrolled)
		_, err = w.admin(ipc.Request{Op: ipc.OpStop})
		w.must(err)
		<-w.ended
		w.must(w.err)
		w.agent = nil
		w.untouched()
	})
}

// unread is an OS whose network cannot be read for a while.
type unread struct {
	platform.OS
	broken atomic.Bool
}

func (u *unread) Network(ctx context.Context) (platform.Network, error) {
	if u.broken.Load() {
		return platform.Network{}, errors.New("the bus is not ready")
	}
	return u.OS.Network(ctx)
}

// TestNetworkUnreadable: a service of the system that knows the network is not ready at the
// start, and later once more when the network changes. The agent asks again by itself.
func TestNetworkUnreadable(t *testing.T) {
	inWorld(t, func(_ *testing.T, w *world) {
		w.start()
		w.enroll()
		u := new(unread)
		w.wrap = func(o platform.OS) platform.OS { u.OS = o; return u }
		u.broken.Store(true)
		w.restart()
		time.Sleep(5 * time.Second)
		u.broken.Store(false)
		w.until(10*time.Second, ipc.StateProtected)
		w.expect("a.example", "server")

		n := network("office")
		n.Links = append(n.Links, platform.Link{Index: 9, Name: "tun0", Kind: platform.LinkVPN, Resolvers: n.Links[0].Resolvers, Suffixes: []string{"corp.example"}})
		u.broken.Store(true)
		w.machine.SetNetwork(n)
		time.Sleep(5 * time.Second)
		u.broken.Store(false)
		time.Sleep(10 * time.Second)
		w.expect("wiki.corp.example", "network")
	})
}
