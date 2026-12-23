package xraycfg

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// unreachableProbe is a documentation address (RFC 5737): no observatory probe
// to it can succeed.
const unreachableProbe = "http://192.0.2.1/"

// ForceFallback rewrites raw so that every balancer has to use its fallback, as
// it does for a user whose connection is too slow for all of the balancer's
// limits. A healthy vantage point never takes that path by itself. ok is false
// when no balancer picks by observed latency and has a fallback.
//
// A chain that ends in a blackhole would carry no traffic on any core, so its
// last balancer is pointed at the first outbound it selects from.
func ForceFallback(raw []byte) (out []byte, ok bool, err error) {
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // keep every number as written
	if err := dec.Decode(&doc); err != nil {
		return nil, false, fmt.Errorf("invalid JSON: %w", err)
	}
	if !blindObservatories(doc) {
		return nil, false, nil
	}

	var tags []string
	blackholes := make(map[string]bool)
	for _, item := range list(doc["outbounds"]) {
		outbound, _ := item.(map[string]any)
		tag, _ := outbound["tag"].(string)
		tags = append(tags, tag)
		if outbound["protocol"] == "blackhole" {
			blackholes[tag] = true
		}
	}

	routing, _ := doc["routing"].(map[string]any)
	for _, item := range list(routing["balancers"]) {
		balancer, _ := item.(map[string]any)
		fallback, _ := balancer["fallbackTag"].(string)
		if fallback == "" {
			continue
		}
		ok = true
		if !blackholes[fallback] {
			continue
		}
		if tag := firstSelected(tags, list(balancer["selector"])); tag != "" {
			balancer["fallbackTag"] = tag
		}
	}
	if !ok {
		return nil, false, nil
	}
	out, err = json.Marshal(doc)
	return out, err == nil, err
}

// blindObservatories makes every latency probe fail and reports whether there
// was one.
func blindObservatories(doc map[string]any) bool {
	found := false
	if burst, isObject := doc["burstObservatory"].(map[string]any); isObject {
		ping, _ := burst["pingConfig"].(map[string]any)
		if ping == nil {
			ping = make(map[string]any)
			burst["pingConfig"] = ping
		}
		ping["destination"] = unreachableProbe
		delete(ping, "connectivity")
		found = true
	}
	if plain, isObject := doc["observatory"].(map[string]any); isObject {
		// xray matches keys case-insensitively, and both spellings are in use.
		for key := range plain {
			if strings.EqualFold(key, "probeURL") {
				delete(plain, key)
			}
		}
		plain["probeURL"] = unreachableProbe
		found = true
	}
	return found
}

// firstSelected returns the first outbound tag a selector matches; selectors
// are tag prefixes.
func firstSelected(tags []string, selectors []any) string {
	for _, tag := range tags {
		for _, item := range selectors {
			if prefix, isString := item.(string); isString && tag != "" && strings.HasPrefix(tag, prefix) {
				return tag
			}
		}
	}
	return ""
}

func list(v any) []any {
	items, _ := v.([]any)
	return items
}
