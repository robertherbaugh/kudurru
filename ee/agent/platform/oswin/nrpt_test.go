package oswin

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/ee/agent/store"
)

// killed is the panic with which a test ends the process at a step.
type killed struct{}

// memory is the registry and the DNS client of Windows as far as the rules need them. It
// survives the death of the agent's process.
type memory struct {
	places map[place]map[string]rule // a missing place is a missing key
	client map[string]string         // what the DNS client has read: rule and place to servers
	mute   bool                      // it does not tell the life of a key
	admin  bool                      // the process is not the system account, so it hides the group policy
	hidden map[string]rule           // the place of the group policy meanwhile
	fail   error
	deaf   error // the DNS client cannot be told
	steps  int
	killAt int
}

func newMemory() *memory { return &memory{places: map[place]map[string]rule{}} }

func (m *memory) step() {
	if m.steps++; m.steps == m.killAt {
		panic(killed{})
	}
}

func (m *memory) read(at place) (rules, error) {
	if m.fail != nil {
		return rules{}, m.fail
	}
	if at == policy {
		m.settle()
	}
	keys, exists := m.places[at]
	r := rules{exists: exists}
	for _, id := range slices.Sorted(maps.Keys(keys)) {
		k := keys[id]
		if m.mute {
			k.Life = lifeUnknown
		}
		r.list = append(r.list, k)
	}
	return r, nil
}

func (m *memory) write(at place, r rule) error {
	m.step()
	if m.places[at] == nil {
		m.places[at] = map[string]rule{}
	}
	if old, found := m.places[at][r.ID]; found {
		r.Life = old.Life // as RegCreateKeyEx does with a key that exists
	}
	m.places[at][r.ID] = r
	m.step()
	return nil
}

func (m *memory) remove(at place, id string) error {
	m.step()
	delete(m.places[at], id)
	m.step()
	return nil
}

func (m *memory) removeEmpty(at place) error {
	m.step()
	if len(m.places[at]) == 0 {
		delete(m.places, at)
	}
	m.step()
	return nil
}

func (m *memory) tell(at place) error {
	if m.deaf != nil {
		return m.deaf
	}
	if at == policy && m.admin {
		if m.hidden != nil && m.places[policy] != nil {
			return errors.New("the name is taken")
		}
		if m.hidden == nil && m.places[policy] != nil {
			m.hidden = m.places[policy]
			delete(m.places, policy)
		}
		m.step()
		m.load()
		m.step()
		m.settle()
		return nil
	}
	// Seen on Windows Server 2025: with a place of the group policy, even an empty one, only
	// a message about the group policy counts.
	if _, exists := m.places[policy]; !exists || at == policy {
		m.load()
	}
	m.step()
	return nil
}

func (m *memory) settle() {
	if m.hidden != nil && m.places[policy] == nil {
		m.places[policy] = m.hidden
	}
	m.hidden = nil
}

// load is the DNS client that reads the rules.
func (m *memory) load() {
	m.client = map[string]string{}
	at := local
	if _, exists := m.places[policy]; exists {
		at = policy
	}
	for id, r := range m.places[at] {
		m.client[id] = r.Servers
	}
}

func (m *memory) reboot() {
	for at, keys := range m.places {
		maps.DeleteFunc(keys, func(_ string, r rule) bool { return r.Life == lifeBoot })
		m.places[at] = keys
	}
	m.load()
}

func (m *memory) clone() map[place]map[string]rule {
	out := map[place]map[string]rule{}
	for at, keys := range m.places {
		out[at] = maps.Clone(keys)
	}
	return out
}

func journalIn(dir string) *store.Journal { return store.New(dir).Journal() }

var (
	stubAddr = netip.MustParseAddr("127.0.0.55")
	vpnRule  = rule{ID: "{11111111-0000-0000-0000-000000000001}", Names: []string{".corp.example"}, Servers: "10.0.0.1", Options: 8, Version: 2, Life: lifeEver}
	allRule  = rule{ID: "{11111111-0000-0000-0000-000000000002}", Names: []string{"."}, Servers: "10.0.0.2", Options: 8, Version: 2, Title: "Corporate DNS", Life: lifeEver}
)

