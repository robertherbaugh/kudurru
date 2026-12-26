package osdarwin

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sync"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

// The agent steers a Mac with the DNS setting of each network service, as a person does in
// the settings of the system (14.1 of dev-docs/device-agent.md). The setting outlives the
// process and a restart, so the journal has the old one.

// kind of the journal.
const kindService = "networksetup"

// stubAddr is the only address: macOS has no other one of 127.0.0.0/8.
const stubAddr = "127.0.0.1"

// empty is how networksetup calls "no servers of its own": those of the network count.
const empty = "Empty"

// before is the content of a journal entry: what one service had.
type before struct {
	Location string   `json:"location"`
	Service  string   `json:"service"`
	Device   string   `json:"device"`
	Servers  []string `json:"servers"`
}

// table steers with the settings of the network services.
type table struct {
	run     runner
	journal platform.Journal

	mu   sync.Mutex
	held bool // steer has set them, and nobody but the agent may change them
}

func (t *table) location(ctx context.Context) (string, error) {
	text, err := t.run(ctx, networksetup, "-getcurrentlocation")
	if err != nil {
		return "", fmt.Errorf("the network location cannot be read: %w", err)
	}
	return lines(text)[0], nil
}

func (t *table) services(ctx context.Context) ([]service, error) {
	text, err := t.run(ctx, networksetup, "-listnetworkserviceorder")
	if err != nil {
		return nil, fmt.Errorf("the network services cannot be read: %w", err)
	}
	return parseServices(text), nil
}

func (t *table) servers(ctx context.Context, name string) ([]string, error) {
	text, err := t.run(ctx, networksetup, "-getdnsservers", name)
	if err != nil {
		return nil, fmt.Errorf("the DNS servers of %q cannot be read: %w", name, err)
	}
	return parseServers(text), nil
}

func (t *table) set(ctx context.Context, name string, servers []string) error {
	if len(servers) == 0 {
		servers = []string{empty}
	}
	if _, err := t.run(ctx, networksetup, append([]string{"-setdnsservers", name}, servers...)...); err != nil {
		return fmt.Errorf("the DNS servers of %q cannot be set: %w", name, err)
	}
	return nil
}

func ours(servers []string) bool { return len(servers) == 1 && servers[0] == stubAddr }

// entries reads the journal. A damaged entry has no service.
func (t *table) entries() ([]before, error) {
	var out []before
	for _, e := range t.journal.Entries() {
		if e.Kind != kindService {
			return nil, fmt.Errorf("this version of the agent does not know the change %q in its journal", e.Kind)
		}
		var b before
		if err := json.Unmarshal(jsontext.Value(e.Undo), &b, json.RejectUnknownMembers(true)); err != nil {
			b = before{}
		}
		// What was foreign is checked again: these become arguments of a program.
		b.Servers = slices.DeleteFunc(b.Servers, func(s string) bool {
			a, err := netip.ParseAddr(s)
			return err != nil || a.String() != s
		})
		out = append(out, b)
	}
	return out, nil
}

// steer makes the stub the DNS server of every service that is switched on.
func (t *table) steer(ctx context.Context) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	place, err := t.location(ctx)
	if err != nil {
		return err
	}
	list, err := t.services(ctx)
	if err != nil {
		return err
	}
	known, err := t.entries()
	if err != nil {
		return err
	}
	steered := 0
	var failed error
	for _, s := range list {
		if s.Off {
			continue
		}
		now, err := t.servers(ctx, s.Name)
		if err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		noted := slices.ContainsFunc(known, func(b before) bool { return b.Location == place && b.Service == s.Name })
		if ours(now) && noted {
			steered++
			continue
		}
		if ours(now) {
			// It got another name while the agent was at work, or the journal is lost; then
			// there is nothing better than what the network says.
			now = nil
			if i := slices.IndexFunc(known, func(b before) bool {
				return b.Location == place && b.Device == s.Device && !slices.ContainsFunc(list, func(o service) bool { return o.Name == b.Service })
			}); i >= 0 {
				now = known[i].Servers
			}
		}
		if !noted {
			raw, err := json.Marshal(before{Location: place, Service: s.Name, Device: s.Device, Servers: now})
			if err != nil {
				return err
			}
			if err := t.journal.Add(platform.JournalEntry{Kind: kindService, Undo: raw}); err != nil {
				return err
			}
		}
		if err := t.set(ctx, s.Name, []string{stubAddr}); err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		steered++
	}
	t.held = steered > 0
	if failed == nil && steered == 0 {
		failed = errors.New("this Mac has no network service that is switched on")
	}
	return failed
}

