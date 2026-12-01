// Package metrics is a dependency-free Prometheus text exposition for the
// counters and gauges AgentCollab publishes at /api/v1/metrics.
package metrics

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// Registry holds counters (atomic uint64 bit patterns of float64) and gauges
// (guarded by mu). It is safe for concurrent use.
type Registry struct {
	mu       sync.RWMutex
	counters map[string]*uint64
	gauges   map[string]float64
	help     map[string]string
}

// New builds an empty registry.
func New() *Registry {
	return &Registry{counters: map[string]*uint64{}, gauges: map[string]float64{}, help: map[string]string{}}
}

// Counter returns a counter for atomic increments.
func (r *Registry) Counter(name, help string) *Counter {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.counters[name]
	if !ok {
		v = new(uint64)
		r.counters[name] = v
		r.help[name] = help
	}
	return &Counter{v: v}
}

// Gauge records a point-in-time value.
func (r *Registry) Gauge(name, help string, value float64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gauges[name] = value
	r.help[name] = help
}

// Counter is an atomic monotonic counter. Integer counts are stored directly
// and rendered as integers, so no float bit-pattern round trip is involved.
type Counter struct{ v *uint64 }

// Add increments by n.
func (c *Counter) Add(n uint64) { atomic.AddUint64(c.v, n) }

// Value reads the counter.
func (c *Counter) Value() uint64 { return atomic.LoadUint64(c.v) }

// Render formats every metric in Prometheus text exposition format.
func (r *Registry) Render() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	type sample struct {
		name  string
		help  string
		value string
		kind  string
	}
	samples := make([]sample, 0, len(r.counters)+len(r.gauges))
	for n, v := range r.counters {
		samples = append(samples, sample{n, r.help[n], strconv.FormatUint(atomic.LoadUint64(v), 10), "counter"})
	}
	for n, v := range r.gauges {
		samples = append(samples, sample{n, r.help[n], strconv.FormatFloat(v, 'f', -1, 64), "gauge"})
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i].name < samples[j].name })
	var b strings.Builder
	for _, s := range samples {
		help := s.help
		if help == "" {
			help = "no description"
		}
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n%s %s\n",
			s.name, strings.ReplaceAll(help, "\n", " "), s.name, s.kind, s.name, s.value)
	}
	return b.String()
}