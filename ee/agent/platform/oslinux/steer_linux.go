package oslinux

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"slices"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

// The kinds of journal entries.
const (
	kindTunnel  = "tun"          // the agent's own link
	kindDomains = "link_domains" // the domains of another link in systemd-resolved
	kindResolv  = "resolvconf"   // /etc/resolv.conf
	kindFilter  = "nft"          // the table of strict mode
)

// Limits of the steering.
const (
	rewritesAtMost = 5 // of /etc/resolv.conf in rewriteWindow; more is a fight with another program
	rewriteWindow  = time.Minute
	journalAtMost  = 40               // entries; then everything is undone and done again
	linkAgain      = time.Minute      // after this system could not have a link for the agent
	resolvedAway   = 10 * time.Second // is a restart of systemd-resolved, and no reason to do anything
)

// domainsUndo is the undo of an entry "link_domains".
type domainsUndo struct {
	Index int      `json:"index"`
	Name  string   `json:"name"`
	Old   []domain `json:"old"`
	New   []domain `json:"new"`
}

var (
	errUnknownEntry = errors.New("the journal has an entry that this version does not know")
	errFight        = errors.New("another program keeps rewriting /etc/resolv.conf")
	errAway         = errors.New("systemd-resolved is not there at the moment")
)

// steering is what the adapter remembers of the present steering; OS.mu guards it.
type steering struct {
	target   *platform.Target
	tunnel   *tunnel
	owned    bool // /etc/resolv.conf was the agent's a moment ago
	rewrites []time.Time
	nextLink time.Time // not before
	missing  time.Time // since when systemd-resolved is away, while programs ask it

	// The rest is for Findings.
	resolved  bool     // systemd-resolved was there
	noTunnel  bool     // it was, and this machine has no /dev/net/tun
	noLasting bool     // a closed group has a link that goes with the process
	held      bool     // systemd-networkd holds the agent's own link
	networkd  []string // links whose domains the agent may not change
	fighting  bool     // somebody keeps rewriting /etc/resolv.conf
	fighter   string   // the name of that program, when it says so
	noFilter  bool     // strict mode is wanted and not possible
}

