package engine

import (
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/stub"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// TestDecide compares Decide with the table of dev-docs/device-agent.md 11.2, written
// down once more as rows of conditions, for every combination of the inputs.
func TestDecide(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	rows := []struct {
		when  func(in Inputs) bool
		state ipc.State
		mode  stub.Mode
		steer bool
	}{
		{func(in Inputs) bool { return !in.Enrolled }, ipc.StateUnenrolled, stub.ToNetwork, false},
		{func(in Inputs) bool { return in.Pending }, ipc.StatePending, stub.ToNetwork, false},
		{func(in Inputs) bool { return in.Revoked }, ipc.StateRevoked, stub.ToNetwork, false},
		{func(in Inputs) bool { return in.PausedUntil.After(now) }, ipc.StatePaused, stub.ToNetwork, true},
		{func(in Inputs) bool { return in.TrustedNet && in.HasNetworkDNS }, ipc.StateTrusted, stub.ToNetwork, true},
		{func(in Inputs) bool { return in.ServerUp && !in.Steered }, ipc.StateBypassed, stub.ToServer, true},
		{func(in Inputs) bool { return in.ServerUp }, ipc.StateProtected, stub.ToServer, true},
		{func(in Inputs) bool { return !in.Raced }, ipc.StateStarting, stub.Hold, true},
		{func(in Inputs) bool {
			return in.PortalSeen && in.HasNetworkDNS && (!in.FailClosed || in.PortalUntil.After(now))
		}, ipc.StatePortal, stub.ToNetwork, true},
		{func(in Inputs) bool { return in.FailClosed || !in.HasNetworkDNS }, ipc.StateBlocked, stub.ToStale, true},
		{func(Inputs) bool { return true }, ipc.StateDegraded, stub.ToNetwork, true},
	}
	reached := map[ipc.State]int{}
	for bits := range 1 << 12 {
		on := func(i int) bool { return bits&(1<<i) != 0 }
		in := Inputs{
			Now: now, Enrolled: on(0), Pending: on(1), Revoked: on(2), TrustedNet: on(3), Raced: on(4), ServerUp: on(5), Steered: on(6),
			PortalSeen: on(7), FailClosed: on(8), HasNetworkDNS: on(9),
		}
		if on(10) {
			in.PausedUntil = now.Add(time.Minute)
		}
		if on(11) {
			in.PortalUntil = now.Add(time.Minute)
		}
		for i, r := range rows {
			if !r.when(in) {
				continue
			}
			if got, want := Decide(in), (Decision{r.state, r.mode, r.steer}); got != want {
				t.Fatalf("row %d: Decide(%+v) = %+v, want %+v", i+1, in, got, want)
			}
			reached[r.state]++
			break
		}
	}
	if len(reached) != len(rows) {
		t.Fatalf("only %d of %d rows were reached: %v", len(reached), len(rows), reached)
	}
}

// TestProtectedNeedsTheServer: nothing but a server in use gives the green state, and a
// closed group never gets the network's DNS except for a pause, a trusted network and an
// open window.
func TestProtectedNeedsTheServer(t *testing.T) {
	now := time.Now()
	for bits := range 1 << 9 {
		on := func(i int) bool { return bits&(1<<i) != 0 }
		in := Inputs{
			Now: now, Enrolled: true, TrustedNet: on(0), Raced: on(1), ServerUp: on(2), Steered: on(3), PortalSeen: on(4), HasNetworkDNS: on(5), FailClosed: on(6),
		}
		if on(7) {
			in.PausedUntil = now.Add(time.Second)
		}
		if on(8) {
			in.PortalUntil = now.Add(time.Second)
		}
		d := Decide(in)
		if d.State == ipc.StateProtected && (!in.ServerUp || !in.Steered) {
			t.Fatalf("protected without a server or steering: %+v", in)
		}
		if in.FailClosed && d.Mode == stub.ToNetwork && !on(7) && !on(0) && (!on(4) || !on(8)) {
			t.Fatalf("a closed group is open: %+v gives %+v", in, d)
		}
	}
}

// TestOver: a pause ends by the clock that says so first.
func TestOver(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		name string
		end  time.Time
		want bool
	}{
		{"never set", time.Time{}, true},
		{"later", now.Add(time.Minute), false},
		{"later, from a file", now.Add(time.Minute).Round(0), false},
		{"now", now, true},
		{"before", now.Add(-time.Minute), true},
	} {
		if got := over(now, c.end); got != c.want {
			t.Errorf("%s: over = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestProtectionWords: every state has the word of 11.3, or none.
func TestProtectionWords(t *testing.T) {
	for s, want := range map[ipc.State]deviceproto.Protection{
		ipc.StateProtected: deviceproto.ProtectionProtected, ipc.StateTrusted: deviceproto.ProtectionTrustedNetwork, ipc.StateStarting: "",
		ipc.StateDegraded: deviceproto.ProtectionUnprotected, ipc.StatePortal: deviceproto.ProtectionPortal, ipc.StateBypassed: deviceproto.ProtectionUnprotected,
		ipc.StateBlocked: deviceproto.ProtectionBlocked, ipc.StatePaused: deviceproto.ProtectionPaused, ipc.StatePending: "", ipc.StateRevoked: "", ipc.StateUnenrolled: "",
	} {
		got, ok := protection(s)
		if got != want || ok != (want != "") {
			t.Errorf("protection(%q) = %q, %v; want %q", s, got, ok, want)
		}
	}
}
