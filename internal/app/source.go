package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/OPAL-vpn/xray-exporter/internal/config"
	"github.com/OPAL-vpn/xray-exporter/internal/remnawave"
	"github.com/OPAL-vpn/xray-exporter/internal/xraycfg"
)

// sourcePolicy is the behaviour that differs between a local directory and a
// Remnawave panel.
type sourcePolicy struct {
	// startFailureIsResult makes a config that fails to start a published
	// result rather than a reload error.
	startFailureIsResult bool
	// strictStartup makes a failed or empty first fetch fatal.
	strictStartup bool
	// startLogLevel is how a config that fails to start is logged.
	startLogLevel slog.Level
}

// newSource selects the config source named by cfg. configDir is the default
// directory when the block names no path.
func newSource(cfg *config.ExporterConfig, configDir string) (xraycfg.Source, sourcePolicy, error) {
	if cfg.XrayConfigSource == nil {
		return xraycfg.Directory{Path: configDir}, directoryPolicy(), nil
	}

	// The config layer already rejects an unknown type; repeating the switch here
	// keeps the selection from silently defaulting to a remote source.
	switch cfg.XrayConfigSource.Type {
	case "directory":
		path := configDir
		if cfg.XrayConfigSource.Path != "" {
			path = cfg.XrayConfigSource.Path
		}
		return xraycfg.Directory{Path: path}, directoryPolicy(), nil
	case "remnawave":
		src, err := remnawave.New(cfg.XrayConfigSource.URL, cfg.XrayConfigSource.UserAgent, cfg.XrayConfigSource.Interval)
		if err != nil {
			return nil, sourcePolicy{}, err
		}
		return src, remnawavePolicy(), nil
	default:
		return nil, sourcePolicy{}, errors.New("xray_config_source: type must be directory or remnawave")
	}
}

// sourceHost returns the host of a source that names one; a directory source
// has no remote host to log.
func sourceHost(src xraycfg.Source) string {
	if named, ok := src.(interface{ Host() string }); ok {
		return named.Host()
	}
	return ""
}

// directoryPolicy is hand-written configs: a broken deployment at startup, and a
// failed start is an operator error worth the ERROR level and a reload error.
func directoryPolicy() sourcePolicy {
	return sourcePolicy{strictStartup: true, startLogLevel: slog.LevelError}
}

// remnawavePolicy is panel-provided configs: a failed start is the panel's state
// rather than a deployment error, so it is logged at WARN and still counts as a
// published result.
func remnawavePolicy() sourcePolicy {
	return sourcePolicy{startFailureIsResult: true, startLogLevel: slog.LevelWarn}
}

// fetchSource fetches one complete set, counting the attempt. A readable but
// empty directory is a successful empty set: it advances the success time and
// is not a fetch error.
func (a *application) fetchSource(ctx context.Context) ([]xraycfg.Config, error) {
	a.snap.IncFetch()
	cfgs, err := a.source.Fetch(ctx)
	if errors.Is(err, xraycfg.ErrNoConfigs) {
		a.snap.SetFetchSuccess(time.Now())
		return []xraycfg.Config{}, nil
	}
	if err != nil {
		a.snap.IncFetchError()
		return nil, err
	}
	a.snap.SetFetchSuccess(time.Now())
	a.slowObservatories(cfgs)
	return cfgs, nil
}

// slowObservatories applies observatory_interval to a fetched set. It runs here
// so that every user of a set, instances and compatibility checks alike, gets
// the same bytes. A config it cannot read is kept as it came and fails wherever
// it would have failed without the setting.
func (a *application) slowObservatories(cfgs []xraycfg.Config) {
	a.mu.RLock()
	var interval time.Duration
	if a.exporterConfig != nil {
		interval = a.exporterConfig.ObservatoryIntervalDur
	}
	a.mu.RUnlock()
	if interval <= 0 {
		return
	}

	for i := range cfgs {
		raw, err := xraycfg.SlowObservatory(cfgs[i].Raw, interval)
		if err != nil {
			a.logger.Warn("observatory_interval not applied", "config", cfgs[i].Name)
			continue
		}
		cfgs[i].Raw = raw
	}
}

// initialConfigs fetches the first set. A directory source must yield at least
// one config; a Remnawave failure is soft unless the process runs once.
func (a *application) initialConfigs(ctx context.Context) ([]xraycfg.Config, error) {
	cfgs, err := a.fetchSource(ctx)
	if err != nil {
		if a.policy.strictStartup || a.opts.Once {
			return nil, err
		}
		a.logger.Error("config fetch failed; starting with no configs", "error", err)
		return nil, nil
	}
	// strictStartup is only set for a directory source, where an empty
	// directory is a broken deployment rather than an empty set.
	if len(cfgs) == 0 && a.policy.strictStartup {
		// A directory source's own path is the one the operator configured; any
		// other strict source still names where configs were expected.
		path := a.env.ConfigDir
		if dir, ok := a.source.(xraycfg.Directory); ok {
			path = dir.Path
		}
		return nil, fmt.Errorf("%s: no configs: %w", path, xraycfg.ErrNoConfigs)
	}
	return cfgs, nil
}
