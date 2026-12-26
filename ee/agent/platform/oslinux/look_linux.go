package oslinux

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

// snapshot is the state of the system at one moment.
type snapshot struct {
	kernel kernelState
	// links has the names of all links by their index.
	links map[int]string
	// resolved is the present state of systemd-resolved, nil when it does not run.
	resolved map[int]linkDNS
	// announced is what the networks and VPNs said, also while the agent steers.
	announced map[int]linkDNS
	vpn       map[string]bool
}

// look reads the state of the system.
func (o *OS) look(ctx context.Context) (snapshot, error) {
	k, err := o.kernel()
	if err != nil {
		return snapshot{}, err
	}
	s := snapshot{kernel: k, links: map[int]string{}}
	for _, l := range k.links {
		s.links[l.index] = l.name
	}
	s.resolved, err = o.resolved.state(ctx)
	if err != nil && !errors.Is(err, errNoResolved) {
		return snapshot{}, err
	}
	byName, vpn, manager := o.managed(ctx)
	s.vpn = vpn
	s.announced = o.beforeSteering(s.resolved, s.links)
	for index, d := range s.announced {
		if s.links[index] != linkName && len(d.servers) > 0 {
			return s, nil
		}
	}
	// systemd-resolved does not run, or nobody tells it anything.
	if manager {
		for index, name := range s.links {
			if d, ok := byName[name]; ok {
				s.announced[index] = d
			}
		}
		if d, ok := byName[""]; ok {
			s.announced[0] = d
		}
		if len(byName) > 0 {
			return s, nil
		}
	}
	f := parseResolv(o.foreignResolv(), o.stub())
	d := linkDNS{servers: f.servers}
	for _, name := range f.search {
		d.domains = append(d.domains, domain{Name: name})
	}
	s.announced[0] = d
	return s, nil
}

// network turns a snapshot into what the engine wants to know.
func (o *OS) network(s snapshot) platform.Network {
	o.macLock.Lock()
	defer o.macLock.Unlock()
	f := facts{kernel: s.kernel, dns: s.announced, vpn: s.vpn, macs: o.macs}
	return f.network()
}

// Network implements platform.OS.
func (o *OS) Network(ctx context.Context) (platform.Network, error) {
	s, err := o.look(ctx)
	if err != nil {
		return platform.Network{}, err
	}
	n := o.network(s)
	if g, link, ok := o.stranger(s); ok {
		o.meet(ctx, link, g.addr)
		if s, err := o.look(ctx); err == nil {
			n = o.network(s)
		}
	}
	o.lastLock.Lock()
	o.last = &n
	o.lastLock.Unlock()
	return n, nil
}

// stranger is the gateway when the kernel has not met it yet: without its hardware
// address the network would change its identity a moment later.
func (o *OS) stranger(s snapshot) (g gateway, link string, ok bool) {
	d := s.kernel.defaults(func(index int) bool { return s.links[index] == linkName })
	if len(d) == 0 || !d[0].gateway.IsValid() {
		return g, "", false
	}
	g = gateway{d[0].oif, d[0].gateway}
	for _, n := range s.kernel.neighbors {
		if n.oif == g.oif && n.addr == g.addr {
			return g, "", false
		}
	}
	o.macLock.Lock()
	defer o.macLock.Unlock()
	if o.macs[g] != "" || o.met[g] {
		return g, "", false
	}
	clear(o.met)
	o.met[g] = true // a gateway that does not say its address is not asked again and again
	return g, s.links[g.oif], true
}

// foreignResolv is the content of the /etc/resolv.conf of somebody else: the present one,
// or the one before the agent wrote its own. A link that was there is followed now,
// because its owner goes on writing the file behind it.
func (o *OS) foreignResolv() []byte {
	now, content, err := readOriginal(o.paths.resolv)
	if err != nil || now.Link != "" || !ours(content) {
		return content
	}
	before, ok := o.originalResolv()
	if !ok || before.Link == "" {
		return before.Content
	}
	content, _ = readFile(before.behind(o.paths.resolv))
	if ours(content) {
		return nil
	}
	return content
}

// behind is the file that a link leads to.
func (o original) behind(path string) string {
	if filepath.IsAbs(o.Link) {
		return o.Link
	}
	return filepath.Join(filepath.Dir(path), o.Link)
}

// originalResolv is the newest original in the journal.
func (o *OS) originalResolv() (original, bool) {
	raw, _, found := o.newest(kindResolv, func(json.RawMessage) bool { return true })
	var before original
	if !found || json.Unmarshal(raw, &before) != nil {
		return original{}, false
	}
	return before, true
}

// beforeSteering is the state of systemd-resolved without what the agent changed: a link
// that still has the domains that the agent gave it counts with the ones before.
func (o *OS) beforeSteering(state map[int]linkDNS, links map[int]string) map[int]linkDNS {
	out := map[int]linkDNS{}
	for index, d := range state {
		if u, ok := o.domainsEntry(index, links[index], d.domains); ok {
			d.domains = u.Old
		}
		if i := slices.Index(d.domains, taken); i >= 0 { // and the journal was lost
			d.domains = slices.Delete(slices.Clone(d.domains), i, i+1)
		}
		out[index] = d
	}
	return out
}