func TestSteerWritesTheRule(t *testing.T) {
	for _, sticky := range []bool{false, true} {
		m := newMemory()
		x := &table{reg: m, journal: journalIn(t.TempDir())}
		if err := x.steer(stubAddr, sticky); err != nil {
			t.Fatal(err)
		}
		want := rule{ID: ruleID, Names: []string{"."}, Servers: "127.0.0.55", Options: 8, Version: 2, Title: "Kudurru Agent", Life: lifeBoot}
		if sticky {
			want.Life = lifeEver
		}
		if got := m.places[local][ruleID]; !reflect.DeepEqual(got, want) {
			t.Errorf("sticky %v: %+v", sticky, got)
		}
		if _, exists := m.places[policy]; exists {
			t.Error("the agent made a key of the group policy")
		}
		// Nothing is written twice: the DNS client would drop its cache each time.
		m.steps = 0
		if err := x.steer(stubAddr, sticky); err != nil || m.steps != 0 {
			t.Errorf("a second call: %d steps, %v", m.steps, err)
		}
		m.reboot()
		if _, left := m.places[local][ruleID]; left != sticky {
			t.Errorf("sticky %v: after a reboot the rule is there: %v", sticky, left)
		}
	}
}

// TestSteerTellsTheClient: a process that ended between the rule and the message to the
// DNS client leaves a rule that nobody follows; the next one sends the message.
func TestSteerTellsTheClient(t *testing.T) {
	m, dir := newMemory(), t.TempDir()
	if err := (&table{reg: m, journal: journalIn(dir)}).steer(stubAddr, true); err != nil {
		t.Fatal(err)
	}
	m.client = nil
	if err := (&table{reg: m, journal: journalIn(dir)}).steer(stubAddr, true); err != nil {
		t.Fatal(err)
	}
	if m.client[ruleID] != "127.0.0.55" {
		t.Error("the DNS client does not know the rule")
	}
}

func TestSteerFollowsTheTarget(t *testing.T) {
	for _, mute := range []bool{false, true} {
		m := newMemory()
		m.mute = mute
		dir := t.TempDir()
		x := &table{reg: m, journal: journalIn(dir)}
		steer := func(addr string, sticky bool) {
			t.Helper()
			if err := x.steer(netip.MustParseAddr(addr), sticky); err != nil {
				t.Fatal(err)
			}
			got, life := m.places[local][ruleID], lifeBoot
			if sticky {
				life = lifeEver
			}
			if got.Servers != addr || got.Life != life || m.client[ruleID] != addr {
				t.Fatalf("mute %v: rule %+v, client %v", mute, got, m.client)
			}
			if x.disturbed() {
				t.Fatal("its own change disturbs it")
			}
		}
		steer("127.0.0.55", false)
		steer("127.0.0.56", false)
		steer("127.0.0.56", true)
		steer("127.0.0.55", false)
		if n := len(x.journal.Entries()); n != 1 {
			t.Errorf("%d entries in the journal", n)
		}
		// A new process does not know what the old one wrote.
		x = &table{reg: m, journal: journalIn(dir)}
		steer("127.0.0.55", true)
		if err := x.release(); err != nil || len(m.places) != 0 || len(m.client) != 0 {
			t.Errorf("release: %v, %v", m.places, err)
		}
	}
}

