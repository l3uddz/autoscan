package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// TestRapidConfigDurationCompatibility verifies bare nanosecond integers, Go duration strings, merged overrides,
// defaults, and negative-duration warnings agree across generated values.
func TestRapidConfigDurationCompatibility(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		ns := rapid.Int64().Draw(t, "nanoseconds")
		port := rapid.IntRange(0, 65535).Draw(t, "port")
		input := fmt.Sprintf("<<: {minimum-age: %d, scan-delay: null, port: 1}\nscan-delay: %s\nport: %d\n", ns, time.Duration(ns), port)
		cfg, warnings, err := parseConfig(strings.NewReader(input))
		if err != nil {
			t.Fatal(err)
		}
		if int64(cfg.MinimumAge) != ns || int64(cfg.ScanDelay) != ns || cfg.Port != port || time.Duration(cfg.ScanStats) != time.Hour {
			t.Fatalf("config %q produced age %d, delay %d, port %d, stats %d", input, cfg.MinimumAge, cfg.ScanDelay, cfg.Port, cfg.ScanStats)
		}
		if ns < 0 {
			if len(warnings) != 2 || !strings.Contains(warnings[0], "minimum-age") || !strings.Contains(warnings[1], "scan-delay") {
				t.Fatalf("missing negative duration warnings: %q", warnings)
			}
		} else if len(warnings) != 0 {
			t.Fatalf("unexpected warnings: %q", warnings)
		}
	})
}

// TestRapidConfigRejectsConflictingRoutes verifies parseConfig accepts distinct webhook routes and rejects duplicate,
// leading-slash, manual-reserved, and pattern-character names.
func TestRapidConfigRejectsConflictingRoutes(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		name := rapid.StringMatching(`[a-z]{1,8}/[a-z]{1,8}`).Draw(t, "route")
		good := "shows/" + name
		bad := rapid.SampledFrom([]string{good, "/" + name, "manual/" + name, name + "/*", name + "/{id}"}).Draw(t, "conflict")
		for _, other := range []string{"movies/" + name, bad} {
			input := fmt.Sprintf("triggers:\n  sonarr: [{name: %q}]\n  radarr: [{name: %q}]\n", good, other)
			_, _, err := parseConfig(strings.NewReader(input))
			if (err != nil) != (other == bad) {
				t.Fatalf("routes %q and %q: %v", good, other, err)
			}
		}
	})
}
