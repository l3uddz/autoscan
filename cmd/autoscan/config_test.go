package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestRelativeBinaryInDeletedWorkingDirectory verifies getBinaryPath panics with a getwd error when invoked with a
// relative argv[0] from a deleted directory.
func TestRelativeBinaryInDeletedWorkingDirectory(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.Remove(dir); err != nil {
		t.Skipf("cannot remove the working directory on this system: %v", err)
	}
	original := os.Args[0]
	os.Args[0] = "./autoscan"
	t.Cleanup(func() { os.Args[0] = original })

	defer func() {
		message, ok := recover().(string)
		if !ok || !strings.HasPrefix(message, "getwd:") {
			t.Errorf("expected a working directory error, got %q", message)
		}
	}()
	getBinaryPath()
}

// TestDefaultConfigDirectoryUsesUserConfigDirWhenAvailable verifies defaultConfigDirectory creates the autoscan
// subdirectory under the user config dir with mode 0700.
func TestDefaultConfigDirectoryUsesUserConfigDirWhenAvailable(t *testing.T) {
	binDir := setBinaryPath(t)

	configRoot := filepath.Join(t.TempDir(), "user-config")
	stubUserConfigDir(t, func() (string, error) {
		return configRoot, nil
	})

	dir := defaultConfigDirectory()
	want := filepath.Join(configRoot, "autoscan")
	if dir != want {
		t.Fatalf("expected %s, got %s", want, dir)
	}

	info, err := os.Stat(want)
	if err != nil {
		t.Fatalf("expected config directory %s to exist: %v", want, err)
	}
	// The directory holds the tokens, so only the owner can read it.
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Errorf("config directory mode = %o, want 700", perm)
	}

	if bcd := getBinaryPath(); bcd != binDir {
		t.Fatalf("expected binary dir %s, got %s", binDir, bcd)
	}
}

// TestDefaultConfigDirectoryFallsBackWhenUserConfigDirUnavailable verifies defaultConfigDirectory falls back to the
// binary directory when userConfigDirFunc fails.
func TestDefaultConfigDirectoryFallsBackWhenUserConfigDirUnavailable(t *testing.T) {
	expected := setBinaryPath(t)

	stubUserConfigDir(t, func() (string, error) {
		return "", errors.New("missing home")
	})

	dir := defaultConfigDirectory()
	if dir != expected {
		t.Fatalf("expected fallback to binary dir %s, got %s", expected, dir)
	}
}

// TestDefaultConfigDirectoryFallsBackWhenConfigDirCannotBeCreated verifies defaultConfigDirectory falls back to the
// binary directory when creating the user config directory fails.
func TestDefaultConfigDirectoryFallsBackWhenConfigDirCannotBeCreated(t *testing.T) {
	expected := setBinaryPath(t)

	tempFile := filepath.Join(t.TempDir(), "config-root")
	if err := os.WriteFile(tempFile, []byte("x"), 0o644); err != nil {
		t.Fatalf("failed to create temp file: %v", err)
	}

	stubUserConfigDir(t, func() (string, error) {
		return tempFile, nil
	})

	dir := defaultConfigDirectory()
	if dir != expected {
		t.Fatalf("expected fallback to binary dir %s, got %s", expected, dir)
	}
}

// TestApplyDefaultPathsSkipsConfigDirWhenAllPathsSet verifies applyDefaultPaths does not resolve the user config
// directory when config, database, and log paths are already populated.
func TestApplyDefaultPathsSkipsConfigDirWhenAllPathsSet(t *testing.T) {
	stubUserConfigDir(t, func() (string, error) {
		t.Fatal("resolved the user config directory although all paths are set")
		return "", nil
	})

	config, database, logFile := "/config/config.yml", "/config/autoscan.db", "/config/activity.log"
	applyDefaultPaths(&config, &database, &logFile)

	if config != "/config/config.yml" || database != "/config/autoscan.db" || logFile != "/config/activity.log" {
		t.Fatalf("expected paths to stay unchanged, got %s, %s, %s", config, database, logFile)
	}
}

