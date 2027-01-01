package autoscan

import (
	"testing"

	"github.com/rs/zerolog"
)

// TestParseVerbosity verifies empty, unknown, and valid verbosity strings map to the expected zerolog levels.
func TestParseVerbosity(t *testing.T) {
	for _, tc := range []struct {
		input string
		level zerolog.Level
		ok    bool
	}{
		{"", zerolog.NoLevel, false},
		{"unknown", zerolog.NoLevel, false},
		{"debug", zerolog.DebugLevel, true},
	} {
		if level, ok := ParseVerbosity(tc.input); level != tc.level || ok != tc.ok {
			t.Errorf("ParseVerbosity(%q) = %v, %v, want %v, %v", tc.input, level, ok, tc.level, tc.ok)
		}
	}
}
