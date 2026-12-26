package oswin

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

// The Name Resolution Policy Table (NRPT) tells the DNS client of Windows which server to
// ask for which names. It is a registry key per rule, in one of two places. This file
// decides which rules the agent writes and removes; registry_windows.go does it.

// place is one of the two places.
type place uint8

const (
	// local belongs to the machine.
	local place = iota
	// policy belongs to Group Policy. When it has rules, Windows ignores the local ones.
	policy
)

// ruleID names the agent's rule in both places. It never changes: a newer or an older
// agent, and "restore", have to find the rule.
const ruleID = "{9BFC465E-2823-48CC-9E36-A522D10D9E69}"

const (
	everyName     = "."
	ruleTitle     = "Kudurru Agent"
	ruleVersion   = 2
	optionServers = 8 // ConfigOptions: the rule names DNS servers
)

// Kinds of the journal.
const (
	kindLocal  = "nrpt_local"
	kindPolicy = "nrpt_gp"
)

// life says whether a rule survives a reboot.
type life uint8

const (
	lifeUnknown life = iota
	lifeBoot         // the key is volatile and ends with this start of Windows
	lifeEver
)

// rule is one entry of the table.
type rule struct {
	ID      string
	Names   []string // "." is every name, ".example" a domain
	Servers string   // addresses, separated by semicolons
	Options uint32
	Version uint32
	Title   string
	Life    life
}

func (r rule) ours() bool { return strings.EqualFold(r.ID, ruleID) }

func (r rule) catchAll() bool { return slices.Contains(r.Names, everyName) }

// as reports whether r does what want does.
func (r rule) as(want rule) bool {
	return r.ours() && slices.Equal(r.Names, want.Names) && r.Servers == want.Servers && r.Options == want.Options && r.Version == want.Version && r.Life == want.Life
}

// rules is the content of one place. exists says whether its key is there.
type rules struct {
	list   []rule
	exists bool
}

func (r rules) own() (rule, bool) {
	if i := slices.IndexFunc(r.list, rule.ours); i >= 0 {
		return r.list[i], true
	}
	return rule{}, false
}

// ruleStore is what the steering needs of the system.
type ruleStore interface {
	// read also brings back a place that a killed process has left hidden.
	read(place) (rules, error)
	// write makes the rule, and its place when that is missing.
	write(place, rule) error
	// remove deletes a rule; one that does not exist is a success.
	remove(p place, id string) error
	// removeEmpty deletes the place unless it holds something.
	removeEmpty(place) error
	// tell makes the DNS client read the rules again.
	tell(place) error
}

// table steers with the rules. Its methods may be called at the same time.
type table struct {
	reg     ruleStore
	journal platform.Journal

	mu    sync.Mutex
	want  *rule          // what steer has set up and nobody but the agent may change
	wrote map[place]life // for a system that does not tell the life of a key
	told  map[place]bool // the DNS client knows the rule as it is now
}

// foreignRule is the error of Steer when somebody else's rule takes every name.
type foreignRule struct{ rule }

func (f *foreignRule) Error() string {
	return "a rule of another program sends every name elsewhere"
}

// foreign is the rule of somebody else for every name, in the place that counts.
func foreign(l, p rules) *foreignRule {
	list := l.list
	if p.exists {
		list = p.list
	}
	for _, r := range list {
		if !r.ours() && r.catchAll() {
			return &foreignRule{r}
		}
	}
	return nil
}

func (t *table) both() (l, p rules, err error) {
	if l, err = t.reg.read(local); err != nil {
		return l, p, fmt.Errorf("the name resolution rules cannot be read: %w", err)
	}
	if p, err = t.reg.read(policy); err != nil {
		return l, p, fmt.Errorf("the name resolution rules of the group policy cannot be read: %w", err)
	}
	for at, now := range map[place]rules{local: l, policy: p} {
		for i, r := range now.list {
			if r.ours() && r.Life == lifeUnknown {
				now.list[i].Life = t.wrote[at]
			}
		}
	}
	return l, p, nil
}