// Steer implements platform.OS.
func (o *OS) Steer(ctx context.Context, t platform.Target) error {
	if o.opts.Journal == nil {
		return errors.New("oslinux: Steer needs a journal")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	t.KeepSuffix = slices.Clone(t.KeepSuffix)
	o.steering.target = &t
	_, err := o.apply(ctx, true)
	return err
}

// stub is the address that the system is steered to, the zero value when it is not.
func (o *OS) stub() netip.AddrPort {
	if t := o.target.Load(); t != nil {
		return t.Stub
	}
	return netip.AddrPort{}
}

// apply makes the system what the target says and changes only what is not so. The packet
// filter is looked at only when filter is set, because that starts a program. foreign is
// true when somebody had changed what the agent had set. OS.mu is held.
func (o *OS) apply(ctx context.Context, filter bool) (foreign bool, err error) {
	t := *o.steering.target
	o.target.Store(&t)
	if len(o.opts.Journal.Entries()) > journalAtMost {
		if err := o.undo(ctx); err != nil {
			return false, err
		}
	}
	now, err := o.look(ctx)
	if err != nil {
		return false, err
	}
	names := searches(o.network(now).Links, now.announced)
	o.steering.resolved = now.resolved != nil
	linked := false
	if now.resolved != nil {
		if linked, foreign, err = o.steerLink(ctx, t, now, names); err != nil {
			return foreign, err
		}
	}
	rewritten, err := o.steerFile(ctx, t, linked, names)
	foreign = foreign || rewritten
	if err != nil {
		return foreign, err
	}
	if err := o.paths.setSticky(t.Sticky); err != nil || !filter {
		return foreign, err
	}
	return foreign, o.steerFilter(ctx, t.Strict)
}

// add writes a journal entry before the change that it describes.
func (o *OS) add(kind string, undo any) error {
	raw, err := json.Marshal(undo)
	if err != nil {
		return err
	}
	return o.opts.Journal.Add(platform.JournalEntry{Kind: kind, Undo: raw})
}

// newest returns the newest entry of a kind for which ok holds, and whether no other entry
// is newer.
func (o *OS) newest(kind string, ok func(json.RawMessage) bool) (raw json.RawMessage, last, found bool) {
	if o.opts.Journal == nil {
		return nil, false, false
	}
	entries := o.opts.Journal.Entries()
	for i, e := range slices.Backward(entries) {
		if e.Kind == kind && ok(e.Undo) {
			return e.Undo, i == len(entries)-1, true
		}
	}
	return nil, false, false
}

func (o *OS) has(kind string) bool {
	_, _, found := o.newest(kind, func(json.RawMessage) bool { return true })
	return found
}

// steerLink is the way over systemd-resolved: a link of the agent that claims every name.
// linked is false when this machine cannot have one.
func (o *OS) steerLink(ctx context.Context, t platform.Target, now snapshot, names []string) (linked, foreign bool, err error) {
	s := &o.steering
	if s.tunnel != nil && !s.tunnel.works(now.kernel.links) {
		s.tunnel.close()
		s.tunnel, foreign = nil, true // somebody deleted the link
	}
	if lasting := t.Sticky && !s.noLasting; s.tunnel != nil && s.tunnel.lasting != lasting {
		s.tunnel.close() // the group was opened or closed
		s.tunnel = nil
	}
	stub := []netip.AddrPort{t.Stub}
	switch {
	case s.tunnel == nil:
		if linked, err = o.link(t.Sticky); !linked {
			return false, foreign, err
		}
	case len(now.resolved[s.tunnel.index].servers) > 0 && !slices.Equal(now.resolved[s.tunnel.index].servers, stub):
		foreign = true
	}
	own := []domain{{Route: true}}
	for _, name := range names {
		own = append(own, domain{Name: name})
	}
	if is := now.resolved[s.tunnel.index]; !slices.Equal(is.servers, stub) || !sameDomains(is.domains, own) {
		err := o.resolved.steer(ctx, s.tunnel.index, t.Stub, own)
		if errors.Is(err, errManaged) {
			// Only /etc/resolv.conf is left, as on a machine without systemd-resolved.
			if !s.held {
				o.log.Warn("systemd-networkd holds the link of the agent, so it uses /etc/resolv.conf alone", "link", linkName)
			}
			s.held = true
			return false, foreign, nil
		}
		if err != nil {
			return true, foreign, err
		}
	}
	s.held = false
	keep := t.KeepSuffix
	if t.Strict {
		// systemd-resolved could not reach the servers of the other links either. The stub
		// can, and it sends the names of a VPN there itself.
		keep = nil
	}
	return true, foreign, o.takeDomains(ctx, now, keep)
}

// link makes the agent's own link.
func (o *OS) link(lasting bool) (bool, error) {
	s := &o.steering
	if s.noTunnel && time.Now().Before(s.nextLink) {
		return false, nil
	}
	added := !o.has(kindTunnel)
	if added {
		if err := o.add(kindTunnel, struct{}{}); err != nil {
			return false, err
		}
	}
	t, err := o.openLink(lasting && !s.noLasting)
	if errors.Is(err, errNoLasting) {
		s.noLasting = true
		o.log.Warn("after a crash the network's DNS will answer until the agent runs again", "error", err)
		t, err = o.openLink(false)
	}
	if err == nil {
		s.tunnel, s.noTunnel = t, false
		o.own.Store(int64(t.index))
		return true, nil
	}
	if added {
		if err := o.opts.Journal.Remove(); err != nil {
			return false, err
		}
	}
	if !errors.Is(err, errNoTunnel) {
		return false, err
	}
	if !s.noTunnel {
		o.log.Warn("the agent cannot have a network link of its own, so it uses /etc/resolv.conf alone", "error", err)
	}
	s.noTunnel, s.nextLink = true, time.Now().Add(linkAgain)
	return false, nil
}

// takeDomains leaves the other links only the domains to keep. systemd-resolved asks the
// link with the longest matching domain, so a network that announces "org" as its own
// would otherwise get every name below it.
func (o *OS) takeDomains(ctx context.Context, now snapshot, keep []string) error {
	o.steering.networkd = nil
	for _, l := range now.kernel.links {
		if l.name == linkName {
			continue
		}
		is, before := now.resolved[l.index].domains, now.announced[l.index].domains
		want := kept(before, keep)
		if sameDomains(is, want) {
			continue
		}
		u, found := o.domainsEntry(l.index, l.name, want)
		added := !found || !sameDomains(u.Old, before)
		if added {
			if err := o.add(kindDomains, domainsUndo{l.index, l.name, before, want}); err != nil {
				return err
			}
		}
		err := o.resolved.setDomains(ctx, l.index, want)
		if err == nil {
			continue
		}
		if added {
			if err := o.opts.Journal.Remove(); err != nil {
				return err
			}
		}
		if !errors.Is(err, errManaged) {
			return err
		}
		o.steering.networkd = append(o.steering.networkd, l.name)
	}
	return nil
}

func sameDomains(a, b []domain) bool {
	sorted := func(d []domain) []domain {
		return slices.SortedFunc(slices.Values(d), func(a, b domain) int { return cmp.Compare(a.Name, b.Name) })
	}
	return slices.Equal(sorted(a), sorted(b))
}

// domainsEntry is the newest entry with which the agent gave a link these domains. A newer
// one with others may be there, when the agent was killed before it did what that one says.
func (o *OS) domainsEntry(index int, name string, are []domain) (domainsUndo, bool) {
	var u domainsUndo
	_, _, found := o.newest(kindDomains, func(raw json.RawMessage) bool {
		var ok bool
		u, ok = readDomains(raw)
		return ok && u.Index == index && u.Name == name && sameDomains(u.New, are)
	})
	return u, found
}

// readDomains reads an undo and checks its names again: they were foreign once.
func readDomains(raw json.RawMessage) (domainsUndo, bool) {
	var u domainsUndo
	if json.Unmarshal(raw, &u) != nil || u.Index <= 0 || u.Name == "" {
		return u, false
	}
	for _, d := range slices.Concat(u.Old, u.New) {
		if name, ok := parseDomain(d.Name); d.Name != "" && (!ok || name != d.Name) {
			return u, false
		}
	}
	return u, true
}

// steerFile is the way over /etc/resolv.conf, for programs that do not reach the agent's
// link. foreign is true when somebody without a name wrote over the agent's file; the
// programs that manage networks say who they are.
func (o *OS) steerFile(ctx context.Context, t platform.Target, linked bool, names []string) (foreign bool, err error) {
	s := &o.steering
	before, content, err := readOriginal(o.paths.resolv)
	if err != nil {
		return false, err
	}
	mine := before.Link == "" && ours(content)
	if !mine && o.paths.isResolved(before, content) {
		if linked {
			s.owned, s.fighting, s.missing = false, false, time.Time{}
			return false, nil
		}
		// It would read the file of the agent when it comes back, and keep that for good.
		if !s.resolved {
			if s.missing.IsZero() {
				s.missing = time.Now()
			}
			if time.Since(s.missing) < resolvedAway {
				return false, errAway
			}
		}
	}
	s.missing = time.Time{}
	was, found := before, false
	if mine {
		if was, found = o.originalResolv(); !found { // the journal was lost
			was = o.guess(content)
		}
	}
	want := append(ourResolv(t.Stub, names), note(was)...)
	if mine && linked && found && o.paths.isResolved(was, nil) {
		// systemd-resolved was away for long, and is back.
		if err := o.writeResolv(ctx, was); err != nil {
			return false, err
		}
		s.owned, s.fighting = false, false
		if _, last, _ := o.newest(kindResolv, func(json.RawMessage) bool { return true }); last {
			return false, o.opts.Journal.Remove()
		}
		return false, nil
	}
	if mine {
		if !found {
			if err := o.add(kindResolv, was); err != nil {
				return false, err
			}
		}
		if s.owned, s.fighting = true, false; bytes.Equal(content, want) {
			return false, nil
		}
		return false, o.writeResolv(ctx, original{Content: want, Mode: 0o644})
	}
	if s.owned {
		now := time.Now()
		s.rewrites = slices.DeleteFunc(s.rewrites, func(at time.Time) bool { return now.Sub(at) >= rewriteWindow })
		s.fighter = parseResolv(content, t.Stub).writer
		foreign = s.fighter == ""
		if len(s.rewrites) >= rewritesAtMost {
			s.fighting = true
			return foreign, errFight
		}
		s.rewrites = append(s.rewrites, now)
	}
	// The newest entry about this file is about one that is not there any more.
	if _, last, found := o.newest(kindResolv, func(json.RawMessage) bool { return true }); found && last {
		if err := o.opts.Journal.Remove(); err != nil {
			return foreign, err
		}
	}
	if err := o.add(kindResolv, before); err != nil {
		return foreign, err
	}
	// What restore-dns.sh needs comes before the change, too.
	if err := errors.Join(o.paths.setSticky(t.Sticky), o.paths.save(before)); err != nil {
		return foreign, err
	}
	if err := o.writeResolv(ctx, original{Content: want, Mode: 0o644}); err != nil {
		return foreign, err
	}
	s.owned, s.fighting = true, false
	return foreign, nil
}

func (o *OS) writeResolv(ctx context.Context, f original) error {
	if err := o.paths.put(o.paths.resolv, f); err != nil {
		return fmt.Errorf("/etc/resolv.conf cannot be written: %w", err)
	}
	if f.Link == "" && !f.Absent {
		if err := relabel(ctx, o.paths.resolv); err != nil {
			o.log.Warn("the SELinux label of /etc/resolv.conf could not be set", "error", err)
		}
	}
	return nil
}

// guess is the original of a file of the agent whose journal entry is missing: the copy
// for restore-dns.sh, the comment in the file itself, the file of systemd-resolved, that of
// another program which manages networks, or none.
func (o *OS) guess(content []byte) original {
	if saved, _, err := readOriginal(filepath.Join(o.paths.state, savedFile)); err == nil && !saved.Absent {
		return saved
	}
	if was, ok := noted(content); ok {
		return was
	}
	if o.steering.resolved {
		return original{Link: o.paths.stub}
	}
	for _, path := range o.paths.watched {
		if content, err := readFile(path); err == nil && len(parseResolv(content, netip.AddrPort{}).servers) > 0 {
			return original{Content: content, Mode: 0o644}
		}
	}
	return original{Absent: true}
}

// steerFilter sets or removes the packet filter of strict mode.
func (o *OS) steerFilter(ctx context.Context, strict bool) error {
	o.steering.noFilter = false
	if !strict {
		_, last, found := o.newest(kindFilter, func(json.RawMessage) bool { return true })
		if !found {
			return nil
		}
		if err := o.unfilter(ctx); err != nil || !last {
			return err // an entry that stays does no harm: its undo finds nothing
		}
		return o.opts.Journal.Remove()
	}
	there, err := o.filter.has(ctx)
	if err == nil && !there {
		added := !o.has(kindFilter)
		if added {
			if err := o.add(kindFilter, struct{}{}); err != nil {
				return err
			}
		}
		if err = o.filter.run(ctx, nftRules); err != nil && added {
			err = errors.Join(err, o.opts.Journal.Remove())
		}
	}
	if err != nil {
		o.steering.noFilter = true
		return fmt.Errorf("%w: %w", platform.ErrStrict, err)
	}
	return nil
}

func (o *OS) unfilter(ctx context.Context) error {
	there, err := o.filter.has(ctx)
	if err != nil || !there {
		return err
	}
	return o.filter.run(ctx, nftDelete)
}

// Release implements platform.OS.
func (o *OS) Release(ctx context.Context) error {
	if o.opts.Journal == nil {
		return errors.New("oslinux: Release needs a journal")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.steering.target = nil
	if err := o.undo(ctx); err != nil {
		return err
	}
	o.target.Store(nil)
	return nil
}

// undo takes the entries back, the newest first, and each entry off the journal after its
// undo. An entry that cannot be undone stays with all before it, but it does not keep those
// from being undone: that changes nothing when it is done once more. OS.mu is held.
func (o *OS) undo(ctx context.Context) error {
	var errs []error
	noFile := false
	for _, e := range slices.Backward(o.opts.Journal.Entries()) {
		if noFile && e.Kind == kindResolv {
			continue // an older network; undoUnknown finds the copy of the newest one
		}
		if err := o.undoOne(ctx, e); err != nil {
			errs = append(errs, err)
			noFile = noFile || e.Kind == kindResolv
		}
		if len(errs) == 0 {
			if err := o.opts.Journal.Remove(); err != nil {
				errs = append(errs, err)
			}
		}
	}
	if err := errors.Join(append(errs, o.undoUnknown(ctx), o.unlink())...); err != nil {
		return err
	}
	o.steering = steering{target: o.steering.target}
	return o.paths.forget()
}

// undoUnknown finds what no entry knows, because the journal was lost or cannot be read:
// everything of the agent bears its name. What the domains of other links were is lost; the
// program that manages a link sets them again with the next change of its network.
func (o *OS) undoUnknown(ctx context.Context) error {
	links, err := o.resolved.state(ctx)
	o.steering.resolved = err == nil
	k, err := o.kernel()
	if err != nil {
		return err
	}
	found := slices.ContainsFunc(k.links, func(l kernelLink) bool { return l.name == linkName })
	var errs []error
	for index, d := range links {
		if i := slices.Index(d.domains, taken); i >= 0 {
			found = true
			if err := o.resolved.setDomains(ctx, index, slices.Delete(slices.Clone(d.domains), i, i+1)); err != nil && !errors.Is(err, errManaged) {
				errs = append(errs, err)
			}
		}
	}
	if now, content, err := readOriginal(o.paths.resolv); err == nil && now.Link == "" && ours(content) {
		found = true
		errs = append(errs, o.writeResolv(ctx, o.guess(content)))
	}
	if found {
		if err := o.unfilter(ctx); err != nil && !errors.Is(err, errNoFilter) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// unlink removes the agent's own link, also one that a process before this one left.
func (o *OS) unlink() error {
	if o.steering.tunnel != nil {
		o.steering.tunnel.close()
		o.steering.tunnel = nil
	}
	return o.dropLink()
}

func (o *OS) undoOne(ctx context.Context, e platform.JournalEntry) error {
	switch e.Kind {
	case kindTunnel:
		return o.unlink()
	case kindDomains:
		return o.undoDomains(ctx, e)
	case kindResolv:
		var before original
		if err := json.Unmarshal(e.Undo, &before); err != nil {
			return fmt.Errorf("the journal entry %q is not valid: %w", e.Kind, err)
		}
		now, content, err := readOriginal(o.paths.resolv)
		if err != nil {
			return err
		}
		if now.Link != "" || !ours(content) {
			return nil // somebody else has written it since
		}
		return o.writeResolv(ctx, before)
	case kindFilter:
		return o.unfilter(ctx)
	default:
		return fmt.Errorf("%w: %.32q", errUnknownEntry, e.Kind)
	}
}

func (o *OS) undoDomains(ctx context.Context, e platform.JournalEntry) error {
	u, ok := readDomains(e.Undo)
	if !ok {
		return fmt.Errorf("the journal entry %q is not valid", e.Kind)
	}
	k, err := o.kernel()
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(k.links, func(l kernelLink) bool { return l.index == u.Index && l.name == u.Name }) {
		return nil // the link is gone, and its settings with it
	}
	state, err := o.resolved.state(ctx)
	if errors.Is(err, errNoResolved) || err == nil && !sameDomains(state[u.Index].domains, u.New) {
		return nil // somebody else has set them since
	}
	if err != nil {
		return err
	}
	if err := o.resolved.setDomains(ctx, u.Index, u.Old); err != nil && !errors.Is(err, errManaged) {
		return err
	}
	return nil
}

// Flush implements platform.OS.
func (o *OS) Flush(ctx context.Context) error { return o.resolved.flush(ctx) }

// searches are the search domains of all links but the agent's, in the order of the links,
// so that the short names of a network go on working.
func searches(n []platform.Link, dns map[int]linkDNS) []string {
	var out []string
	add := func(d linkDNS) {
		for _, s := range d.domains {
			if s.Name != "" && !s.Route && !slices.Contains(out, s.Name) {
				out = append(out, s.Name)
			}
		}
	}
	for _, l := range n {
		add(dns[l.Index])
	}
	add(dns[0])
	return out
}
