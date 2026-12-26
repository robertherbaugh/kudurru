package engine

import (
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/stub"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// Inputs are everything that the state depends on (dev-docs/device-agent.md 11.2).
type Inputs struct {
	Now      time.Time
	Enrolled bool
	Pending  bool // approval or a browser sign-in is outstanding
	Revoked  bool // the removal is confirmed (5.8)
	// PausedUntil ends a pause.
	PausedUntil time.Time
	TrustedNet  bool // a trusted network proved itself (11.6)
	Raced       bool // an attempt finished since the start, a wake or a network change
	ServerUp    bool // connected, and the server accepts this device
	Steered     bool // queries of the system arrive at the stub (11.7)
	PortalSeen  bool // the network wants a sign-in
	// PortalUntil ends the window for it in a closed group.
	PortalUntil   time.Time
	FailClosed    bool
	HasNetworkDNS bool
}

// Decision is what follows from Inputs.
type Decision struct {
	State ipc.State
	Mode  stub.Mode
	Steer bool // the system uses the stub
}

// Decide is the table of 11.2; the first row that matches wins. It has no memory.
func Decide(in Inputs) Decision {
	switch {
	case !in.Enrolled:
		return Decision{ipc.StateUnenrolled, stub.ToNetwork, false}
	case in.Pending:
		return Decision{ipc.StatePending, stub.ToNetwork, false}
	case in.Revoked:
		return Decision{ipc.StateRevoked, stub.ToNetwork, false}
	case !over(in.Now, in.PausedUntil):
		return Decision{ipc.StatePaused, stub.ToNetwork, true}
	case in.TrustedNet && in.HasNetworkDNS:
		return Decision{ipc.StateTrusted, stub.ToNetwork, true}
	case in.ServerUp && !in.Steered:
		return Decision{ipc.StateBypassed, stub.ToServer, true}
	case in.ServerUp:
		return Decision{ipc.StateProtected, stub.ToServer, true}
	case !in.Raced:
		return Decision{ipc.StateStarting, stub.Hold, true}
	case in.PortalSeen && in.HasNetworkDNS && (!in.FailClosed || !over(in.Now, in.PortalUntil)):
		return Decision{ipc.StatePortal, stub.ToNetwork, true}
	case in.FailClosed || !in.HasNetworkDNS:
		return Decision{ipc.StateBlocked, stub.ToStale, true}
	default:
		return Decision{ipc.StateDegraded, stub.ToNetwork, true}
	}
}

// over reports whether a time has come. A laptop that slept has a monotonic clock that
// stood still, and a clock that was set back has a wall clock that is wrong; whichever
// says "over" wins, so neither makes a pause longer.
func over(now, end time.Time) bool {
	return !now.Before(end) || !now.Round(0).Before(end.Round(0))
}

// protection is the word for the server's status report (11.3); ok is false for a state
// that is not reported.
func protection(s ipc.State) (p deviceproto.Protection, ok bool) {
	switch s {
	case ipc.StateProtected:
		return deviceproto.ProtectionProtected, true
	case ipc.StateTrusted:
		return deviceproto.ProtectionTrustedNetwork, true
	case ipc.StateDegraded, ipc.StateBypassed:
		return deviceproto.ProtectionUnprotected, true
	case ipc.StatePortal:
		return deviceproto.ProtectionPortal, true
	case ipc.StateBlocked:
		return deviceproto.ProtectionBlocked, true
	case ipc.StatePaused:
		return deviceproto.ProtectionPaused, true
	default: // unenrolled, pending, revoked, starting
		return "", false
	}
}

func isReported(s ipc.State) bool { _, ok := protection(s); return ok }

// good reports whether a state is no gap.
func good(p deviceproto.Protection) bool {
	return p == deviceproto.ProtectionProtected || p == deviceproto.ProtectionTrustedNetwork
}
