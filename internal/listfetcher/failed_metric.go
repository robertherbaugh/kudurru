package listfetcher

import (
	"sync"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/robertherbaugh/kudurru/internal/zonecache"
)

// failedCollector exports the lists that did not load completely on this node, read
// from the objects that answer DNS at the time of the scrape.
type failedCollector struct {
	read func(use func(zonecache.ObjectSet))
	desc *prometheus.Desc

	mu sync.Mutex
	// last is list name -> failed, as of the last read that found objects.
	last map[string]bool
}

// NewFailedCollector returns the collector of kudurru_blocklist_failed. read
// calls use at most once with the served objects, and not at all when it
// cannot get them; use does not retain them. The stores differ in what serves
// DNS: the zone cache, or the complete serving generation of SQLite.
//
// Without objects the collector repeats the previous values. On SQLite no
// generation can be captured while a change is prepared, but DNS answers from
// the previous one; a gap in the series would restart the time of an alert.
func NewFailedCollector(read func(use func(zonecache.ObjectSet))) prometheus.Collector {
	return &failedCollector{read: read, desc: prometheus.NewDesc("kudurru_blocklist_failed",
		"1 when the stored version of a BlockList did not load completely on this node, which uses the previous version or what did load.", []string{"list"}, nil)}
}

func (c *failedCollector) Describe(ch chan<- *prometheus.Desc) { ch <- c.desc }

func (c *failedCollector) Collect(ch chan<- prometheus.Metric) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.read(func(objects zonecache.ObjectSet) {
		c.last = map[string]bool{}
		for _, bl := range EnabledBlockLists(objects.BlockLists()) {
			c.last[ListName(bl.Namespace, bl.Name)] = false
		}
		// Also the lists of the service catalog ("service:<id>").
		for name := range objects.Lists().LoadErrors() {
			c.last[name] = true
		}
	})
	for name, failed := range c.last {
		ch <- prometheus.MustNewConstMetric(c.desc, prometheus.GaugeValue, boolGauge(failed), name)
	}
}
