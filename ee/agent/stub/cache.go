package stub

import (
	"container/list"
	"sync"
	"time"

	"github.com/miekg/dns"
)

// Limits of the caches. Answers of the server are kept only briefly, because a change of
// the policy must show quickly.
const (
	cacheSize      = 4096
	serverTTL      = 60 * time.Second
	negativeTTL    = 30 * time.Second
	failureTTL     = 5 * time.Second
	networkTTL     = 10 * time.Second
	staleFor       = 24 * time.Hour
	staleTTL       = 30 // seconds, in an expired answer
	maxTTLOnTheWay = 1 << 31
)

// question is what makes two queries the same.
type question struct {
	name   string // lower case, with the final dot
	qtype  uint16
	qclass uint16
	do, cd bool
}

type entry struct {
	key     question
	msg     *dns.Msg
	stored  time.Time
	expires time.Time
}

// cache keeps answers in memory and nowhere else: no name is ever written to disk.
type cache struct {
	positive, negative time.Duration
	keep               time.Duration // after the expiry, for ToStale

	mu    sync.Mutex
	items map[question]*list.Element
	order *list.List // the most recently used first
	age   uint64     // how often the cache was emptied
}

func newCache(positive, negative, keep time.Duration) *cache {
	return &cache{positive: positive, negative: negative, keep: keep, items: map[question]*list.Element{}, order: list.New()}
}

// limit cuts the TTL of every record to the limits of this cache, so that the system
// does not keep an answer longer than the agent does, and returns how long the answer
// may be kept.
func (c *cache) limit(m *dns.Msg) time.Duration {
	most := c.negative
	switch {
	case m.Rcode == dns.RcodeSuccess && len(m.Answer) > 0:
		most = c.positive
	case m.Rcode != dns.RcodeSuccess && m.Rcode != dns.RcodeNameError:
		most = min(failureTTL, c.negative)
	}
	ttl := uint32(most / time.Second) //nolint:gosec // G115: a constant of this file
	lowest := ttl
	for _, section := range [][]dns.RR{m.Answer, m.Ns, m.Extra} {
		for _, rr := range section {
			h := rr.Header()
			if h.Rrtype == dns.TypeOPT {
				continue
			}
			if h.Ttl >= maxTTLOnTheWay {
				h.Ttl = 0 // RFC 2181, section 8
			}
			h.Ttl = min(h.Ttl, ttl)
			lowest = min(lowest, h.Ttl)
			if soa, ok := rr.(*dns.SOA); ok && len(m.Answer) == 0 {
				lowest = min(lowest, soa.Minttl)
			}
		}
	}
	return time.Duration(lowest) * time.Second
}

// put limits m and keeps a copy of it, unless the cache was emptied after the question was
// asked, at the given age: then m belongs to another network or to other settings.
func (c *cache) put(q question, m *dns.Msg, asked uint64) {
	ttl := c.limit(m)
	if ttl <= 0 || m.Truncated {
		return
	}
	now := time.Now()
	e := &entry{key: q, msg: m.Copy(), stored: now, expires: now.Add(ttl)}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.age != asked {
		return
	}
	if old := c.items[q]; old != nil {
		c.order.Remove(old)
	}
	c.items[q] = c.order.PushFront(e)
	for c.order.Len() > cacheSize {
		c.drop(c.order.Back())
	}
}

func (c *cache) drop(e *list.Element) {
	c.order.Remove(e)
	delete(c.items, e.Value.(*entry).key)
}

// get returns a copy of a live answer with the time that is left.
func (c *cache) get(q question) *dns.Msg {
	return c.find(q, func(e *entry, now time.Time) (func(uint32) uint32, bool) {
		age := uint32(max(0, now.Sub(e.stored)) / time.Second) //nolint:gosec // G115: at most the TTL of an entry
		return func(ttl uint32) uint32 { return max(ttl, age) - age }, now.Before(e.expires)
	})
}

// stale returns an answer that has expired up to 24 hours ago, or a live one. Answers
// that said nothing about the name are never brought back.
func (c *cache) stale(q question) *dns.Msg {
	return c.find(q, func(e *entry, now time.Time) (func(uint32) uint32, bool) {
		useful := e.msg.Rcode == dns.RcodeSuccess || e.msg.Rcode == dns.RcodeNameError
		return func(uint32) uint32 { return staleTTL }, useful && now.Before(e.stored.Add(c.keep))
	})
}

func (c *cache) find(q question, use func(*entry, time.Time) (ttl func(uint32) uint32, ok bool)) *dns.Msg {
	c.mu.Lock()
	defer c.mu.Unlock()
	el := c.items[q]
	if el == nil {
		return nil
	}
	e, now := el.Value.(*entry), time.Now()
	ttl, ok := use(e, now)
	if !ok {
		if !now.Before(e.expires.Add(c.keep)) {
			c.drop(el)
		}
		return nil
	}
	c.order.MoveToFront(el)
	m := e.msg.Copy()
	for _, section := range [][]dns.RR{m.Answer, m.Ns, m.Extra} {
		for _, rr := range section {
			if h := rr.Header(); h.Rrtype != dns.TypeOPT {
				h.Ttl = ttl(h.Ttl)
			}
		}
	}
	return m
}

func (c *cache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.items)
	c.order.Init()
	c.age++
}

func (c *cache) ageNow() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.age
}
