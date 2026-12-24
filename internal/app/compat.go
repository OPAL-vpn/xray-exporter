package app

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/OPAL-vpn/xray-exporter/internal/compat"
	"github.com/OPAL-vpn/xray-exporter/internal/config"
	"github.com/OPAL-vpn/xray-exporter/internal/ferrum"
	"github.com/OPAL-vpn/xray-exporter/internal/probe"
	"github.com/OPAL-vpn/xray-exporter/internal/xraycfg"
)

const (
	// compatDownloadTimeout bounds one download of the compatibility checks.
	compatDownloadTimeout = 20 * time.Second
	// The burst only has to show that UDP passes; its quality is measured on
	// xray-core.
	compatSTUNCount   = 5
	compatSTUNSpacing = 100 * time.Millisecond
	compatSTUNTimeout = 5 * time.Second
)

// wakeCompat makes the loop recheck every config; a full buffer drops the wake.
func (a *application) wakeCompat() {
	select {
	case a.compatWake <- struct{}{}:
	default:
	}
}

// compatLoop checks every config at startup, whenever the set changes and then
// every interval of the ferrum block. A wake cuts a running pass short, because
// that pass describes the previous set.
func (a *application) compatLoop(ctx context.Context) {
	for {
		passCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			a.checkCompat(passCtx)
		}()

		woken := false
		select {
		case <-done:
		case <-a.compatWake:
			woken = true
		case <-ctx.Done():
		}
		cancel()
		<-done
		if ctx.Err() != nil {
			return
		}
		if woken {
			continue
		}

		// A nil channel blocks: without the block only a reload can start a pass.
		var next <-chan time.Time
		if cfg, _ := a.ferrumConfig(); cfg != nil {
			next = time.After(cfg.IntervalDur)
		}
		select {
		case <-ctx.Done():
			return
		case <-a.compatWake:
		case <-next:
		}
	}
}

func (a *application) ferrumConfig() (*config.Ferrum, xraycfg.Upstream) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.exporterConfig.Ferrum, a.upstream
}

// checkCompat runs one pass. Ferrum allows one instance per process and the
// checks are not urgent, so configs run one after another.
func (a *application) checkCompat(ctx context.Context) {
	cfg, upstream := a.ferrumConfig()
	if cfg == nil {
		return
	}
	a.refreshMu.Lock()
	cfgs := a.configs
	a.refreshMu.Unlock()

	core := ferrum.Core{Runner: a.env.FerrumRunner, Library: cfg.Library, AssetDir: a.env.XrayAssetDir, Upstream: upstream}
	start := time.Now()
	for _, xc := range cfgs {
		report, err := a.compatChecker(cfg, core, xc.Name).Check(ctx, xc.Raw)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, ferrum.ErrUnavailable) {
			// Every other config would fail the same way. The frozen timestamps
			// show the outage.
			a.logger.Error("ferrum checks skipped", "error", err)
			return
		}
		if err != nil {
			a.logger.Warn("ferrum check failed to run", "config", xc.Name, "error", err)
			continue
		}
		a.logCompat(xc.Name, report)
		a.snap.SetCompat(xc.Name, report.Version, report.Verdicts(), time.Now())
	}
	a.logger.Info("ferrum checks complete", "duration", time.Since(start), "configs", len(cfgs))
}

func (a *application) compatChecker(cfg *config.Ferrum, core ferrum.Core, name string) compat.Checker {
	checker := compat.Checker{
		Core: func(ctx context.Context, raw []byte) (*compat.Tunnel, error) {
			inst, err := core.Start(ctx, raw)
			if err != nil {
				return nil, err
			}
			return &compat.Tunnel{SocksPort: inst.SocksPort, Version: inst.Version, Close: inst.Close, LastFailure: inst.LastFailure}, nil
		},
		Control: func(_ context.Context, raw []byte) (*compat.Tunnel, error) {
			a.mu.RLock()
			manager := a.manager
			a.mu.RUnlock()
			inst, err := manager.StartExtra(xraycfg.Config{Name: name, Raw: raw})
			if err != nil {
				return nil, err
			}
			return &compat.Tunnel{SocksPort: inst.SocksPort, Version: inst.Version, Close: func() { _ = inst.Close() }}, nil
		},
		Unavailable: func(err error) bool { return errors.Is(err, ferrum.ErrUnavailable) },
		TCP: func(ctx context.Context, addr string) error {
			ctx, cancel := context.WithTimeout(ctx, compatDownloadTimeout)
			defer cancel()
			n, err := probe.DownloadBytes(ctx, probe.NewSocksDialer(addr, a.env.ProbeTimeout), cfg.DownloadURL, 0)
			if err != nil {
				// The URL may carry credentials, and it is the same for every config.
				return errors.New(strings.ReplaceAll(err.Error(), cfg.DownloadURL, "download_url"))
			}
			if n == 0 {
				return errors.New("empty download")
			}
			return nil
		},
	}
	if cfg.STUNAddr != "" {
		checker.UDP = func(ctx context.Context, addr string) error {
			res := probe.ProbeSTUN(ctx, addr, cfg.STUNAddr, compatSTUNCount, compatSTUNSpacing, compatSTUNTimeout)
			if res.Up {
				return nil
			}
			if res.Err != nil {
				return res.Err
			}
			return errors.New("no reply")
		}
	}
	return checker
}

// logCompat logs why a check failed; the gauge only says that it did.
func (a *application) logCompat(name string, report compat.Report) {
	for _, r := range report.Results {
		switch {
		case r.Err == nil:
			a.logger.Debug("ferrum check passed", "config", name, "check", r.Check)
		case r.ControlErr != nil:
			a.logger.Info("ferrum check inconclusive, xray-core fails too", "config", name, "check", r.Check,
				"error", r.Err, "xray_error", r.ControlErr)
		default:
			a.logger.Warn("config works on xray-core but not on ferrum", "config", name, "check", r.Check,
				"version", report.Version, "error", r.Err)
		}
	}
}
