//go:build integration

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/OPAL-vpn/xray-exporter/internal/metrics"
)

// chainConfig is a staged "Auto" config: every balancer falls back through a
// loopback outbound to the next one, and the last one to a blackhole. Its proxy
// is a freedom outbound, so no remote host is involved.
func chainConfig(t *testing.T, loopbacks int, ping string) string {
	t.Helper()
	type object = map[string]any
	outbounds := []object{
		{"tag": "proxy-1", "protocol": "freedom", "settings": object{"finalRules": []object{{"action": "allow", "ip": []string{"127.0.0.1/32"}}}}},
		{"tag": "block", "protocol": "blackhole"},
	}
	var rules, balancers []object
	for stage := 1; stage <= loopbacks+1; stage++ {
		tag, fallback := fmt.Sprintf("stage%d", stage), "block"
		if stage <= loopbacks {
			fallback = fmt.Sprintf("next%d", stage+1)
			in := fmt.Sprintf("in%d", stage+1)
			outbounds = append(outbounds, object{"tag": fallback, "protocol": "loopback", "settings": object{"inboundTag": in}})
			rules = append(rules, object{"inboundTag": []string{in}, "balancerTag": fmt.Sprintf("stage%d", stage+1)})
		}
		balancers = append(balancers, object{"tag": tag, "selector": []string{"proxy-"}, "fallbackTag": fallback,
			"strategy": object{"type": "leastLoad", "settings": object{"expected": 1, "maxRTT": "2s"}}})
	}
	rules = append(rules, object{"network": "tcp,udp", "balancerTag": "stage1"})
	raw, err := json.Marshal(object{
		"outbounds": outbounds,
		"routing":   object{"rules": rules, "balancers": balancers},
		"burstObservatory": object{"subjectSelector": []string{"proxy-"},
			"pingConfig": object{"destination": ping, "interval": "10s", "sampling": 1, "timeout": "2s"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// TestFerrumLoopbackDepth replays the incident this check exists for: Ferrum
// drops a connection after 16 loopback outbounds, xray-core does not, and only
// the fallback path is that long. It needs Incy's library:
//
//	FERRUM_LIBRARY=.../libxray_ffi.so FERRUM_RUNNER=.../ferrum-runner \
//	  go test -tags integration -run Ferrum ./internal/app
func TestFerrumLoopbackDepth(t *testing.T) {
	library, runner := os.Getenv("FERRUM_LIBRARY"), os.Getenv("FERRUM_RUNNER")
	if library == "" || runner == "" {
		t.Skip("FERRUM_LIBRARY and FERRUM_RUNNER are not set")
	}
	files := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("x"), 1<<20))
	}))
	defer files.Close()

	dir := t.TempDir()
	writeXrayConfig(t, dir, "short", chainConfig(t, 7, files.URL))
	writeXrayConfig(t, dir, "long", chainConfig(t, 21, files.URL))
	env := startupEnv(t, exporterConfigFile(t, fmt.Sprintf(
		"ferrum:\n  library: %s\n  download_url: %s\n  stun_addr: %s\n", library, files.URL, testSTUNResponder(t))), dir)
	env.FerrumRunner = runner

	var logs bytes.Buffer
	a, err := newApplication(env, Options{}, slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatalf("newApplication: %v", err)
	}
	defer a.close()
	a.checkCompat(context.Background())

	for _, want := range []struct {
		config, check string
		value         float64
	}{
		{"short", "start", 1}, {"short", "tcp", 1}, {"short", "udp", 1}, {"short", "fallback", 1},
		{"long", "start", 1}, {"long", "tcp", 1}, {"long", "udp", 1}, {"long", "fallback", 0},
	} {
		assertCompat(t, a.snap, want.config, want.check, want.value)
	}
	if !strings.Contains(logs.String(), "loopback routing depth exceeded") {
		t.Errorf("log does not carry Ferrum's reason:\n%s", logs.String())
	}
}

func assertCompat(t *testing.T, snap *metrics.Snapshot, config, check string, want float64) {
	t.Helper()
	got, ok := snapValue(t, snap, "xray_compat_ok", "config", config, "core", "ferrum", "check", check)
	if !ok || got != want {
		t.Errorf("%s/%s = %v (present %v), want %v", config, check, got, ok, want)
	}
}
