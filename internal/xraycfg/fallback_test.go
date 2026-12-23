package xraycfg

import (
	"encoding/json"
	"testing"
)

func TestForceFallback(t *testing.T) {
	const raw = `{
		"burstObservatory": {"subjectSelector": ["p-"], "pingConfig": {"destination": "https://ok.test/", "connectivity": "https://ok.test/", "interval": "60s"}},
		"observatory": {"probeUrl": "https://ok.test/"},
		"outbounds": [
			{"tag": "direct", "protocol": "freedom"},
			{"tag": "block", "protocol": "blackhole"},
			{"tag": "next2", "protocol": "loopback"},
			{"tag": "p-1", "protocol": "vless", "settings": {"port": 443}}],
		"routing": {"balancers": [
			{"tag": "s1", "selector": ["p-"], "fallbackTag": "next2"},
			{"tag": "s2", "selector": ["p-"], "fallbackTag": "block"}]}}`

	out, ok, err := ForceFallback([]byte(raw))
	if err != nil || !ok {
		t.Fatalf("ForceFallback = ok %v, err %v", ok, err)
	}
	var got struct {
		Burst struct {
			Ping map[string]string `json:"pingConfig"`
		} `json:"burstObservatory"`
		Plain   map[string]string `json:"observatory"`
		Routing struct {
			Balancers []struct{ FallbackTag string }
		}
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Burst.Ping["destination"] != unreachableProbe || got.Burst.Ping["interval"] != "60s" {
		t.Errorf("pingConfig = %v", got.Burst.Ping)
	}
	if _, kept := got.Burst.Ping["connectivity"]; kept {
		t.Error("connectivity check kept")
	}
	if len(got.Plain) != 1 || got.Plain["probeURL"] != unreachableProbe {
		t.Errorf("observatory = %v", got.Plain)
	}
	if b := got.Routing.Balancers; b[0].FallbackTag != "next2" || b[1].FallbackTag != "p-1" {
		t.Errorf("balancers = %+v, want the chain kept and its blackhole end replaced", b)
	}
}

func TestForceFallbackNotApplicable(t *testing.T) {
	for name, raw := range map[string]string{
		"no balancers":   `{"outbounds":[{"protocol":"freedom"}]}`,
		"no observatory": `{"routing":{"balancers":[{"tag":"b","selector":["p"],"fallbackTag":"direct"}]}}`,
		"no fallback":    `{"observatory":{},"routing":{"balancers":[{"tag":"b","selector":["p"]}]}}`,
	} {
		if _, ok, err := ForceFallback([]byte(raw)); ok || err != nil {
			t.Errorf("%s: ok %v, err %v, want neither", name, ok, err)
		}
	}
	if _, _, err := ForceFallback([]byte("[")); err == nil {
		t.Error("malformed JSON accepted")
	}
}
