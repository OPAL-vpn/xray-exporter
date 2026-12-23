package ferrum

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/OPAL-vpn/xray-exporter/internal/xraycfg"
)

// runner writes a shell script that stands in for ferrum-runner.
func runner(t *testing.T, body string) Core {
	t.Helper()
	path := filepath.Join(t.TempDir(), "runner")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatalf("write runner: %v", err)
	}
	return Core{Runner: path, Library: "lib.so", Upstream: xraycfg.Upstream{Host: "1.1.1.1", Port: 53}}
}

func TestStartFailures(t *testing.T) {
	const config = `{"outbounds":[{"protocol":"freedom"}]}`
	cases := []struct {
		name, script string
		unavailable  bool
		want         string
	}{
		{"library does not load", `echo "lib.so: cannot open" >&2; exit 2`, true, "cannot open"},
		{"config rejected", `echo "version 26.11.10" >&3; read -r n; echo "error invalid UUID" >&3; exit 1`, false, "invalid UUID"},
		{"config crashes the core", `echo "version 26.11.10" >&3; read -r n; echo "panicked at x" >&2; echo "note: run with RUST_BACKTRACE=1" >&2; exit 134`, false, "crashed: panicked at x"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runner(t, tc.script).Start(context.Background(), []byte(config))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
			if got := errors.Is(err, ErrUnavailable); got != tc.unavailable {
				t.Errorf("unavailable = %v, want %v (%v)", got, tc.unavailable, err)
			}
		})
	}

	missing := Core{Runner: filepath.Join(t.TempDir(), "absent")}
	if _, err := missing.Start(context.Background(), []byte(config)); !errors.Is(err, ErrUnavailable) {
		t.Errorf("missing runner: %v, want ErrUnavailable", err)
	}
}

func TestStartStopsAHungRunner(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := runner(t, `echo "version 1" >&3; exec sleep 60`).Start(ctx, []byte(`{"outbounds":[{}]}`))
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
}
