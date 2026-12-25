package xraycfg

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"
)

const observatoryProfile = `{
	"burstObservatory": {"subjectSelector": ["p-"], "pingConfig": {"destination": "https://ok.test/", "Interval": "1m", "sampling": 3, "timeout": "3s"}},
	"observatory": {"subjectSelector": ["p-"], "probeinterval": "60s"},
	"outbounds": [{"tag": "p-1", "protocol": "vless", "settings": {"port": 443}}]}`

func TestSlowObservatory(t *testing.T) {
	out, err := SlowObservatory([]byte(observatoryProfile), 10*time.Minute)
	if err != nil {
		t.Fatalf("SlowObservatory: %v", err)
	}
	var got struct {
		Burst struct {
			Ping map[string]any `json:"pingConfig"`
		} `json:"burstObservatory"`
		Plain map[string]any `json:"observatory"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	ping := got.Burst.Ping
	if ping["interval"] != "10m0s" || ping["sampling"] != 1.0 {
		t.Errorf("pingConfig = %v, want interval 10m0s and sampling 1", ping)
	}
	if ping["destination"] != "https://ok.test/" || ping["timeout"] != "3s" {
		t.Errorf("pingConfig = %v, want the other settings kept", ping)
	}
	if _, kept := ping["Interval"]; kept {
		t.Error("the profile's own interval is still there under another spelling")
	}
	if got.Plain["probeInterval"] != "10m0s" || len(got.Plain) != 2 {
		t.Errorf("observatory = %v, want one interval key, 10m0s", got.Plain)
	}

	again, err := SlowObservatory([]byte(observatoryProfile), 10*time.Minute)
	if err != nil || !bytes.Equal(out, again) {
		t.Errorf("a second rewrite of the same profile differs (err %v)", err)
	}
}

func TestSlowObservatoryLeavesProfileAlone(t *testing.T) {
	for name, raw := range map[string]string{
		"no observatory":       `{"outbounds": [ {"protocol": "freedom"} ]}`,
		"burst already slower": `{"burstObservatory": {"pingConfig": {"interval": "30m", "sampling": 2}}}`,
		"plain already slower": `{"observatory": {"probeInterval": "1h"}}`,
		"burst already equal":  `{"burstObservatory": {"pingConfig": {"interval": "10m", "sampling": 1}}}`,
		"an array":             `[]`,
		"a string":             `"x"`,
	} {
		out, err := SlowObservatory([]byte(raw), 10*time.Minute)
		if err != nil || string(out) != raw {
			t.Errorf("%s: got %s, err %v, want the input unchanged", name, out, err)
		}
	}
}

// Xray refuses to start each of these, so rewriting one would report a broken
// config as running.
func TestSlowObservatoryKeepsWhatXrayRejects(t *testing.T) {
	for name, raw := range map[string]string{
		"no pingConfig":           `{"burstObservatory": {"subjectSelector": ["p-"]}}`,
		"a null pingConfig":       `{"burstObservatory": {"pingConfig": null}}`,
		"pingConfig is an array":  `{"burstObservatory": {"pingConfig": []}}`,
		"a numeric interval":      `{"burstObservatory": {"pingConfig": {"interval": 60}}}`,
		"a null interval":         `{"burstObservatory": {"pingConfig": {"interval": null}}}`,
		"an unknown unit":         `{"burstObservatory": {"pingConfig": {"interval": "1 minute"}}}`,
		"a string sampling":       `{"burstObservatory": {"pingConfig": {"interval": "1m", "sampling": "3"}}}`,
		"a fractional sampling":   `{"burstObservatory": {"pingConfig": {"interval": "1m", "sampling": 1.5}}}`,
		"a numeric probeInterval": `{"observatory": {"probeInterval": 60}}`,
	} {
		out, err := SlowObservatory([]byte(raw), 10*time.Minute)
		if err != nil || string(out) != raw {
			t.Errorf("%s: got %s, err %v, want the input unchanged", name, out, err)
		}
	}
}

func TestSlowObservatoryDefaultsAndErrors(t *testing.T) {
	for name, raw := range map[string]string{
		"no interval":     `{"burstObservatory": {"pingConfig": {}}}`,
		"a null sampling": `{"burstObservatory": {"pingConfig": {"sampling": null}}}`,
	} {
		out, err := SlowObservatory([]byte(raw), 10*time.Minute)
		if err != nil || !bytes.Contains(out, []byte(`{"interval":"10m0s","sampling":1}`)) {
			t.Errorf("%s: got %s, err %v, want the interval added", name, out, err)
		}
	}
	if _, err := SlowObservatory([]byte("{"), time.Minute); err == nil {
		t.Error("invalid JSON: want an error")
	}
}

func TestSlowObservatoryOtherSpellingsAndSampling(t *testing.T) {
	for name, raw := range map[string]string{
		"pingConfig in another spelling": `{"burstObservatory": {"pingconfig": {"interval": "1m", "Sampling": 3}}}`,
		"equal interval, longer window":  `{"burstObservatory": {"pingConfig": {"interval": "10m", "sampling": 3}}}`,
	} {
		out, err := SlowObservatory([]byte(raw), 10*time.Minute)
		want := `{"interval":"10m0s","sampling":1}}}`
		if err != nil || !bytes.HasSuffix(out, []byte(want)) || bytes.Count(bytes.ToLower(out), []byte("pingconfig")) != 1 {
			t.Errorf("%s: got %s, err %v, want one pingConfig with %s", name, out, err, want)
		}
	}

	// Rewriting only the first value would repair a profile that fails today.
	if _, err := SlowObservatory([]byte(`{"observatory": {}} trailing`), time.Minute); err == nil {
		t.Error("data after the config: want an error")
	}
}