func TestSteerWithGroupPolicy(t *testing.T) {
	m := newMemory()
	m.places[policy] = map[string]rule{vpnRule.ID: vpnRule}
	before := m.clone()
	x := &table{reg: m, journal: journalIn(t.TempDir())}
	if err := x.steer(stubAddr, false); err != nil {
		t.Fatal(err)
	}
	if m.places[policy][ruleID].Servers != "127.0.0.55" || m.places[local][ruleID].Servers != "127.0.0.55" {
		t.Fatalf("rules: %+v", m.places)
	}
	if m.client[ruleID] == "" || m.client[vpnRule.ID] == "" {
		t.Errorf("the client knows %v", m.client)
	}
	if got := x.others(); len(got) != 1 || got[0].ID != vpnRule.ID {
		t.Errorf("others: %+v", got)
	}
	if err := x.release(); err != nil || !reflect.DeepEqual(m.places, before) {
		t.Errorf("release left %+v, %v", m.places, err)
	}

	// The policy ends while the agent runs. Nothing may be left that switches local rules off.
	if err := x.steer(stubAddr, false); err != nil {
		t.Fatal(err)
	}
	delete(m.places[policy], vpnRule.ID)
	if err := x.release(); err != nil || len(m.places) != 0 {
		t.Errorf("release left %+v, %v", m.places, err)
	}

	// An empty key that was there before stays.
	m.places[policy] = map[string]rule{}
	if err := errors.Join(x.steer(stubAddr, false), x.release()); err != nil || len(m.places) != 1 {
		t.Errorf("release left %+v, %v", m.places, err)
	}
}

// TestForeignCatchAll: a rule of somebody else for every name is not overwritten, and the
// agent does not stay beside it.
func TestForeignCatchAll(t *testing.T) {
	for _, at := range []place{local, policy} {
		m := newMemory()
		x := &table{reg: m, journal: journalIn(t.TempDir())}
		if err := x.steer(stubAddr, true); err != nil {
			t.Fatal(err)
		}
		if m.places[at] == nil {
			m.places[at] = map[string]rule{}
		}
		m.places[at][allRule.ID] = allRule
		if !x.disturbed() {
			t.Error("nobody noticed the other rule")
		}
		var f *foreignRule
		if err := x.steer(stubAddr, true); !errors.As(err, &f) || f.Title != "Corporate DNS" {
			t.Fatalf("steer: %v", err)
		}
		if !reflect.DeepEqual(m.places[at][allRule.ID], allRule) || m.places[local][ruleID].ID != "" || m.places[policy][ruleID].ID != "" || len(x.journal.Entries()) != 0 {
			t.Errorf("rules: %+v", m.places)
		}
		if got := x.owner(); got == nil || got.Title != "Corporate DNS" {
			t.Errorf("owner: %v", got)
		}
		delete(m.places, at)
		if err := x.steer(stubAddr, true); err != nil || x.owner() != nil {
			t.Errorf("afterwards: %v", err)
		}
	}
	// A local rule does not count while the group policy has some.
	m := newMemory()
	m.places[local] = map[string]rule{allRule.ID: allRule}
	m.places[policy] = map[string]rule{vpnRule.ID: vpnRule}
	x := &table{reg: m, journal: journalIn(t.TempDir())}
	if err := x.steer(stubAddr, false); err != nil {
		t.Error(err)
	}
}

func TestDisturbed(t *testing.T) {
	m := newMemory()
	x := &table{reg: m, journal: journalIn(t.TempDir())}
	if x.disturbed() {
		t.Error("nothing is set up")
	}
	for name, change := range map[string]func(){
		"removed":       func() { delete(m.places[local], ruleID) },
		"other server":  func() { r := m.places[local][ruleID]; r.Servers = "192.0.2.1"; m.places[local][ruleID] = r },
		"other names":   func() { r := m.places[local][ruleID]; r.Names = []string{".example"}; m.places[local][ruleID] = r },
		"group policy":  func() { m.places[policy] = map[string]rule{vpnRule.ID: vpnRule} },
		"rule for all":  func() { m.places[local][allRule.ID] = allRule },
		"key destroyed": func() { delete(m.places, local) },
	} {
		if err := x.steer(stubAddr, false); err != nil || x.disturbed() {
			t.Fatalf("before %q: %v", name, err)
		}
		change()
		if !x.disturbed() {
			t.Errorf("%s: nobody noticed", name)
		}
		m.places = map[place]map[string]rule{}
	}
	m.places[local] = map[string]rule{vpnRule.ID: vpnRule}
	if err := x.steer(stubAddr, false); err != nil || x.disturbed() {
		t.Errorf("a rule for some names disturbs: %v", err)
	}
	m.fail = errors.New("access denied")
	if x.disturbed() || x.owner() != nil || x.others() != nil {
		t.Error("an unreadable registry is no change")
	}
	if err := x.steer(stubAddr, false); err == nil {
		t.Error("steer hides that nothing can be read")
	}
}