// steer sends every name to server. sticky keeps that over a reboot.
func (t *table) steer(server netip.Addr, sticky bool) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !server.Is4() || !server.IsLoopback() {
		return errors.New("the agent answers on an IPv4 loopback address only")
	}
	l, p, err := t.both()
	if err != nil {
		return err
	}
	if f := foreign(l, p); f != nil {
		// Never beside another rule for every name: nobody could say which one counts.
		return errors.Join(f, t.undo())
	}
	want := rule{ID: ruleID, Names: []string{everyName}, Servers: server.String(), Options: optionServers, Version: ruleVersion, Title: ruleTitle, Life: lifeBoot}
	if sticky {
		want.Life = lifeEver
	}
	if t.want = &want; t.wrote == nil {
		t.wrote, t.told = map[place]life{}, map[place]bool{}
	}
	places := []place{local}
	if p.exists {
		places = append(places, policy)
	}
	for _, at := range places {
		now := l
		if at == policy {
			now = p
		}
		have, found := now.own()
		if found && have.as(want) {
			if !t.told[at] { // written by a process that has ended since, perhaps in between
				if err := t.reg.tell(at); err != nil {
					return err
				}
				t.told[at] = true
			}
			continue
		}
		if err := t.note(at, now); err != nil {
			return err
		}
		t.told[at] = false
		if found && have.Life != want.Life {
			// A key keeps its life, so it has to be another one.
			if err := t.reg.remove(at, ruleID); err != nil {
				return err
			}
		}
		if err := t.reg.write(at, want); err != nil {
			return fmt.Errorf("the name resolution rule cannot be written: %w", err)
		}
		t.wrote[at] = want.Life
		if err := t.reg.tell(at); err != nil {
			return err
		}
		t.told[at] = true
	}
	return nil
}

// undoRule is the content of a journal entry. The rule itself has a fixed name.
type undoRule struct {
	// Tidy says that the place goes with the rule if it is empty then. Either the agent made
	// it, or others had rules there and took them away since: an empty place of the group
	// policy that only the agent has kept alive would switch off the local rules of others.
	Tidy bool `json:"tidy"`
}

func kindOf(at place) string {
	if at == policy {
		return kindPolicy
	}
	return kindLocal
}

// note writes the journal before the first change of a place. Undoing means to remove the
// agent's rule, whatever it says then, so later changes need no entry of their own.
func (t *table) note(at place, now rules) error {
	for _, e := range t.journal.Entries() {
		if e.Kind == kindOf(at) {
			return nil
		}
	}
	others := slices.ContainsFunc(now.list, func(r rule) bool { return !r.ours() })
	raw, err := json.Marshal(undoRule{Tidy: !now.exists || others})
	if err != nil {
		return err
	}
	return t.journal.Add(platform.JournalEntry{Kind: kindOf(at), Undo: raw})
}

// release removes the agent's rules.
func (t *table) release() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.undo()
}