// TestApplyDefaultPathsFillsOnlyEmptyPaths verifies applyDefaultPaths fills only empty path arguments and leaves
// populated ones untouched.
func TestApplyDefaultPathsFillsOnlyEmptyPaths(t *testing.T) {
	setBinaryPath(t)

	configRoot := filepath.Join(t.TempDir(), "user-config")
	stubUserConfigDir(t, func() (string, error) {
		return configRoot, nil
	})

	dir := filepath.Join(configRoot, "autoscan")
	for _, tc := range []struct{ config, database, logFile, wantConfig, wantDB, wantLog string }{
		{"/config", "", "", "/config", filepath.Join(dir, "autoscan.db"), filepath.Join(dir, "activity.log")},
		{"", "/db", "/log", filepath.Join(dir, "config.yml"), "/db", "/log"},
		{"/config", "/db", "", "/config", "/db", filepath.Join(dir, "activity.log")},
	} {
		applyDefaultPaths(&tc.config, &tc.database, &tc.logFile)
		if tc.config != tc.wantConfig || tc.database != tc.wantDB || tc.logFile != tc.wantLog {
			t.Errorf("unexpected paths: %+v", tc)
		}
	}
}

// TestDecodeConfigKeepsDefaultsForUnsetKeys verifies decodeConfig applies default values to omitted top-level keys.
func TestDecodeConfigKeepsDefaultsForUnsetKeys(t *testing.T) {
	c, err := decodeConfig(strings.NewReader("port: 4040\nscan-delay: 1s\n"))
	if err != nil {
		t.Fatalf("decodeConfig returned %v", err)
	}

	if c.Port != 4040 || time.Duration(c.ScanDelay) != time.Second {
		t.Errorf("port and scan delay = %d, %v, want 4040, 1s", c.Port, time.Duration(c.ScanDelay))
	}
	if time.Duration(c.MinimumAge) != 10*time.Minute || time.Duration(c.ScanStats) != time.Hour || !slices.Equal(c.Host, []string{""}) {
		t.Errorf("defaults = %v, %v, %q, want 10m, 1h, [\"\"]", time.Duration(c.MinimumAge), time.Duration(c.ScanStats), c.Host)
	}
}

// TestDecodeConfigAcceptsNumericDurations verifies decodeConfig accepts bare nanosecond integers and rejects invalid
// duration values.
func TestDecodeConfigAcceptsNumericDurations(t *testing.T) {
	c, err := decodeConfig(strings.NewReader("minimum-age: 0\nscan-delay: 5000000000\nscan-stats: 0\n"))
	if err != nil {
		t.Fatalf("decodeConfig returned %v for numeric durations", err)
	}
	if time.Duration(c.MinimumAge) != 0 || time.Duration(c.ScanDelay) != 5*time.Second || time.Duration(c.ScanStats) != 0 {
		t.Errorf("durations = (%v, %v, %v), want (0s, 5s, 0s)",
			time.Duration(c.MinimumAge), time.Duration(c.ScanDelay), time.Duration(c.ScanStats))
	}

	for _, invalid := range []string{"scan-stats: invalid\n", "scan-stats: true\n", "scan-stats: [0]\n"} {
		if _, err := decodeConfig(strings.NewReader(invalid)); err == nil {
			t.Errorf("decodeConfig returned nil error for %q", invalid)
		}
	}
}

// TestDecodeConfigZeroesExplicitNulls verifies explicit YAML nulls keep zero values rather than applying defaults.
func TestDecodeConfigZeroesExplicitNulls(t *testing.T) {
	const input = "minimum-age: null\nscan-delay: ~\nscan-stats:\nport: null\nhost: null\n"
	c, err := decodeConfig(strings.NewReader(input))
	if err != nil {
		t.Fatalf("decodeConfig returned %v", err)
	}
	if time.Duration(c.MinimumAge) != 0 || time.Duration(c.ScanDelay) != 0 || time.Duration(c.ScanStats) != 0 {
		t.Errorf("durations = (%v, %v, %v), want all 0",
			time.Duration(c.MinimumAge), time.Duration(c.ScanDelay), time.Duration(c.ScanStats))
	}
	if c.Port != 0 {
		t.Errorf("port = %d, want 0", c.Port)
	}
	if c.Host != nil {
		t.Errorf("host = %q, want nil", c.Host)
	}
}

