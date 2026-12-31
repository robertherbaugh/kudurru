package devicegate

import (
	"github.com/prometheus/client_golang/prometheus"

	"github.com/robertherbaugh/kudurru/internal/pipeline"
)

// metrics are the counters of a Gate. A label for the device would make one series
// per laptop and show who works when.
type metrics struct {
	auth       [pipeline.DeviceUnavailable + 1]prometheus.Counter
	limited    prometheus.Counter
	collectors []prometheus.Collector
}

func newMetrics() *metrics {
	auth := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "kudurru_device_auth_total",
		Help: "DNS queries that came with a device credential, by the result of the check.",
	}, []string{"result"})
	m := &metrics{limited: prometheus.NewCounter(prometheus.CounterOpts{
		Name: "kudurru_device_rate_limited_total",
		Help: "DNS queries of verified devices refused because the device was over devices.rateLimit.",
	})}
	for i := range m.auth {
		// Every result exists from the start, so that a rate over it is right.
		m.auth[i] = auth.WithLabelValues(pipeline.DeviceDenial(i).String()) //nolint:gosec // G115: a small constant range
	}
	m.collectors = []prometheus.Collector{auth, m.limited}
	return m
}

// Collector returns the metrics kudurru_device_auth_total{result} (the values of
// pipeline.DeviceDenial) and kudurru_device_rate_limited_total. Neither has a label
// for a device.
func (g *Gate) Collector() prometheus.Collector { return g.metrics }

// Describe implements prometheus.Collector.
func (m *metrics) Describe(ch chan<- *prometheus.Desc) {
	for _, c := range m.collectors {
		c.Describe(ch)
	}
}

// Collect implements prometheus.Collector.
func (m *metrics) Collect(ch chan<- prometheus.Metric) {
	for _, c := range m.collectors {
		c.Collect(ch)
	}
}
