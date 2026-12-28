package osdarwin

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/ee/agent/store"
)

type killed struct{}

// mac is a Mac as far as the agent asks it. It survives the death of the agent's process.
type mac struct {
	t         *testing.T
	location  string
	locations map[string]map[string][]string // the DNS servers of each service
	order     map[string][]service
	outputs   map[string]string // of the programs that only read
	steps     int
	killAt    int
	switched  int
	calls     []string
	refuses   string // the service that takes no servers
}

func newMac(t *testing.T) *mac {
	m := &mac{t: t, location: "Automatic", locations: map[string]map[string][]string{}, order: map[string][]service{}, outputs: map[string]string{}}
	m.place("Automatic", service{Name: "Wi-Fi", Device: "en0"}, service{Name: "USB 10/100/1000 LAN (2)", Device: "en5"}, service{Name: "Thunderbolt Bridge", Device: "bridge0", Off: true})
	m.locations["Automatic"]["USB 10/100/1000 LAN (2)"] = []string{"9.9.9.9", "2620:fe::fe"}
	return m
}

func (m *mac) place(name string, list ...service) {
	m.order[name], m.locations[name] = list, map[string][]string{}
	for _, s := range list {
		m.locations[name][s.Name] = nil
	}
}

func (m *mac) step() {
	if m.steps++; m.steps == m.killAt {
		panic(killed{})
	}
}

func (m *mac) run(_ context.Context, program string, args ...string) (string, error) {
	line := program + " " + strings.Join(args, " ")
	if program != networksetup {
		if out, ok := m.outputs[line]; ok {
			return out, nil
		}
		return "", errors.New("exit status 1")
	}
	m.calls = append(m.calls, args[0])
	services := m.locations[m.location]
	switch args[0] {
	case "-getcurrentlocation":
		return m.location + "\n", nil
	case "-listlocations":
		return strings.Join(slices.Sorted(maps.Keys(m.locations)), "\n") + "\n", nil
	case "-switchtolocation":
		m.switched++
		m.location = args[1]
		return "found it!\n", nil
	case "-listnetworkserviceorder":
		var b strings.Builder
		b.WriteString("An asterisk (*) denotes that a network service is disabled.\n")
		for i, s := range m.order[m.location] {
			n := fmt.Sprint(i + 1)
			if s.Off {
				n = "*"
			}
			fmt.Fprintf(&b, "(%s) %s\n(Hardware Port: %s, Device: %s)\n\n", n, s.Name, s.Name, s.Device)
		}
		return b.String(), nil
	case "-getdnsservers":
		have, ok := services[args[1]]
		if !ok {
			return "", errors.New("exit status 4")
		}
		if len(have) == 0 {
			return "There aren't any DNS Servers set on " + args[1] + ".\n", nil
		}
		return strings.Join(have, "\n") + "\n", nil
	case "-setdnsservers":
		if _, ok := services[args[1]]; !ok || args[1] == m.refuses {
			return "", errors.New("exit status 4")
		}
		m.step()
		services[args[1]] = nil
		if args[2] != empty {
			services[args[1]] = slices.Clone(args[2:])
		}
		m.step()
		return "", nil
	default:
		m.t.Fatalf("an unknown call: %s", line)
		return "", nil
	}
}

func (m *mac) clone() map[string]map[string][]string {
	out := map[string]map[string][]string{}
	for l, s := range m.locations {
		out[l] = maps.Clone(s)
	}
	return out
}

type steppingJournal struct {
	platform.Journal
	m *mac
}

func (j steppingJournal) Add(e platform.JournalEntry) error {
	j.m.step()
	defer j.m.step()
	return j.Journal.Add(e)
}

func (j steppingJournal) Remove() error {
	j.m.step()
	defer j.m.step()
	return j.Journal.Remove()
}

func journalIn(dir string) platform.Journal { return store.New(dir).Journal() }