// undo first removes every rule and tells the DNS client afterwards. A rule that stayed
// because something else went wrong would send every name to a program that does not run,
// perhaps for good. The journal is shorter only when everything is done, so what has failed
// is tried again.
func (t *table) undo() error {
	t.want, t.wrote, t.told = nil, nil, nil
	entries := t.journal.Entries()
	var problems, unknown []error
	if _, err := t.reg.read(policy); err != nil { // first, because it may bring the place back
		problems = append(problems, fmt.Errorf("the name resolution rules of the group policy cannot be read: %w", err))
	}
	noted := map[place]bool{}
	for _, e := range slices.Backward(entries) {
		p := local
		switch e.Kind {
		case kindLocal:
		case kindPolicy:
			p = policy
		default:
			unknown = append(unknown, fmt.Errorf("this version of the agent does not know the change %q in its journal", e.Kind))
			continue
		}
		var u undoRule
		if err := json.Unmarshal(jsontext.Value(e.Undo), &u, json.RejectUnknownMembers(true)); err != nil {
			// What it says is of little importance; that the rule goes is.
			u = undoRule{}
		}
		noted[p] = true
		if err := t.reg.remove(p, ruleID); err != nil {
			problems = append(problems, fmt.Errorf("the name resolution rule cannot be removed: %w", err))
			continue
		}
		if u.Tidy {
			problems = append(problems, t.reg.removeEmpty(p))
		}
	}
	// A rule without an entry is one whose journal was lost with the state folder.
	inForce := noted[policy] // the group policy has a place
	for _, p := range []place{local, policy} {
		if noted[p] {
			continue
		}
		now, err := t.reg.read(p)
		inForce = inForce || p == policy && now.exists
		if _, found := now.own(); found {
			noted[p], err = true, t.reg.remove(p, ruleID)
		}
		if err != nil {
			problems = append(problems, fmt.Errorf("a name resolution rule without an entry in the journal: %w", err))
		}
	}
	switch {
	case len(noted) == 0:
	case inForce: // the client does not read the local rules again without the others
		problems = append(problems, t.reg.tell(policy))
	default:
		problems = append(problems, t.reg.tell(local))
	}
	if err := errors.Join(append(problems, unknown...)...); err != nil {
		return err
	}
	for range entries {
		if err := t.journal.Remove(); err != nil {
			return err
		}
	}
	return nil
}

// disturbed reports whether somebody has changed what steer set up. The registry also
// reports the agent's own changes; those are over before the lock is free.
func (t *table) disturbed() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.want == nil {
		return false
	}
	l, p, err := t.both()
	if err != nil {
		return false // the next look will tell
	}
	if foreign(l, p) != nil {
		return true
	}
	if own, found := l.own(); !found || !own.as(*t.want) {
		return true
	}
	own, found := p.own()
	return p.exists && (!found || !own.as(*t.want))
}

// errNoClient is the answer of a DNS client that does not run.
var errNoClient = errors.New("the DNS client of Windows does not run")

// client is the DNS client of Windows. It keeps the rules in its memory.
type client struct {
	// read sends it the message to read its settings again. While the place of the group
	// policy exists, even an empty one, it does nothing with that.
	read func() error
	// announce says that the group policy has changed, which makes it read both places a
	// moment later. Only the system account may do that.
	announce func() error
	// away takes the place of the group policy out of its sight, and back returns it.
	// Without that place, read is enough. This is for an administrator without the service.
	away  func() (back func() error, err error)
	pause func() // until it has read the rules
	flush func() error
}

// tell makes the client read the rules again and drop what it knows. One step that fails does
// not stop the others. A client that does not run, as in the safe mode of Windows, reads all
// of it when it starts.
func (c client) tell(at place) error {
	var hidden error
	back := func() error { return nil }
	announced := at == policy && c.announce() == nil
	if at == policy && !announced {
		var b func() error
		if b, hidden = c.away(); hidden == nil {
			back = b
		}
	}
	err := c.read()
	if at == policy && err == nil {
		c.pause()
	}
	returned := back()
	if errors.Is(err, errNoClient) {
		return returned
	}
	return errors.Join(hidden, err, returned, c.flush())
}

// owner is the rule of another program that takes every name, or nil.
func (t *table) owner() *foreignRule {
	t.mu.Lock()
	defer t.mu.Unlock()
	l, p, err := t.both()
	if err != nil {
		return nil
	}
	return foreign(l, p)
}

// others are the rules of other programs that count.
func (t *table) others() []rule {
	t.mu.Lock()
	defer t.mu.Unlock()
	l, p, err := t.both()
	if err != nil {
		return nil
	}
	list := l.list
	if p.exists {
		list = p.list
	}
	return slices.DeleteFunc(slices.Clone(list), rule.ours)
}
