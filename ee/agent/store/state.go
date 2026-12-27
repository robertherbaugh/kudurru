package store

import (
	"cmp"
	"maps"
	"net/netip"
	"slices"
	"time"

	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// Identity is the enrollment of this machine, sealed in secret.bin and its copy.
type Identity struct {
	Instance string `json:"instance"`
	DeviceID string `json:"deviceID"`
	// Credential is the secret itself. Next is the one of a rotation that has not been
	// confirmed; it is written before the request, so that a lost reply loses nothing.
	Credential string `json:"credential"`
	Next       string `json:"next,omitzero"`
	// MachineHash tells a copied disk: the copy does not use the credential.
	MachineHash string `json:"machineHash"`
	// Bundle is the enrollment link without its secret. Its endpoints and pins are the
	// last resort when the settings are damaged.
	Bundle     deviceproto.Bundle `json:"bundle"`
	EnrolledAt time.Time          `json:"enrolledAt"`
	// Proven is set by the first connection that worked. Only then the system is
	// steered, so a bad link never costs anybody their DNS (11.2).
	Proven bool `json:"proven"`
}

// Pending is an enrollment that has not ended, sealed in pending.bin.
type Pending struct {
	// Bundle holds the token, or neither secret for a browser enrollment.
	Bundle     deviceproto.Bundle `json:"bundle"`
	Credential string             `json:"credential"`
	// Name replaces the host name.
	Name string `json:"name,omitzero"`
	// Managed is set for a link of the managed policy.
	Managed bool `json:"managed,omitzero"`
	// Began is when the machine got the link.
	Began time.Time `json:"began,omitzero"`
	// Attempted is written before the first request, because after a crash nobody knows
	// whether the server has enrolled the machine.
	Attempted bool `json:"attempted,omitzero"`
	// Conflicted: the credential was already replaced once after a 409.
	Conflicted bool `json:"conflicted,omitzero"`

	// The rest is set when the server has answered "pending".
	DeviceID string    `json:"deviceID,omitzero"`
	Since    time.Time `json:"since,omitzero"`
	URL      string    `json:"url,omitzero"`
	Code     string    `json:"code,omitzero"`
}

// Limits of the lists in State.
const (
	maxNetworks  = 32
	maxAddresses = 8
	addressDays  = 30 * 24 * time.Hour
	portalDay    = 24 * time.Hour
)

// State is what the agent remembers besides the enrollment. It holds addresses of the
// server and hashes of networks, never a DNS name that somebody asked for.
type State struct {
	Version int `json:"version"`
	// Running is true between a start and a clean stop; with BootID and Heartbeat it
	// shows how the last run ended.
	Running   bool      `json:"running"`
	BootID    string    `json:"bootID,omitzero"`
	Agent     string    `json:"agent,omitzero"` // version of the last run
	Heartbeat time.Time `json:"heartbeat,omitzero"`
	// Asked says that the last stop was asked for through the agent itself.
	Asked   bool        `json:"asked,omitzero"`
	Crashes []time.Time `json:"crashes,omitzero"`
	// SteerHold is the end of the time without steering after too many of them. One more
	// crash does not end it.
	SteerHold time.Time `json:"steerHold,omitzero"`

	// Stub is the address that the agent listened on last.
	Stub        netip.AddrPort `json:"stub,omitzero"`
	MachineHash string         `json:"machineHash,omitzero"`
	// Strict is what the settings asked for last; it counts when they are lost.
	Strict bool `json:"strict,omitzero"`
	// ManagedUsed is the digest of the link from the managed policy that has been used.
	// The service never uses the same link twice by itself (5.9.2).
	ManagedUsed string `json:"managedUsed,omitzero"`
	// EnrollError is the sentence with which the last enrollment ended.
	EnrollError string `json:"enrollError,omitzero"`

	PausedUntil time.Time `json:"pausedUntil,omitzero"`
	RevokedAt   time.Time `json:"revokedAt,omitzero"`
	// CodeTries are the wrong removal codes of the last hour, PauseTries those that were
	// given for a pause.
	CodeTries  []time.Time `json:"codeTries,omitzero"`
	PauseTries []time.Time `json:"pauseTries,omitzero"`

	// Winner is the endpoint that won last on a network, LastGood the addresses that
	// worked for a host, newest first, Portal the starts of the windows for a sign-in
	// page. The keys of Winner and Portal are platform.Network.ID and never leave the
	// machine.
	Winner   map[string]Winner      `json:"winner,omitzero"`
	LastGood map[string][]GoodAddr  `json:"lastGood,omitzero"`
	Portal   map[string][]time.Time `json:"portal,omitzero"`
	Gaps     []deviceproto.Gap      `json:"gaps,omitzero"`
	Tamper   []deviceproto.Tamper   `json:"tamper,omitzero"`
}

// Winner is the endpoint that won last on one network.
type Winner struct {
	Endpoint string    `json:"endpoint"`
	At       time.Time `json:"at"`
}

// GoodAddr is an address at which the server proved itself.
type GoodAddr struct {
	Addr netip.Addr `json:"addr"`
	At   time.Time  `json:"at"`
}

func (s *State) fill() {
	if s.Winner == nil {
		s.Winner = map[string]Winner{}
	}
	if s.LastGood == nil {
		s.LastGood = map[string][]GoodAddr{}
	}
	if s.Portal == nil {
		s.Portal = map[string][]time.Time{}
	}
}

// Won remembers the winner on a network, for the 32 newest networks.
func (s *State) Won(network, endpoint string, now time.Time) {
	if network == "" {
		return
	}
	s.Winner[network] = Winner{Endpoint: endpoint, At: now}
	for len(s.Winner) > maxNetworks {
		oldest := slices.MinFunc(slices.Collect(maps.Keys(s.Winner)), func(a, b string) int {
			return cmp.Or(s.Winner[a].At.Compare(s.Winner[b].At), cmp.Compare(a, b))
		})
		delete(s.Winner, oldest)
	}
}

// Good remembers an address of a host, for the 8 newest and 30 days.
func (s *State) Good(host string, addr netip.Addr, now time.Time) {
	list := slices.DeleteFunc(s.LastGood[host], func(g GoodAddr) bool {
		return g.Addr == addr || now.Sub(g.At) > addressDays
	})
	list = slices.Insert(list, 0, GoodAddr{Addr: addr, At: now})
	s.LastGood[host] = list[:min(len(list), maxAddresses)]
}

// Bad forgets an address of a host: somebody else is there now.
func (s *State) Bad(host string, addr netip.Addr) {
	s.LastGood[host] = slices.DeleteFunc(s.LastGood[host], func(g GoodAddr) bool { return g.Addr == addr })
	if len(s.LastGood[host]) == 0 {
		delete(s.LastGood, host)
	}
}

// Remembered returns the addresses that worked for a host, newest first.
func (s *State) Remembered(host string, now time.Time) []netip.Addr {
	var out []netip.Addr
	for _, g := range s.LastGood[host] {
		if now.Sub(g.At) <= addressDays {
			out = append(out, g.Addr)
		}
	}
	return out
}

// PortalWindows counts the windows of the last 24 hours on a network. A window that
// starts in the future, after a clock was set back, counts too.
func (s *State) PortalWindows(network string, now time.Time) int {
	n := 0
	for _, at := range s.Portal[network] {
		if now.Sub(at) < portalDay {
			n++
		}
	}
	return n
}

// OpenPortal adds a window and forgets old ones everywhere.
func (s *State) OpenPortal(network string, now time.Time) {
	s.Portal[network] = append(s.Portal[network], now)
	for id, list := range s.Portal {
		if list = slices.DeleteFunc(list, func(at time.Time) bool { return now.Sub(at) >= portalDay }); len(list) == 0 {
			delete(s.Portal, id)
		} else {
			s.Portal[id] = list
		}
	}
}

// AddGap appends a gap; only the 16 newest are kept.
func (s *State) AddGap(from, to time.Time, reason deviceproto.Reason) {
	if to.Before(from) {
		to = from
	}
	s.Gaps = append(s.Gaps, deviceproto.Gap{From: deviceproto.NewTime(from), To: deviceproto.NewTime(to), Reason: reason})
	s.Gaps = s.Gaps[max(0, len(s.Gaps)-deviceproto.MaxGaps):]
}

// AddTamper appends an event; only the 16 newest are kept.
func (s *State) AddTamper(at time.Time, kind deviceproto.TamperKind) {
	s.Tamper = append(s.Tamper, deviceproto.Tamper{At: deviceproto.NewTime(at), Kind: kind})
	s.Tamper = s.Tamper[max(0, len(s.Tamper)-deviceproto.MaxTamper):]
}

// Limits of the removal code (5.12).
const (
	codeTries = 5
	codeSpan  = time.Hour
)

// CodeResult is the outcome of CheckCode.
type CodeResult uint8

// The outcomes.
const (
	CodeAccepted CodeResult = iota
	CodeNeeded              // none was given
	CodeWrong
	CodeLimited // 5 wrong ones within an hour; the code was not looked at
)

// CheckCode compares a removal code with policy.removalCodeHash. The caller stores the
// state afterwards, whatever the result is: a wrong code counts, also after a restart.
func (s *State) CheckCode(hash, code string, now time.Time) CodeResult {
	return checkCode(&s.CodeTries, hash, code, now)
}

// CheckPauseCode is CheckCode for a pause, which every local user may ask for. It counts for
// itself, or a user could use up the tries of the administrator who wants to remove the
// agent.
func (s *State) CheckPauseCode(hash, code string, now time.Time) CodeResult {
	return checkCode(&s.PauseTries, hash, code, now)
}

func checkCode(tries *[]time.Time, hash, code string, now time.Time) CodeResult {
	*tries = slices.DeleteFunc(*tries, func(at time.Time) bool { return now.Sub(at) >= codeSpan })
	switch {
	case code == "":
		return CodeNeeded
	case len(*tries) >= codeTries:
		return CodeLimited
	case !deviceproto.CheckRemovalCode(hash, code):
		*tries = append(*tries, now)
		return CodeWrong
	}
	*tries = nil
	return CodeAccepted
}

// ClockSetBack moves everything that seems to lie in the future to now, after the clock of
// the machine was corrected. A limit then ends in its usual time and not in years, and
// nobody gains tries or windows by turning the clock.
func (s *State) ClockSetBack(now time.Time) {
	limit := func(list []time.Time) {
		for i, at := range list {
			if at.After(now) {
				list[i] = now
			}
		}
	}
	limit(s.CodeTries)
	limit(s.PauseTries)
	for _, list := range s.Portal {
		limit(list)
	}
	if s.RevokedAt.After(now) {
		s.RevokedAt = now
	}
}
