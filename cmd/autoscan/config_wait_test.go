package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// TestWaitForConfigOpensExistingFile verifies waitForConfig opens a non-empty file immediately without logging a wait.
func TestWaitForConfigOpensExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte("port: 3030\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	logs := captureLogs(t)
	file, err := waitForConfig(path, time.Hour)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	file.Close()
	if logs.Len() != 0 {
		t.Errorf("existing config logged a wait: %s", logs.String())
	}
}

// TestWaitForConfigWaitsForMissingAndEmptyFile verifies loadConfig retries across missing and empty file states and
// logs recovery once content is written.
func TestWaitForConfigWaitsForMissingAndEmptyFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		logs := captureLogs(t)
		path := filepath.Join(t.TempDir(), "config.yml")
		go func() {
			time.Sleep(time.Second)
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				t.Error(err)
			}
			time.Sleep(5 * time.Second)
			if err := os.WriteFile(path, []byte("port: 4040\n"), 0o600); err != nil {
				t.Error(err)
			}
		}()

		start := time.Now()
		c, err := loadConfig(path)
		if err != nil || c.Port != 4040 || time.Since(start) != 10*time.Second {
			t.Fatalf("loadConfig returned port %d, %v after %v, want port 4040 after two retries", c.Port, err, time.Since(start))
		}
		if !strings.Contains(logs.String(), "Found config") {
			t.Errorf("missing recovery notice: %s", logs.String())
		}
	})
}

// TestWaitForConfigReturnsOtherErrors verifies loadConfig surfaces non-ErrNotExist filesystem errors immediately.
func TestWaitForConfigReturnsOtherErrors(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(parent, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := loadConfig(filepath.Join(parent, "config.yml"))
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected a non-ErrNotExist error, got %v", err)
	}
}