func TestSteerAddress(t *testing.T) {
	x := &table{reg: newMemory(), journal: journalIn(t.TempDir())}
	for _, a := range []string{"192.0.2.1", "::1", "0.0.0.0"} {
		if x.steer(netip.MustParseAddr(a), false) == nil {
			t.Errorf("%s was accepted", a)
		}
	}
}

// TestReleaseWithoutTheClient: nobody can tell the DNS client, as in the safe mode of
// Windows. The rules go all the same, from both places: a rule that stays would leave the
// computer without DNS after the next start, also when the program is gone by then.
func TestReleaseWithoutTheClient(t *testing.T) {
	for _, at := range []place{local, policy} {
		m := newMemory()
		m.places[at] = map[string]rule{vpnRule.ID: vpnRule}
		before := m.clone()
		dir := t.TempDir()
		x := &table{reg: m, journal: journalIn(dir)}
		if err := x.steer(stubAddr, true); err != nil {
			t.Fatal(err)
		}
		m.deaf = errors.New("the service has not been started")
		if err := x.release(); !errors.Is(err, m.deaf) {
			t.Errorf("release hides that the DNS client does not know: %v", err)
		}
		if !reflect.DeepEqual(m.places, before) {
			t.Errorf("release left %+v", m.places)
		}
		// The journal still says what is open; the next process ends it.
		m.deaf = nil
		if err := (&table{reg: m, journal: journalIn(dir)}).release(); err != nil || m.client[ruleID] != "" || len(journalIn(dir).Entries()) != 0 {
			t.Errorf("the next release: %v, client %v", err, m.client)
		}
	}
}

// TestReleaseWithoutTheJournal: the state folder is gone, but a rule that survives a reboot
// is still there. It has a name of its own, so it is found without the journal.
func TestReleaseWithoutTheJournal(t *testing.T) {
	m := newMemory()
	m.places[policy] = map[string]rule{vpnRule.ID: vpnRule}
	if err := (&table{reg: m, journal: journalIn(t.TempDir())}).steer(stubAddr, true); err != nil {
		t.Fatal(err)
	}
	x := &table{reg: m, journal: journalIn(t.TempDir())}
	if err := x.release(); err != nil || m.places[local][ruleID].ID != "" || m.places[policy][ruleID].ID != "" || m.client[ruleID] != "" {
		t.Errorf("rules %+v, client %v, %v", m.places, m.client, err)
	}
	if m.places[policy][vpnRule.ID].ID == "" {
		t.Error("the rule of the VPN is gone")
	}
	// Nothing is there any more, so nothing is touched.
	m.steps = 0
	if err := x.release(); err != nil || m.steps != 0 {
		t.Errorf("a second release: %d steps, %v", m.steps, err)
	}
}

// TestPolicyCameUnnoticed: the group policy got a place after the agent had written its rule,
// and the agent ends before it has seen that. The DNS client forgets the rule all the same.
func TestPolicyCameUnnoticed(t *testing.T) {
	for name, there := range map[string]map[string]rule{"empty": {}, "with a rule": {vpnRule.ID: vpnRule}} {
		m := newMemory()
		x := &table{reg: m, journal: journalIn(t.TempDir())}
		if err := x.steer(stubAddr, false); err != nil {
			t.Fatal(err)
		}
		m.places[policy] = there
		if err := x.release(); err != nil || m.client[ruleID] != "" {
			t.Errorf("%s: the client knows %v, %v", name, m.client, err)
		}
	}
}

