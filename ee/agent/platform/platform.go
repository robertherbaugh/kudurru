// Package platform is the only thing the agent's core knows about an operating
// system: the interface OS, its types, and the findings of the diagnosis. The packages
// oslinux, oswin and osdarwin implement it, each with
//
//	func New(platform.Options) (platform.OS, error)
//
// in files for its system only, and package fake implements it in memory for tests.
//
// An implementation follows dev-docs/device-agent.md 11.10: names, addresses and
// suffixes that come from the network, a VPN or the server are parsed before they
// reach a file, the registry, D-Bus or an argument; a value that does not parse is
// dropped. Programs of the system are started only from a fixed list, by absolute
// path, with an argument list and an empty environment.
package platform

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/netip"
)

// ErrNotSupported is the error of New for a system, or a version of one, on which the
// agent cannot run.
var ErrNotSupported = errors.New("not supported")

// ErrStrict is wrapped by an error of Steer that left the steering itself in force: only
// Target.Strict could not be set up. The status then says strict: failed.
var ErrStrict = errors.New("strict mode is not in force")

// Options configures New.
type Options struct {
	// StateDir is the agent's state folder (11.8). Empty is the folder of the system;
	// tests use another one.
	StateDir string
	// Journal keeps the changes of Steer. It is required for Steer and Release; a
	// command that calls neither may leave it nil.
	Journal Journal
	// Logger is for server addresses, links and errors. Never a query name, a Wi-Fi
	// name, a credential or a link. nil means slog.Default.
	Logger *slog.Logger
}

// OS is the operating system. All methods are safe for concurrent use, except that the
// engine calls Steer and Release from one goroutine only.
type OS interface {
	// Network reports the links, their resolvers and the domains of VPNs. It reads
	// the state of the system and never resolves a name.
	Network(ctx context.Context) (Network, error)
	// Events delivers changes until Close, which closes the channel. Changes of one
	// kind within 250 ms are one event. A reader that is late misses none: an event
	// that waits stands for all that follow.
	Events() <-chan Event

	// Steer makes the system use t.Stub for all names. It writes the previous value
	// to the journal before each change. It is idempotent and repairs only what is
	// missing or was changed by others; a call with another Target changes the
	// difference. It never overwrites a rule of a management system: it then leaves
	// that rule, returns an error, and Findings names the program.
	Steer(ctx context.Context, t Target) error
	// Release undoes the journal in reverse and removes each entry after its undo. It
	// restores only what still holds the agent's value. It is idempotent and works
	// offline, in a new process and after a crash. Without an entry it looks for what
	// bears the name of the agent, or its address: the journal may have been lost.
	Release(ctx context.Context) error
	// Flush empties the DNS cache of the system.
	Flush(ctx context.Context) error
	// Listen opens the address of the stub for UDP and TCP, for this process alone:
	// on a system without privileged ports (Windows) it binds exclusively (12). Every
	// error means that the address is not usable; the core then tries another one and
	// asks Findings who holds it. ListenLoopback does the common part.
	Listen(ctx context.Context, at netip.AddrPort) (net.PacketConn, net.Listener, error)
	// Dial opens a socket on the link with this index, 0 for any, that neither
	// steering nor Target.Strict affects. network is "udp" or "tcp", optionally with 4
	// or 6. It takes an address and no name, because the agent itself is the resolver.
	Dial(ctx context.Context, link int, network string, to netip.AddrPort) (net.Conn, error)

	// Seal protects a secret for storage on this machine (Windows: DPAPI, machine
	// scope); Open reverses it. Where file rights are the protection, both return
	// their argument.
	Seal(plain []byte) ([]byte, error)
	Open(sealed []byte) ([]byte, error)
	// MachineID returns the identity that the system gave this installation. It leaves
	// the machine only through deviceproto.MachineHash.
	MachineID() (string, error)
	// Facts returns what the system says about itself.
	Facts() Facts

	// InstallProgram copies the program file src, the running agent, to the program
	// folder of the system and returns the path that the service is registered with
	// (11.10, rule 1). It fails, and leaves nothing behind, unless the folder and
	// every folder above it can be written only by root, or by SYSTEM,
	// Administrators and TrustedInstaller. src already in that place is a success. The
	// caller never registers any other path.
	InstallProgram(src string) (dst string, err error)
	// PrepareState creates Options.StateDir with its owner and rights before the first
	// file is written (11.10, rule 2). It refuses a folder that is a link or a reparse
	// point, or that belongs to somebody else, and corrects the rights of its own.
	PrepareState() error

	// Findings diagnoses the system for status and doctor: what holds port 53, which
	// program handles DNS, what blocks the stub. An empty list means that nothing is
	// wrong.
	Findings(ctx context.Context) []Finding
	// Close ends Events and frees what the process holds. It does not call Release: a
	// closed group stays steered while the service restarts.
	Close() error
}

