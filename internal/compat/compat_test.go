package compat

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"
)

const (
	corePort    = 1001
	controlPort = 1002

	plainConfig = `{"outbounds":[{"protocol":"freedom"}]}`
	chainConfig = `{"burstObservatory":{},"outbounds":[{"tag":"p-1","protocol":"vless"},{"tag":"block","protocol":"blackhole"}],
		"routing":{"balancers":[{"tag":"b","selector":["p-"],"fallbackTag":"block"}]}}`
)

var errDown = errors.New("ferrum missing")

// starter fails with err, or runs a tunnel on port.
func starter(port int, err error) Starter {
	return func(context.Context, []byte) (*Tunnel, error) {
		if err != nil {
			return nil, err
		}
		return &Tunnel{SocksPort: port, Version: "26.11.10", Close: func() {}}, nil
	}
}

// failOn fails on the listed ports.
func failOn(ports ...string) Probe {
	return func(_ context.Context, addr string) error {
		for _, port := range ports {
			if strings.HasSuffix(addr, port) {
				return errors.New("EOF")
			}
		}
		return nil
	}
}

func TestCheckVerdicts(t *testing.T) {
	reject := errors.New("rejected")
	cases := []struct {
		name          string
		config        string
		core, control error
		tcp, udp      Probe
		want          map[string]bool
	}{
		{name: "all good", config: chainConfig, tcp: failOn(), udp: failOn(),
			want: map[string]bool{"start": true, "tcp": true, "udp": true, "fallback": true}},
		{name: "no balancer, no fallback check", config: plainConfig, tcp: failOn(),
			want: map[string]bool{"start": true, "tcp": true}},
		{name: "only the core rejects it", config: chainConfig, core: reject, tcp: failOn(),
			want: map[string]bool{"start": false}},
		{name: "both reject it", config: chainConfig, core: reject, control: reject, tcp: failOn(),
			want: map[string]bool{}},
		{name: "only the core drops udp", config: plainConfig, tcp: failOn(), udp: failOn("1001"),
			want: map[string]bool{"start": true, "tcp": true, "udp": false}},
		{name: "the node is down", config: plainConfig, tcp: failOn("1001", "1002"), udp: failOn("1001"),
			want: map[string]bool{"start": true, "udp": false}},
		{name: "control cannot start", config: plainConfig, control: reject, tcp: failOn("1001"),
			want: map[string]bool{"start": true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Checker{Core: starter(corePort, tc.core), Control: starter(controlPort, tc.control),
				Unavailable: func(error) bool { return false }, TCP: tc.tcp, UDP: tc.udp, retryDelay: time.Millisecond}
			report, err := c.Check(context.Background(), []byte(tc.config))
			if err != nil {
				t.Fatalf("Check: %v", err)
			}
			if got := report.Verdicts(); !maps.Equal(got, tc.want) {
				t.Errorf("verdicts = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestCheckFallbackUsesTheRewrittenConfig pins that a config which works on its
// normal path still fails on its fallback path.
func TestCheckFallbackUsesTheRewrittenConfig(t *testing.T) {
	c := Checker{Control: starter(controlPort, nil), Unavailable: func(error) bool { return false },
		TCP: failOn("1003"), retryDelay: time.Millisecond}
	c.Core = func(ctx context.Context, raw []byte) (*Tunnel, error) {
		if strings.Contains(string(raw), "192.0.2.1") {
			return starter(1003, nil)(ctx, raw)
		}
		return starter(corePort, nil)(ctx, raw)
	}
	report, err := c.Check(context.Background(), []byte(chainConfig))
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if want := map[string]bool{"start": true, "tcp": true, "fallback": false}; !maps.Equal(report.Verdicts(), want) {
		t.Errorf("verdicts = %v, want %v", report.Verdicts(), want)
	}
}

func TestCheckRetriesAndExplains(t *testing.T) {
	calls := 0
	flaky := func(context.Context, string) error {
		if calls++; calls < attempts {
			return errors.New("EOF")
		}
		return nil
	}
	c := Checker{Core: starter(corePort, nil), Control: starter(controlPort, nil),
		Unavailable: func(error) bool { return false }, TCP: flaky, retryDelay: time.Millisecond}
	report, err := c.Check(context.Background(), []byte(plainConfig))
	if err != nil || !report.Verdicts()["tcp"] {
		t.Errorf("report = %+v, err = %v, want tcp to pass on the last attempt", report, err)
	}

	c.TCP = failOn("1001")
	c.Core = func(context.Context, []byte) (*Tunnel, error) {
		return &Tunnel{SocksPort: corePort, Close: func() {}, LastFailure: func() string { return "depth exceeded" }}, nil
	}
	report, err = c.Check(context.Background(), []byte(plainConfig))
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if got := report.Results[1].Err; got == nil || !strings.Contains(got.Error(), "EOF; core log: depth exceeded") {
		t.Errorf("error = %v, want the core's reason", got)
	}
}

func TestCheckReportsNothingWhenTheCoreIsUnavailable(t *testing.T) {
	c := Checker{Core: starter(0, errDown), Control: starter(controlPort, nil),
		Unavailable: func(err error) bool { return errors.Is(err, errDown) }, TCP: failOn()}
	if report, err := c.Check(context.Background(), []byte(plainConfig)); !errors.Is(err, errDown) {
		t.Errorf("Check = %+v, %v, want the core's own error", report, err)
	}
}