// TestPolicyWrittenAnew: a process was killed while it hid the place of the group policy, and
// Windows wrote the rules anew before anybody looked. Those count; the old ones never return.
func TestPolicyWrittenAnew(t *testing.T) {
	m := newMemory()
	m.admin = true
	m.places[policy] = map[string]rule{vpnRule.ID: vpnRule}
	dir := t.TempDir()
	if err := (&table{reg: m, journal: journalIn(dir)}).steer(stubAddr, true); err != nil {
		t.Fatal(err)
	}
	m.hidden = m.places[policy]
	newer := vpnRule
	newer.Servers = "10.0.0.9"
	m.places[policy] = map[string]rule{newer.ID: newer}
	x := &table{reg: m, journal: journalIn(dir)}
	if err := x.release(); err != nil || m.hidden != nil || m.places[policy][newer.ID].Servers != newer.Servers || m.client[ruleID] != "" {
		t.Errorf("rules %+v, hidden %+v, client %v, %v", m.places, m.hidden, m.client, err)
	}
	delete(m.places, policy)
	if others := x.others(); others != nil {
		t.Errorf("rules of the past are back: %+v", others)
	}
}

// TestClient: what the DNS client hears, and in which order. Every step is tried, the place of
// the group policy always comes back, and a client that does not run needs nothing else.
func TestClient(t *testing.T) {
	bad, worse := errors.New("bad"), errors.New("worse")
	for name, c := range map[string]struct {
		at                                place
		read, announce, away, back, flush error
		want                              error
		steps                             string
	}{
		"local":                                                 {steps: "read flush"},
		"local, it reads nothing":                               {read: bad, want: bad, steps: "read flush"},
		"local, the cache stays":                                {flush: bad, want: bad, steps: "read flush"},
		"local, it does not run":                                {read: errNoClient, flush: bad, steps: "read"},
		"policy, as the system":                                 {at: policy, steps: "announce read pause flush"},
		"policy, as an administrator":                           {at: policy, announce: bad, steps: "announce away read pause back flush"},
		"policy, the place stays":                               {at: policy, announce: bad, away: worse, want: worse, steps: "announce away read pause flush"},
		"policy, the place does not return":                     {at: policy, announce: bad, back: worse, want: worse, steps: "announce away read pause back flush"},
		"policy, it reads nothing":                              {at: policy, announce: bad, read: worse, want: worse, steps: "announce away read back flush"},
		"policy, it does not run":                               {at: policy, announce: bad, read: errNoClient, flush: bad, steps: "announce away read back"},
		"policy, it does not run and the place does not return": {at: policy, announce: bad, read: errNoClient, back: worse, want: worse, steps: "announce away read back"},
	} {
		var steps []string
		step := func(name string, err error) func() error {
			return func() error { steps = append(steps, name); return err }
		}
		x := client{read: step("read", c.read), announce: step("announce", c.announce), flush: step("flush", c.flush), pause: func() { steps = append(steps, "pause") }}
		x.away = func() (func() error, error) {
			if err := step("away", c.away)(); err != nil {
				return nil, err
			}
			return step("back", c.back), nil
		}
		if err := x.tell(c.at); !errors.Is(err, c.want) || (err == nil) != (c.want == nil) || strings.Join(steps, " ") != c.steps {
			t.Errorf("%s: %v after %q", name, err, steps)
		}
	}
}

