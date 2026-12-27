package oswin

import "net/netip"

// The filters of the Windows Filtering Platform. This file says which there are;
// wfp_windows.go hands them to Windows. They sit in a layer of their own in front of the
// filters of all others. They belong to a session of this process and are gone with it, so
// a killed agent leaves nothing behind and the journal needs no entry for them.

// layer is the moment at which Windows asks a filter.
type layer uint8

const (
	connect4 layer = iota // an application opens a connection or sends a first datagram
	connect6
	accept4 // an application receives one
)

// filter is about UDP and TCP. It matches what fits to all its fields; an empty field fits to everything. The one
// with the highest weight decides.
type filter struct {
	Name        string
	Layer       layer
	Weight      uint64
	Permit      bool
	Hard        bool // no filter of another program can overrule it
	Agent       bool // only this program file, and only when LocalSystem runs it
	Remote      netip.Prefix
	Local       netip.Prefix
	LocalPort   uint16
	RemotePorts []uint16
}

// loopback is where the stub listens; nothing on the network has these addresses.
var (
	loopback4 = netip.MustParsePrefix("127.0.0.0/8")
	loopback6 = netip.MustParsePrefix("::1/128")
)

// reachStub keeps the way to the stub open when a VPN blocks all DNS outside of its tunnel.
var reachStub = []filter{
	{Name: "Kudurru Agent: DNS to this computer", Layer: connect4, Weight: 40, Permit: true, Hard: true, Remote: loopback4, RemotePorts: []uint16{53}},
	{Name: "Kudurru Agent: DNS from this computer", Layer: accept4, Weight: 40, Permit: true, Hard: true, Local: loopback4, Remote: loopback4, LocalPort: 53},
}

// strictMode refuses plain DNS and DNS over TLS to other computers. The agent itself is
// exempt, by its file and its account: any user can start the same file (12). Its permit
// is not hard, so a firewall of the owner still counts.
var strictMode = []filter{
	{Name: "Kudurru Agent: its own DNS", Layer: connect4, Weight: 30, Permit: true, Agent: true, RemotePorts: []uint16{53, 853}},
	{Name: "Kudurru Agent: its own DNS", Layer: connect6, Weight: 30, Permit: true, Agent: true, RemotePorts: []uint16{53, 853}},
	{Name: "Kudurru Agent: resolvers on this computer", Layer: connect4, Weight: 20, Permit: true, Remote: loopback4, RemotePorts: []uint16{53, 853}},
	{Name: "Kudurru Agent: resolvers on this computer", Layer: connect6, Weight: 20, Permit: true, Remote: loopback6, RemotePorts: []uint16{53, 853}},
	{Name: "Kudurru Agent: no other DNS", Layer: connect4, Weight: 10, Hard: true, RemotePorts: []uint16{53, 853}},
	{Name: "Kudurru Agent: no other DNS", Layer: connect6, Weight: 10, Hard: true, RemotePorts: []uint16{53, 853}},
}
