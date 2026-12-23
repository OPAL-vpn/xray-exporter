// Package compat checks whether an xray client config that works on xray-core
// also works on another core.
package compat

import (
	"context"
	"fmt"
	"time"

	"github.com/OPAL-vpn/xray-exporter/internal/netutil"
	"github.com/OPAL-vpn/xray-exporter/internal/xraycfg"
)

// The checks, also the values of the check label.
const (
	// CheckStart: the core accepts the config.
	CheckStart = "start"
	// CheckTCP: a download through the tunnel completes.
	CheckTCP = "tcp"
	// CheckUDP: a STUN burst through the tunnel is answered.
	CheckUDP = "udp"
	// CheckFallback: a download completes when every balancer must use its
	// fallback, the path of a user on a slow connection.
	CheckFallback = "fallback"
)

const (
	// attempts and retryDelay cover a core that has no latency results yet right
	// after it starts, and a single lost connection.
	attempts   = 3
	retryDelay = 5 * time.Second
	// logDelay lets the core write the reason of a failure to its log.
	logDelay = 100 * time.Millisecond
)

// Tunnel is one running config.
type Tunnel struct {
	SocksPort int
	Version   string
	Close     func()
	// LastFailure is the core's own reason for the last failure; it may be nil.
	LastFailure func() string
}

// Starter runs one config on a core.
type Starter func(ctx context.Context, raw []byte) (*Tunnel, error)

// Probe sends traffic through the socks inbound at addr.
type Probe func(ctx context.Context, addr string) error

// Checker compares Core with Control, which is xray-core.
type Checker struct {
	Core    Starter
	Control Starter
	// Unavailable tells an error of the core itself from its verdict on a config.
	Unavailable func(error) bool

	TCP Probe
	UDP Probe // nil skips the udp check

	retryDelay time.Duration // zero means the default; tests shorten it
}

// Result is one check. Err is why the core failed; it is nil when the check
// passed.
type Result struct {
	Check string
	Err   error
	// ControlErr is set when xray-core failed the same check, which makes the
	// failure say nothing about the core.
	ControlErr error
}

// Report is every check of one config.
type Report struct {
	Version string
	Results []Result
}

// Verdicts maps each conclusive check to whether the core passed it.
func (r Report) Verdicts() map[string]bool {
	verdicts := make(map[string]bool, len(r.Results))
	for _, result := range r.Results {
		if result.ControlErr == nil {
			verdicts[result.Check] = result.Err == nil
		}
	}
	return verdicts
}

// step is one named probe.
type step struct {
	check string
	probe Probe
}

// Check runs every check of one config. An error means there is no report: the
// core is unavailable or ctx ended.
func (c Checker) Check(ctx context.Context, raw []byte) (Report, error) {
	steps := []step{{CheckTCP, c.TCP}}
	if c.UDP != nil {
		steps = append(steps, step{CheckUDP, c.UDP})
	}
	version, results, err := c.compare(ctx, raw, CheckStart, steps)
	if err != nil {
		return Report{}, err
	}
	report := Report{Version: version, Results: results}
	if results[0].Err != nil {
		return report, nil
	}

	forced, ok, err := xraycfg.ForceFallback(raw)
	if err != nil {
		return Report{}, err
	}
	if !ok {
		return report, nil
	}
	_, results, err = c.compare(ctx, forced, "", []step{{CheckFallback, c.TCP}})
	if err != nil {
		return Report{}, err
	}
	report.Results = append(report.Results, results...)
	return report, nil
}

// compare runs steps on the core and repeats only the failed ones on the
// control. The start itself is reported as startCheck; with an empty startCheck
// a failed start fails every step instead.
func (c Checker) compare(ctx context.Context, raw []byte, startCheck string, steps []step) (string, []Result, error) {
	version, startErr, errs := c.run(ctx, c.Core, raw, steps)
	if ctx.Err() != nil {
		return "", nil, ctx.Err()
	}
	if startErr != nil && c.Unavailable(startErr) {
		return "", nil, startErr
	}

	var results []Result
	var failed []step
	if startCheck != "" {
		results = append(results, Result{Check: startCheck, Err: startErr})
		if startErr != nil {
			steps = nil // nothing ran, so there is nothing to report
		}
	}
	for i, s := range steps {
		err := startErr
		if err == nil {
			err = errs[i]
		}
		results = append(results, Result{Check: s.check, Err: err})
		if err != nil {
			failed = append(failed, s)
		}
	}
	if startErr == nil && len(failed) == 0 {
		return version, results, nil
	}

	_, controlStartErr, controlErrs := c.run(ctx, c.Control, raw, failed)
	if ctx.Err() != nil {
		return "", nil, ctx.Err()
	}
	next := 0
	for i := range results {
		if results[i].Err == nil {
			continue
		}
		results[i].ControlErr = controlStartErr
		if results[i].Check == startCheck {
			continue
		}
		if controlStartErr == nil {
			results[i].ControlErr = controlErrs[next]
		}
		next++
	}
	return version, results, nil
}

// run starts raw on one core and runs every step through it.
func (c Checker) run(ctx context.Context, start Starter, raw []byte, steps []step) (version string, startErr error, errs []error) {
	tunnel, err := start(ctx, raw)
	if err != nil {
		return "", err, nil
	}
	defer tunnel.Close()

	errs = make([]error, len(steps))
	for i, s := range steps {
		errs[i] = c.attempt(ctx, tunnel, s.probe)
	}
	return tunnel.Version, nil, errs
}

// attempt retries probe and returns the first failure, whose log line is the
// least likely to be buried under unrelated ones.
func (c Checker) attempt(ctx context.Context, tunnel *Tunnel, probe Probe) error {
	delay := c.retryDelay
	if delay == 0 {
		delay = retryDelay
	}
	var first error
	for n := range attempts {
		if n > 0 && !sleep(ctx, delay) {
			return ctx.Err()
		}
		err := probe(ctx, netutil.LoopbackAddr(tunnel.SocksPort))
		if err == nil {
			return nil
		}
		if first == nil {
			first = withReason(ctx, tunnel, err)
		}
	}
	return first
}

func withReason(ctx context.Context, tunnel *Tunnel, err error) error {
	if tunnel.LastFailure == nil || !sleep(ctx, logDelay) {
		return err
	}
	if reason := tunnel.LastFailure(); reason != "" {
		return fmt.Errorf("%w; core log: %s", err, reason)
	}
	return err
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