// TestDecodeConfigResolvesMergedNulls verifies YAML merge keys and aliases preserve null-vs-default precedence.
func TestDecodeConfigResolvesMergedNulls(t *testing.T) {
	t.Run("Merged nulls zero defaults while omitted keys keep defaults", func(t *testing.T) {
		c, err := decodeConfig(strings.NewReader("<<: {port: null, scan-stats: null}\n"))
		if err != nil {
			t.Fatalf("decodeConfig returned %v", err)
		}
		if c.Port != 0 || time.Duration(c.ScanStats) != 0 {
			t.Errorf("merged nulls = (port=%d, scan-stats=%v), want (0, 0s)", c.Port, time.Duration(c.ScanStats))
		}
		if time.Duration(c.MinimumAge) != 10*time.Minute || time.Duration(c.ScanDelay) != 5*time.Second || !slices.Equal(c.Host, []string{""}) {
			t.Errorf("omitted defaults = (%v, %v, %q), want (10m, 5s, [\"\"])",
				time.Duration(c.MinimumAge), time.Duration(c.ScanDelay), c.Host)
		}
	})

	t.Run("Merged nulls zero every defaulted field", func(t *testing.T) {
		const input = "<<: {minimum-age: null, scan-delay: null, scan-stats: null, port: null, host: null}\n"
		c, err := decodeConfig(strings.NewReader(input))
		if err != nil {
			t.Fatalf("decodeConfig returned %v", err)
		}
		if time.Duration(c.MinimumAge) != 0 || time.Duration(c.ScanDelay) != 0 || time.Duration(c.ScanStats) != 0 {
			t.Errorf("durations = (%v, %v, %v), want all 0",
				time.Duration(c.MinimumAge), time.Duration(c.ScanDelay), time.Duration(c.ScanStats))
		}
		if c.Port != 0 || c.Host != nil {
			t.Errorf("port and host = (%d, %q), want (0, nil)", c.Port, c.Host)
		}
	})

	t.Run("Direct value overrides merged null", func(t *testing.T) {
		c, err := decodeConfig(strings.NewReader("<<: {port: null}\nport: 4040\n"))
		if err != nil {
			t.Fatalf("decodeConfig returned %v", err)
		}
		if c.Port != 4040 {
			t.Errorf("port = %d, want 4040", c.Port)
		}
	})

	t.Run("Direct null overrides merged value", func(t *testing.T) {
		c, err := decodeConfig(strings.NewReader("<<: {port: 4040}\nport: null\n"))
		if err != nil {
			t.Fatalf("decodeConfig returned %v", err)
		}
		if c.Port != 0 {
			t.Errorf("port = %d, want 0", c.Port)
		}
	})

	t.Run("Earlier merged null in sequence overrides later merged value", func(t *testing.T) {
		c, err := decodeConfig(strings.NewReader("<<:\n  - {port: null}\n  - {port: 4040}\n"))
		if err != nil {
			t.Fatalf("decodeConfig returned %v", err)
		}
		if c.Port != 0 {
			t.Errorf("port = %d, want 0", c.Port)
		}
	})

	t.Run("Merged alias to null zeroes default", func(t *testing.T) {
		c, err := decodeConfig(strings.NewReader("scan-delay: &off null\n<<:\n  port: *off\n"))
		if err != nil {
			t.Fatalf("decodeConfig returned %v", err)
		}
		if time.Duration(c.ScanDelay) != 0 || c.Port != 0 {
			t.Errorf("values = (scan-delay=%v, port=%d), want (0s, 0)", time.Duration(c.ScanDelay), c.Port)
		}
	})
}

// TestDecodeConfigRejectsUnknownKey verifies KnownFields decoding rejects unrecognized configuration keys.
func TestDecodeConfigRejectsUnknownKey(t *testing.T) {
	if _, err := decodeConfig(strings.NewReader("prot: 4040\n")); err == nil {
		t.Fatal("decodeConfig returned nil error for an unknown key")
	}
}

// TestDecodeConfigRejectsDuplicateKey verifies YAML decoding rejects duplicate top-level keys.
func TestDecodeConfigRejectsDuplicateKey(t *testing.T) {
	if _, err := decodeConfig(strings.NewReader("port: 3030\nport: 4040\n")); err == nil {
		t.Fatal("decodeConfig returned nil error for a duplicate key")
	}
}

// stubUserConfigDir temporarily replaces userConfigDirFunc for the duration of t.
func stubUserConfigDir(t *testing.T, fn func() (string, error)) {
	t.Helper()
	original := userConfigDirFunc
	userConfigDirFunc = fn
	t.Cleanup(func() {
		userConfigDirFunc = original
	})
}