// release gives every service its old setting back, unless somebody else has changed it
// since. One that fails does not keep the others without DNS. The journal is shorter only
// when everything is done, so what has failed is tried again.
func (t *table) release(ctx context.Context) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.held = false
	list, err := t.entries()
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return t.releaseUnknown(ctx)
	}
	home, err := t.location(ctx)
	if err != nil {
		return err
	}
	place := home
	defer func() {
		if place != home {
			_, _ = t.run(ctx, networksetup, "-switchtolocation", home)
		}
	}()
	var failed error
	for i, b := range slices.Backward(list) {
		if b.Service == "" {
			continue
		}
		// The program changes the present location only. This happens when somebody has
		// switched to another one while the agent was at work.
		if b.Location != place {
			if ok, err := t.travel(ctx, b.Location); err != nil {
				failed = errors.Join(failed, err)
				continue
			} else if ok {
				place = b.Location
			}
		}
		if b.Location == place {
			failed = errors.Join(failed, t.restore(ctx, b, list[:i]))
		}
	}
	if failed != nil {
		return failed
	}
	for range list {
		if err := t.journal.Remove(); err != nil {
			return err
		}
	}
	return nil
}

// releaseUnknown is release without a journal, which was lost or damaged: a service that
// still has the stub gets the servers of its network.
func (t *table) releaseUnknown(ctx context.Context) error {
	list, err := t.services(ctx)
	if err != nil {
		return err
	}
	var failed error
	for _, s := range list {
		now, err := t.servers(ctx, s.Name)
		if err == nil && ours(now) {
			err = t.set(ctx, s.Name, nil)
		}
		failed = errors.Join(failed, err)
	}
	return failed
}

// travel switches to another location. One that was deleted took its settings along.
func (t *table) travel(ctx context.Context, to string) (bool, error) {
	text, err := t.run(ctx, networksetup, "-listlocations")
	if err != nil {
		return false, fmt.Errorf("the network locations cannot be read: %w", err)
	}
	if !slices.Contains(lines(text), to) {
		return false, nil
	}
	if _, err := t.run(ctx, networksetup, "-switchtolocation", to); err != nil {
		return false, fmt.Errorf("the network location %q cannot be restored: %w", to, err)
	}
	return true, nil
}

func (t *table) restore(ctx context.Context, b before, older []before) error {
	list, err := t.services(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(list, func(s service) bool { return s.Name == b.Service })
	if i < 0 {
		// Deleted, or it has another name now.
		i = slices.IndexFunc(list, func(s service) bool {
			return s.Device != "" && s.Device == b.Device && !slices.ContainsFunc(older, func(o before) bool { return o.Location == b.Location && o.Service == s.Name })
		})
		if i < 0 {
			return nil
		}
	}
	now, err := t.servers(ctx, list[i].Name)
	if err != nil {
		return err
	}
	if !ours(now) {
		return nil
	}
	return t.set(ctx, list[i].Name, b.Servers)
}

// disturbed reports whether a service that is switched on asks somebody else.
func (t *table) disturbed(ctx context.Context) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.held {
		return false
	}
	list, err := t.services(ctx)
	if err != nil {
		return false // the next look will tell
	}
	for _, s := range list {
		if s.Off {
			continue
		}
		if now, err := t.servers(ctx, s.Name); err == nil && !ours(now) {
			return true
		}
	}
	return false
}

// manual are the servers that the owner of the Mac has entered for a device, in the place
// of those of the network: what the services have now, or had before the agent came.
func (t *table) manual(ctx context.Context) (list []service, servers map[string][]string, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if list, err = t.services(ctx); err != nil {
		return nil, nil, err
	}
	place, err := t.location(ctx)
	if err != nil {
		return nil, nil, err
	}
	known, err := t.entries()
	if err != nil {
		known = nil // the settings themselves say enough
	}
	servers = map[string][]string{}
	for _, s := range list {
		now, err := t.servers(ctx, s.Name)
		if err != nil {
			return nil, nil, err
		}
		if ours(now) {
			now = nil
			if i := slices.IndexFunc(known, func(b before) bool { return b.Location == place && b.Service == s.Name }); i >= 0 {
				now = known[i].Servers
			}
		}
		servers[s.Name] = now
	}
	return list, servers, nil
}
