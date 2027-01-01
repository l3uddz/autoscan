package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/l3uddz/autoscan/processor"
)

// captureLogs redirects the global zerolog logger into a synchronized buffer for the duration of t.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	previous := log.Logger
	log.Logger = zerolog.New(zerolog.SyncWriter(&logs))
	t.Cleanup(func() { log.Logger = previous })
	return &logs
}

// TestLoggerVerbosity verifies verbosity counts 0, 1, and 2 select info, debug, and trace levels respectively.
func TestLoggerVerbosity(t *testing.T) {
	for count, level := range []zerolog.Level{zerolog.InfoLevel, zerolog.DebugLevel, zerolog.TraceLevel} {
		logger := newLogger(filepath.Join(t.TempDir(), "activity.log"), count)
		if got := logger.GetLevel(); got != level {
			t.Errorf("verbosity %d selected %v, want %v", count, got, level)
		}
	}
}

// TestRunReportsListenFailureAfterSetup verifies run logs unauthenticated-webhook warnings, closes the datastore
// cleanly, and returns the listen error on invalid host configuration.
func TestRunReportsListenFailureAfterSetup(t *testing.T) {
	logs := captureLogs(t)
	previous := cli
	t.Cleanup(func() { cli = previous })
	cli.Config = writeTestConfig(t, "host: ['127.0.0.1:65536']\n")
	cli.Database = filepath.Join(t.TempDir(), "autoscan.db")
	if err := run("test"); err == nil || !strings.Contains(err.Error(), "start web server") {
		t.Fatalf("run returned %v, want a listen error", err)
	}
	if !strings.Contains(logs.String(), "without authentication") || strings.Contains(logs.String(), "Failed closing datastore") {
		t.Errorf("Unexpected startup warnings: %s", logs.String())
	}
}

// TestServeWithoutTargetsReportsTriggersOnly verifies serveAndWait logs the no-targets warning instead of claiming
// the processor started when targetCount is zero.
func TestServeWithoutTargetsReportsTriggersOnly(t *testing.T) {
	logs := captureLogs(t)
	proc, _ := newRouterTestProcessor(t, processor.Config{})
	var c config
	c.Host = []string{"127.0.0.1"}
	app := runtimeApp{config: c, proc: proc, router: mustRouter(t, c, proc)}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	log.Logger = log.Logger.Hook(zerolog.HookFunc(func(_ *zerolog.Event, _ zerolog.Level, message string) {
		if message == "Initialised" {
			cancel()
		}
	}))
	if err := serveAndWait(ctx, "test", app); !errors.Is(err, context.Canceled) {
		t.Fatalf("serveAndWait returned %v, want cancellation after startup", err)
	}
	if !strings.Contains(logs.String(), "No targets initialised") || strings.Contains(logs.String(), "Processor started") {
		t.Errorf("wrong processor state at startup: %s", logs.String())
	}
}

// TestInvalidConfigExitsBeforeCreatingDatabase verifies main exits 1 on invalid config without creating the SQLite
// database file.
func TestInvalidConfigExitsBeforeCreatingDatabase(t *testing.T) {
	home := t.TempDir()
	db := filepath.Join(home, "autoscan.db")
	code, output := runProcess(t, home, nil, "--config", writeTestConfig(t, "host: []\n"), "--database", db)
	if code != 1 || !strings.Contains(output, "host must contain") {
		t.Errorf("invalid config: exit %d, output %s", code, output)
	}
	if _, err := os.Stat(db); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("invalid config should leave the database absent, stat returned %v", err)
	}
}
