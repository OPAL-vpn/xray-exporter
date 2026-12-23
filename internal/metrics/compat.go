package metrics

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// coreFerrum is the only core besides xray-core that configs are checked on.
const coreFerrum = "ferrum"

// compatCore is the state shared by every config's compatibility checks.
type compatCore struct {
	version string
}

// compatState is one config's last compatibility check.
type compatState struct {
	at time.Time
	ok map[string]bool
}

// SetCompatEnabled switches the compatibility families on or off; off forgets
// every result.
func (s *Snapshot) SetCompatEnabled(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if on {
		if s.compat == nil {
			s.compat = &compatCore{}
		}
		return
	}
	s.compat = nil
	for _, cfg := range s.configs {
		cfg.compat = nil
	}
}

// SetCompat replaces a config's compatibility results. ok holds only the checks
// that have a verdict, so an inconclusive one loses its series.
func (s *Snapshot) SetCompat(config, version string, ok map[string]bool, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()

	cfg, declared := s.configs[config]
	if !declared || s.compat == nil {
		return
	}
	cfg.compat = &compatState{at: at, ok: ok}
	if version != "" {
		s.compat.version = version
	}
}

// collectCompat emits a config's verdicts and their age. A config that was never
// checked reads as checked when it was declared, so checks that never work are
// as visible as checks that stopped.
func collectCompat(ch chan<- prometheus.Metric, config string, cfg *configState) {
	state := cfg.compat
	if state == nil {
		state = &compatState{at: cfg.declaredAt}
	}
	for _, check := range sortedKeys(state.ok) {
		ch <- prometheus.MustNewConstMetric(compatOK.desc, prometheus.GaugeValue, boolValue(state.ok[check]), config, coreFerrum, check)
	}
	ch <- prometheus.MustNewConstMetric(compatTimestamp.desc, prometheus.GaugeValue, unixSeconds(state.at), config, coreFerrum)
}