// setBinaryPath creates a temporary bin directory, points os.Args[0] into it for t, and returns the directory path.
func setBinaryPath(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("failed to create bin dir: %v", err)
	}

	original := os.Args[0]
	os.Args[0] = filepath.Join(binDir, "autoscan")
	t.Cleanup(func() {
		os.Args[0] = original
	})

	return binDir
}

// TestValidateConfig verifies validation errors and warnings across host, port, trigger names, durations, and auth.
func TestValidateConfig(t *testing.T) {
	type Test struct {
		Name         string
		YAML         string
		WantErr      string
		WantWarnings []string
	}

	var testCases = []Test{
		{Name: "Defaults", YAML: "{}"},
		{Name: "Ephemeral port and zero delays", YAML: "port: 0\nminimum-age: 0\nscan-delay: 0\nscan-stats: 0\n"},
		{Name: "Highest port", YAML: "port: 65535\n"},
		{
			Name: "One trigger without a name",
			YAML: "triggers:\n  sonarr:\n    - priority: 1\n",
		},
		{
			Name:    "Empty host list",
			YAML:    "host: []\n",
			WantErr: "host must contain at least one address",
		},
		{
			Name:    "Port out of range",
			YAML:    "port: 70000\n",
			WantErr: "port",
		},
		{
			Name:    "Duplicate trigger names across types",
			YAML:    "triggers:\n  sonarr:\n    - name: arr\n  radarr:\n    - name: arr\n",
			WantErr: `trigger name "arr" is used more than once`,
		},
		{
			Name:    "Two triggers without a name",
			YAML:    "triggers:\n  sonarr:\n    - priority: 1\n    - priority: 2\n",
			WantErr: `trigger name "" is used more than once`,
		},
		{
			Name:    "Trigger named manual",
			YAML:    "triggers:\n  lidarr:\n    - name: manual\n",
			WantErr: `trigger name "manual" is reserved`,
		},
		{
			Name:    "Trigger name below the manual route",
			YAML:    "triggers:\n  sonarr:\n    - name: manual/\n",
			WantErr: `trigger name "manual/" is reserved`,
		},
		{
			Name:    "Trigger name nested under manual",
			YAML:    "triggers:\n  sonarr:\n    - name: manual/extra\n",
			WantErr: `trigger name "manual/extra" is reserved`,
		},
		{
			Name:    "Trigger name starting with slash",
			YAML:    "triggers:\n  sonarr:\n    - name: /sonarr\n",
			WantErr: `trigger name "/sonarr" must not start with /`,
		},
		{
			Name:    "Trigger name with a route pattern",
			YAML:    "triggers:\n  readarr:\n    - name: \"{id}\"\n",
			WantErr: `trigger name "{id}" contains`,
		},
		{
			Name: "Values that work but are likely mistakes",
			YAML: "minimum-age: -1m\nscan-delay: -1s\nscan-stats: -1h\n" +
				"authentication:\n  username: user\n" +
				"triggers:\n  manual:\n    verbosity: loud\n  inotify:\n    - priority: 1\n" +
				"targets:\n  autoscan:\n    - url: http://autoscan:3030\n      password: secret\n",
			WantWarnings: []string{
				"minimum-age is negative, so autoscan uses 0",
				"scan-delay is negative, so autoscan uses 0",
				"scan-stats is negative, so autoscan logs no scan stats",
				"authentication needs a username and a password, so the webhooks run without authentication",
				`manual trigger: verbosity "loud" is not a log level, so it uses the global log level`,
				"inotify-1 has no paths, so it watches nothing",
				"autoscan-1 needs a username and a password, so it sends requests without authentication",
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.Name, func(t *testing.T) {
			c, err := decodeConfig(strings.NewReader(tc.YAML))
			if err != nil {
				t.Fatal(err)
			}
			warnings, err := validateConfig(c)
			if tc.WantErr == "" && err != nil || tc.WantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.WantErr)) {
				t.Errorf("validateConfig error = %v, want %q", err, tc.WantErr)
			}
			if !slices.Equal(warnings, tc.WantWarnings) {
				t.Errorf("warnings = %q, want %q", warnings, tc.WantWarnings)
			}
		})
	}
}