// Facts describe the machine to its own server and tell one start of it from another.
type Facts struct {
	// Hostname is the name of the machine as its user knows it.
	Hostname string
	// OSVersion is 1 to 64 printable ASCII characters, such as "10.0.26200".
	OSVersion string
	// BootID changes with every start of the system; empty when the system has none.
	// With it a killed agent is told apart from a power cut (5.11, agent_killed).
	BootID string
}

// ListenLoopback opens at for UDP and TCP through lc, both or none. An adapter that
// needs a socket option sets lc.Control.
func ListenLoopback(ctx context.Context, lc *net.ListenConfig, at netip.AddrPort) (net.PacketConn, net.Listener, error) {
	if !at.Addr().IsLoopback() {
		return nil, nil, errors.New("the stub listens on loopback addresses only")
	}
	pc, err := lc.ListenPacket(ctx, "udp", at.String())
	if err != nil {
		return nil, nil, err
	}
	l, err := lc.Listen(ctx, "tcp", at.String())
	if err != nil {
		return nil, nil, errors.Join(err, pc.Close())
	}
	return pc, l, nil
}

// Network is the state of the network at one moment.
type Network struct {
	// ID tells networks apart: a hash of the address and hardware address of the
	// gateway and of the DHCP server. Empty while offline. It never leaves the
	// machine, not even in a diagnosis bundle.
	ID string
	// Links are the links that are up. The agent's own link and the address of its
	// stub are never among them.
	Links []Link
}

// Link is one network interface.
type Link struct {
	Index   int
	Name    string
	Kind    LinkKind
	Default bool // it carries a default route
	// Resolvers are the DNS servers of the link as the network or the VPN announced
	// them, also while the system is steered to the stub.
	Resolvers []netip.AddrPort
	// Suffixes are the domains that the link wants for itself, in lower case without
	// the last dot. "" claims every name.
	Suffixes []string
}

// LinkKind is what a link is.
type LinkKind uint8

// The kinds of links.
const (
	LinkPhysical LinkKind = iota // Ethernet, Wi-Fi, a modem
	LinkVPN                      // a tunnel of a VPN client
	LinkVirtual                  // containers, virtual machines, bridges
)

// String returns the name for logs and the diagnosis.
func (k LinkKind) String() string {
	switch k {
	case LinkPhysical:
		return "physical"
	case LinkVPN:
		return "vpn"
	case LinkVirtual:
		return "virtual"
	default:
		return "unknown"
	}
}

// Event says that something changed; the engine then asks Network or Steer again.
type Event struct{ Kind EventKind }

// EventKind is what changed.
type EventKind uint8

// The kinds of events.
const (
	EventNetwork  EventKind = iota + 1 // a link, address, route or resolver
	EventWake                          // the machine woke up
	EventSteering                      // somebody changed what Steer had set
	EventPolicy                        // the managed policy (11.8)
)

// String returns the name for logs.
func (k EventKind) String() string {
	switch k {
	case EventNetwork:
		return "network"
	case EventWake:
		return "wake"
	case EventSteering:
		return "steering"
	case EventPolicy:
		return "policy"
	default:
		return "unknown"
	}
}

// Target is how the system shall resolve names.
type Target struct {
	// Stub is the address the agent listens on.
	Stub netip.AddrPort
	// Sticky keeps the steering over a crash and a reboot (closed groups). Without it
	// the network's DNS returns by itself wherever the system allows that.
	Sticky bool
	// KeepSuffix are the domains that may stay on the link that announced them; the
	// core decides them by the order of 11.4.
	KeepSuffix []string
	// Strict refuses UDP and TCP to ports 53 and 853 of other servers for every
	// program but the agent.
	Strict bool
}

// Journal is the durable list of what has to be undone. Package store implements it
// over one file in the state folder.
type Journal interface {
	// Entries returns the present entries, oldest first.
	Entries() []JournalEntry
	// Add appends an entry. It returns only when the entry survives a power cut; so
	// the change it describes is made afterwards.
	Add(JournalEntry) error
	// Remove takes the newest entry away, after its undo.
	Remove() error
}

// JournalEntry is one change with what is needed to undo it.
type JournalEntry struct {
	// Kind names the undo step, for example "resolvconf", "link_domains", "nft",
	// "nrpt_local", "nrpt_gp" or "networksetup". A Kind that this release does not
	// know stays in the journal and makes Release return an error.
	Kind string `json:"kind"`
	// Undo is the previous value, in a form that only the adapter knows. Its content
	// is data that was foreign before: it is checked again when it is read.
	Undo json.RawMessage `json:"undo"`
}
