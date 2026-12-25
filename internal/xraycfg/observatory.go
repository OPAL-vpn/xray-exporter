package xraycfg

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// SlowObservatory rewrites raw so that the profile's own observatories probe no
// more often than every interval. It returns raw itself when there is nothing to
// change, and the same bytes for the same input otherwise.
//
// An observatory is slowed rather than removed because a leastPing balancer
// picks only among members with a live result. The burst kind also gets a
// sampling of 1: sampling does not change the request rate, it is the number of
// intervals in which one success keeps a path alive, so 1 lets a dead path drop
// out after one or two intervals instead of several.
func SlowObservatory(raw []byte, interval time.Duration) ([]byte, error) {
	// The decoder alone would stop after the first value and drop the rest.
	if !json.Valid(raw) {
		return nil, errors.New("invalid JSON")
	}
	var value any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // keep every number as written
	if err := dec.Decode(&value); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	doc, isObject := value.(map[string]any)
	if !isObject {
		return raw, nil
	}

	changed := false
	for _, burst := range objects(doc, "burstObservatory") {
		pings := objects(burst, "pingConfig")
		if len(pings) == 0 {
			ping := make(map[string]any)
			replaceKey(burst, "pingConfig", ping)
			pings = append(pings, ping)
		}
		for _, ping := range pings {
			own := shortestInterval(ping, "interval")
			if own > interval || own == interval && singleSample(ping) {
				continue
			}
			replaceKey(ping, "interval", interval.String())
			replaceKey(ping, "sampling", 1)
			changed = true
		}
	}
	for _, plain := range objects(doc, "observatory") {
		if shortestInterval(plain, "probeInterval") >= interval {
			continue
		}
		replaceKey(plain, "probeInterval", interval.String())
		changed = true
	}
	if !changed {
		return raw, nil
	}
	return json.Marshal(doc)
}

// xray matches keys case-insensitively, so the helpers below do too: a leftover
// spelling could otherwise win over the value written here.

// objects returns the objects stored under name.
func objects(obj map[string]any, name string) []map[string]any {
	var found []map[string]any
	for key, value := range obj {
		if child, isObject := value.(map[string]any); isObject && strings.EqualFold(key, name) {
			found = append(found, child)
		}
	}
	return found
}

// replaceKey leaves value under name as the only spelling of that key.
func replaceKey(obj map[string]any, name string, value any) {
	for key := range obj {
		if strings.EqualFold(key, name) {
			delete(obj, key)
		}
	}
	obj[name] = value
}

// shortestInterval is the shortest duration stored under name. A missing or
// unreadable one counts as zero: xray's own default, one minute, is shorter
// than any interval worth setting.
func shortestInterval(obj map[string]any, name string) time.Duration {
	var shortest time.Duration
	found := false
	for key, value := range obj {
		if !strings.EqualFold(key, name) {
			continue
		}
		text, _ := value.(string)
		d, err := time.ParseDuration(text)
		if err != nil {
			return 0
		}
		if !found || d < shortest {
			shortest, found = d, true
		}
	}
	return shortest
}

// singleSample reports whether the sampling window is already one interval.
func singleSample(ping map[string]any) bool {
	found := false
	for key, value := range ping {
		if strings.EqualFold(key, "sampling") {
			if value != json.Number("1") {
				return false
			}
			found = true
		}
	}
	return found
}
