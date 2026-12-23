package metrics

import "testing"

func TestCompatSeries(t *testing.T) {
	snap := New()
	snap.Seed("nl1", nil, nil, seedTime)

	snap.SetCompat("nl1", "26.11.10", map[string]bool{"start": true}, secondTime)
	if got := samplesNamed(gatherSamples(t, snap), "xray_compat_ok"); len(got) != 0 {
		t.Fatalf("series without the block: %v", got)
	}

	snap.SetCompatEnabled(true)
	if got := mustSample(t, gatherSamples(t, snap), "xray_compat_timestamp_seconds", labels("config", "nl1", "core", "ferrum")); got != timestampSeconds(seedTime) {
		t.Errorf("timestamp before the first check = %v, want the seed time", got)
	}
	snap.SetCompat("nl1", "26.11.10", map[string]bool{"start": true, "udp": true, "fallback": false}, secondTime)
	snap.SetCompat("gone", "26.11.10", map[string]bool{"start": true}, secondTime)
	samples := gatherSamples(t, snap)
	if got := mustSample(t, samples, "xray_compat_ok", labels("config", "nl1", "core", "ferrum", "check", "fallback")); got != 0 {
		t.Errorf("fallback = %v, want 0", got)
	}
	if got := mustSample(t, samples, "xray_compat_timestamp_seconds", labels("config", "nl1", "core", "ferrum")); got != timestampSeconds(secondTime) {
		t.Errorf("timestamp = %v", got)
	}
	mustSample(t, samples, "xray_compat_core_info", labels("core", "ferrum", "version", "26.11.10"))
	if got := samplesNamed(samples, "xray_compat_ok"); len(got) != 3 {
		t.Errorf("series = %v, want none for an undeclared config", got)
	}

	// A check that became inconclusive must not keep its old verdict.
	snap.SetCompat("nl1", "26.11.10", map[string]bool{"start": true}, secondTime)
	mustNoSample(t, gatherSamples(t, snap), "xray_compat_ok", labels("config", "nl1", "core", "ferrum", "check", "fallback"))

	snap.SetCompatEnabled(false)
	snap.SetCompatEnabled(true)
	if got := samplesNamed(gatherSamples(t, snap), "xray_compat_ok"); len(got) != 0 {
		t.Errorf("series kept after the block was removed: %v", got)
	}
}