func TestSteerAndRelease(t *testing.T) {
	m, dir := newMac(t), t.TempDir()
	before := m.clone()
	x := &table{run: m.run, journal: journalIn(dir)}
	if err := x.steer(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"Wi-Fi": {"127.0.0.1"}, "USB 10/100/1000 LAN (2)": {"127.0.0.1"}, "Thunderbolt Bridge": nil}
	if !reflect.DeepEqual(m.locations["Automatic"], want) {
		t.Errorf("%v", m.locations)
	}
	m.steps = 0
	if err := x.steer(t.Context()); err != nil || m.steps != 0 {
		t.Errorf("a second call changed something: %d steps, %v", m.steps, err)
	}
	if x.disturbed(t.Context()) {
		t.Error("nobody has changed anything")
	}
	// Somebody enters another server. The agent puts its own back, and the server from
	// before the installation returns in the end.
	m.locations["Automatic"]["USB 10/100/1000 LAN (2)"] = []string{"1.1.1.1"}
	if !x.disturbed(t.Context()) {
		t.Error("the change was not noticed")
	}
	if err := x.steer(t.Context()); err != nil || !reflect.DeepEqual(m.locations["Automatic"], want) {
		t.Errorf("%v, %v", m.locations, err)
	}
	// A new process does the rest.
	if err := (&table{run: m.run, journal: journalIn(dir)}).release(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(m.locations, before) || m.switched != 0 {
		t.Errorf("%v", m.locations)
	}
	if err := x.release(t.Context()); err != nil {
		t.Error(err)
	}
}

// TestReleaseOfTheOthers: one service cannot be restored. The others get their servers back
// all the same: the Mac would have no DNS for something that does not concern them.
// TestReleaseWithoutTheJournal: the journal is lost, or was damaged and set aside. No
// service may stay with a server that nobody runs any more.
func TestReleaseWithoutTheJournal(t *testing.T) {
	m := newMac(t)
	before := m.clone()
	dir := t.TempDir()
	if err := (&table{run: m.run, journal: journalIn(dir)}).steer(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "journal.json")); err != nil {
		t.Fatal(err)
	}
	if err := (&table{run: m.run, journal: journalIn(dir)}).release(t.Context()); err != nil {
		t.Fatal(err)
	}
	// What the owner had entered by hand is lost with the journal.
	want := before
	want["Automatic"]["USB 10/100/1000 LAN (2)"] = nil
	if !reflect.DeepEqual(m.locations, want) {
		t.Fatalf("after the release: %v", m.locations)
	}
}

func TestReleaseOfTheOthers(t *testing.T) {
	for _, bad := range []string{"Wi-Fi", "USB 10/100/1000 LAN (2)"} {
		m, dir := newMac(t), t.TempDir()
		before := m.clone()
		if err := (&table{run: m.run, journal: journalIn(dir)}).steer(t.Context()); err != nil {
			t.Fatal(err)
		}
		m.refuses = bad
		if err := (&table{run: m.run, journal: journalIn(dir)}).release(t.Context()); err == nil || !strings.Contains(err.Error(), bad) {
			t.Errorf("%s: release hides it: %v", bad, err)
		}
		for name, servers := range m.locations["Automatic"] {
			if name != bad && !slices.Equal(servers, before["Automatic"][name]) {
				t.Errorf("%s keeps the servers of %s: %v", bad, name, servers)
			}
		}
		// The next one does the rest.
		m.refuses = ""
		if err := (&table{run: m.run, journal: journalIn(dir)}).release(t.Context()); err != nil || !reflect.DeepEqual(m.locations, before) || len(journalIn(dir).Entries()) != 0 {
			t.Errorf("%s: afterwards %v, %v", bad, m.locations, err)
		}
	}
}