// TestKilledAtEveryStep: the process ends at any step of steering, of a change and of the
// removal; a new process brings everything back (gate DG6).
func TestKilledAtEveryStep(t *testing.T) {
	starts := map[string]map[place]map[string]rule{
		"nothing":      {},
		"empty key":    {local: {}},
		"local rule":   {local: {vpnRule.ID: vpnRule}},
		"group policy": {policy: {vpnRule.ID: vpnRule}, local: {}},
	}
	for _, c := range []struct {
		name  string
		admin bool
	}{{"nothing", false}, {"empty key", false}, {"local rule", false}, {"group policy", false}, {"group policy", true}} {
		start := starts[c.name]
		t.Run(fmt.Sprintf("%s, administrator %v", c.name, c.admin), func(t *testing.T) {
			run := func(m *memory, dir string) (dead bool) {
				defer func() {
					if r := recover(); r != nil {
						if _, ok := r.(killed); !ok {
							panic(r)
						}
						dead = true
					}
				}()
				x := &table{reg: m, journal: &steppingJournal{journalIn(dir), m}}
				for _, err := range []error{x.steer(stubAddr, false), x.steer(stubAddr, true), x.release()} {
					if err != nil {
						t.Fatal(err)
					}
				}
				return false
			}
			for at := 1; ; at++ {
				m, dir := newMemory(), t.TempDir()
				m.admin = c.admin
				m.places = (&memory{places: start}).clone()
				before := m.clone()
				m.killAt = at
				dead := run(m, dir)
				m.killAt = 0
				if !dead {
					if at < 10 {
						t.Fatalf("only %d steps", at)
					}
					return
				}
				if err := (&table{reg: m, journal: journalIn(dir)}).release(); err != nil {
					t.Fatalf("step %d: %v", at, err)
				}
				if !reflect.DeepEqual(m.places, before) || m.hidden != nil || m.client[ruleID] != "" {
					t.Errorf("step %d left %+v, hidden %+v, client %v", at, m.places, m.hidden, m.client)
				}
			}
		})
	}
}

// steppingJournal makes each change of the journal a step of its own.
type steppingJournal struct {
	platform.Journal
	m *memory
}

func (j *steppingJournal) Add(e platform.JournalEntry) error {
	j.m.step()
	err := j.Journal.Add(e)
	j.m.step()
	return err
}

func (j *steppingJournal) Remove() error {
	j.m.step()
	err := j.Journal.Remove()
	j.m.step()
	return err
}

func TestForeignJournal(t *testing.T) {
	m := newMemory()
	x := &table{reg: m, journal: journalIn(t.TempDir())}
	if err := x.steer(stubAddr, true); err != nil {
		t.Fatal(err)
	}
	// What an entry says cannot steer the undo to another key.
	if err := x.journal.Remove(); err != nil {
		t.Fatal(err)
	}
	m.places[local][vpnRule.ID] = vpnRule
	if err := x.journal.Add(platform.JournalEntry{Kind: kindLocal, Undo: json.RawMessage(`{"tidy":true,"id":"` + vpnRule.ID + `"}`)}); err != nil {
		t.Fatal(err)
	}
	if err := x.release(); err != nil || m.places[local][vpnRule.ID].ID == "" || m.places[local][ruleID].ID != "" {
		t.Errorf("rules: %+v, %v", m.places, err)
	}
	if err := x.journal.Add(platform.JournalEntry{Kind: "resolvconf", Undo: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if err := x.release(); err == nil || !strings.Contains(err.Error(), "resolvconf") || len(x.journal.Entries()) != 1 {
		t.Errorf("an unknown entry: %v", err)
	}
	// An entry of a later release above it does not keep the agent's own rule alive.
	m.places[local][ruleID] = rule{ID: ruleID, Names: []string{"."}, Servers: "127.0.0.55", Life: lifeEver}
	if err := errors.Join(x.journal.Remove(), x.journal.Add(platform.JournalEntry{Kind: kindLocal, Undo: json.RawMessage(`{}`)}), x.journal.Add(platform.JournalEntry{Kind: "resolvconf", Undo: json.RawMessage(`{}`)})); err != nil {
		t.Fatal(err)
	}
	if err := x.release(); err == nil || m.places[local][ruleID].ID != "" || len(x.journal.Entries()) != 2 {
		t.Errorf("below an unknown entry: rules %+v, %v", m.places, err)
	}
}