func TestReleaseKeepsWhatOthersChanged(t *testing.T) {
	m := newMac(t)
	x := &table{run: m.run, journal: journalIn(t.TempDir())}
	if err := x.steer(t.Context()); err != nil {
		t.Fatal(err)
	}
	m.locations["Automatic"]["Wi-Fi"] = []string{"1.1.1.1"}
	if err := x.release(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := m.locations["Automatic"]["Wi-Fi"]; !slices.Equal(got, []string{"1.1.1.1"}) {
		t.Errorf("%v", got)
	}
}

func TestServiceGetsAnotherName(t *testing.T) {
	for _, again := range []bool{false, true} { // whether the agent looks once more before it goes
		m := newMac(t)
		x := &table{run: m.run, journal: journalIn(t.TempDir())}
		if err := x.steer(t.Context()); err != nil {
			t.Fatal(err)
		}
		m.order["Automatic"][1].Name = "Office"
		m.locations["Automatic"]["Office"] = m.locations["Automatic"]["USB 10/100/1000 LAN (2)"]
		delete(m.locations["Automatic"], "USB 10/100/1000 LAN (2)")
		if again {
			if err := x.steer(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		if err := x.release(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := m.locations["Automatic"]["Office"]; !slices.Equal(got, []string{"9.9.9.9", "2620:fe::fe"}) {
			t.Errorf("again %v: %v", again, got)
		}
	}
}

func TestAnotherLocation(t *testing.T) {
	m := newMac(t)
	m.place("Office", service{Name: "Wi-Fi", Device: "en0"})
	m.locations["Office"]["Wi-Fi"] = []string{"10.0.0.1"}
	m.place("Gone", service{Name: "Wi-Fi", Device: "en0"})
	before := m.clone()
	x := &table{run: m.run, journal: journalIn(t.TempDir())}
	for _, l := range []string{"Automatic", "Gone", "Office"} {
		m.location = l
		if err := x.steer(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	delete(m.locations, "Gone")
	delete(before, "Gone")
	if err := x.release(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(m.locations, before) || m.location != "Office" {
		t.Errorf("in %s: %v", m.location, m.locations)
	}
}

// TestKilledAtEveryStep: the process ends at any step; a new one brings everything back
// (gate DG6).
func TestKilledAtEveryStep(t *testing.T) {
	for at := 1; ; at++ {
		m, dir := newMac(t), t.TempDir()
		before := m.clone()
		m.killAt = at
		dead := func() (dead bool) {
			defer func() {
				if r := recover(); r != nil {
					if _, ok := r.(killed); !ok {
						panic(r)
					}
					dead = true
				}
			}()
			x := &table{run: m.run, journal: steppingJournal{journalIn(dir), m}}
			if err := errors.Join(x.steer(t.Context()), x.release(t.Context())); err != nil {
				t.Fatal(err)
			}
			return false
		}()
		if !dead {
			if at < 12 {
				t.Fatalf("only %d steps", at)
			}
			return
		}
		m.killAt = 0
		if err := (&table{run: m.run, journal: journalIn(dir)}).release(t.Context()); err != nil {
			t.Fatalf("step %d: %v", at, err)
		}
		if !reflect.DeepEqual(m.locations, before) {
			t.Errorf("step %d left %v", at, m.locations)
		}
	}
}

func TestJournalOfOthers(t *testing.T) {
	m, j := newMac(t), journalIn(t.TempDir())
	x := &table{run: m.run, journal: j}
	// A changed journal cannot bring anything but addresses to the program.
	if err := j.Add(platform.JournalEntry{Kind: kindService, Undo: []byte(`{"location":"Automatic","service":"Wi-Fi","device":"en0","servers":["-x","1.1.1.1","a b"]}`)}); err != nil {
		t.Fatal(err)
	}
	m.locations["Automatic"]["Wi-Fi"] = []string{"127.0.0.1"}
	if err := x.release(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := m.locations["Automatic"]["Wi-Fi"]; !slices.Equal(got, []string{"1.1.1.1"}) {
		t.Errorf("%q", got)
	}
	if err := j.Add(platform.JournalEntry{Kind: kindService, Undo: []byte(`{"x":1}`)}); err != nil {
		t.Fatal(err)
	}
	if err := x.release(t.Context()); err != nil {
		t.Errorf("a damaged entry: %v", err)
	}
	if err := j.Add(platform.JournalEntry{Kind: "from_the_future", Undo: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if err := x.release(t.Context()); err == nil || len(j.Entries()) != 1 {
		t.Errorf("an unknown change was dropped: %v", err)
	}
}

func TestLook(t *testing.T) {
	m := newMac(t)
	m.outputs = map[string]string{
		scutil + " --dns":           resolversText,
		ipconfig + " getpacket en0": leaseText, routeProgram + " -n get default": routeText,
		arp + " -n 192.168.1.1": "? (192.168.1.1) at a4:91:b1:0:1:2 on en0 ifscope [ethernet]\n",
	}
	x := &table{run: m.run, journal: journalIn(t.TempDir())}
	cards := []card{{1, "lo0"}, {4, "en0"}, {7, "en5"}, {9, "awdl0"}, {11, "utun0"}, {20, "utun4"}}
	fresh, err := look(t.Context(), m.run, x, cards)
	if err != nil {
		t.Fatal(err)
	}
	at := func(list ...string) (out []netip.AddrPort) {
		for _, a := range list {
			out = append(out, netip.AddrPortFrom(netip.MustParseAddr(a), 53))
		}
		return out
	}
	want := []platform.Link{
		{Index: 4, Name: "en0", Default: true, Resolvers: at("192.168.1.1", "192.168.1.2"), Suffixes: []string{"lan", "home.example"}},
		{Index: 7, Name: "en5", Resolvers: at("9.9.9.9", "2620:fe::fe")},
		{Index: 20, Name: "utun4", Kind: platform.LinkVPN, Resolvers: at("10.0.0.1"), Suffixes: []string{"corp.example"}},
	}
	if !reflect.DeepEqual(fresh.Links, want) {
		t.Errorf("got  %+v\nwant %+v", fresh.Links, want)
	}
	if len(fresh.ID) != 32 {
		t.Errorf("ID %q", fresh.ID)
	}
	// Steering changes nothing of it.
	if err := x.steer(t.Context()); err != nil {
		t.Fatal(err)
	}
	m.outputs[scutil+" --dns"] = strings.ReplaceAll(resolversText, "192.168.1.", "127.0.0.")
	if got, err := look(t.Context(), m.run, x, cards); err != nil || !reflect.DeepEqual(got, fresh) {
		t.Errorf("while steered: %+v, %v", got, err)
	}
	// Another gateway with the same address is another network.
	m.outputs[arp+" -n 192.168.1.1"] = "? (192.168.1.1) at 0:1:2:3:4:5 on en0"
	if got, _ := look(t.Context(), m.run, x, cards); got.ID == fresh.ID {
		t.Error("two networks have the same ID")
	}
	delete(m.outputs, routeProgram+" -n get default")
	if got, _ := look(t.Context(), m.run, x, cards); got.ID != "" {
		t.Error("an ID without a network")
	}
}

// TestLookIPv6Only: a network without IPv4 names its server only by DHCPv6 and in its
// router advertisements. While the agent is steered, that is all there is to see.
func TestLookIPv6Only(t *testing.T) {
	m := newMac(t)
	m.outputs = map[string]string{
		scutil + " --dns":                         "DNS configuration\n\nresolver #1\n  nameserver[0] : 127.0.0.1\n  flags    : Request A records\n",
		ipconfig + " getv6packet en0":             v6PacketText,
		ipconfig + " getra en0":                   advertText,
		routeProgram + " -n get default":          "   route to: default\n    gateway: 192.0.0.1\n  interface: en0\n",
		routeProgram + " -n get -inet6 default":   "   route to: default\n    gateway: fe80::98e8:59ff:fe06:6464%en0\n  interface: en0\n",
		ndp + " -n fe80::98e8:59ff:fe06:6464%en0": "Neighbor                        Linklayer Address  Netif Expire    St Flgs Prbs\nfe80::98e8:59ff:fe06:6464%en0   9a:e8:59:6:64:64     en0 19s       R  R\n",
	}
	x := &table{run: m.run, journal: journalIn(t.TempDir())}
	if err := x.steer(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, err := look(t.Context(), m.run, x, []card{{1, "lo0"}, {15, "en0"}})
	if err != nil {
		t.Fatal(err)
	}
	var resolvers []string
	for _, l := range got.Links {
		if l.Name == "en0" && l.Default {
			for _, r := range l.Resolvers {
				resolvers = append(resolvers, r.String())
			}
		}
	}
	want := []string{"[fe80::98e8:59ff:fe06:6464]:53", "[2001:db8::53]:53", "[2001:db8::1]:53"}
	if !slices.Equal(resolvers, want) {
		t.Errorf("resolvers of en0 = %v, want %v (links %+v)", resolvers, want, got.Links)
	}
	// Every such network has the IPv4 gateway 192.0.0.1. Another phone is another network,
	// and so is the same router with another DHCPv6 server.
	if len(got.ID) != 32 {
		t.Fatalf("ID %q", got.ID)
	}
	m.outputs[ndp+" -n fe80::98e8:59ff:fe06:6464%en0"] = "fe80::98e8:59ff:fe06:6464%en0   2:0:0:0:0:1     en0 19s       R  R\n"
	if other, _ := look(t.Context(), m.run, x, []card{{15, "en0"}}); other.ID == got.ID || other.ID == "" {
		t.Errorf("two phones have the ID %q", other.ID)
	}
	delete(m.outputs, ndp+" -n fe80::98e8:59ff:fe06:6464%en0")
	noRouter, _ := look(t.Context(), m.run, x, []card{{15, "en0"}})
	m.outputs[ipconfig+" getv6packet en0"] = strings.Replace(v6PacketText, "fa:c8:a5:b6:b5:86", "fa:c8:a5:b6:b5:87", 1)
	if other, _ := look(t.Context(), m.run, x, []card{{15, "en0"}}); other.ID == noRouter.ID {
		t.Error("two DHCPv6 servers make one network")
	}
	// Without an IPv6 route the translator's gateway is all there is.
	delete(m.outputs, routeProgram+" -n get -inet6 default")
	if only, _ := look(t.Context(), m.run, x, []card{{15, "en0"}}); only.ID == "" || !slices.ContainsFunc(only.Links, func(l platform.Link) bool { return l.Name == "en0" && l.Default }) {
		t.Errorf("without an IPv6 route: %+v", only)
	}
}
