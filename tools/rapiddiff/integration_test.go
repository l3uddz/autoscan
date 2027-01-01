package main

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestDiffScriptEndToEnd runs .github/scripts/rapid-diff.sh and
// .githooks/pre-push against real temporary Git repositories covering
// uncovered failures, local Rapid passes, cross-module fallback passes,
// valid/bare escape-hatch annotations, skipped tests, and hook behavior.
func TestDiffScriptEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script end-to-end test runs on Unix shells")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq not available")
	}

	repoRoot := findRepoRoot(t)
	tempRepo := initTempGitRepo(t, repoRoot)

	// 1. Add an uncovered executable branch in lib/lib.go -> must FAIL with exact file:line.
	libPath := filepath.Join(tempRepo, "lib", "lib.go")
	writeFile(t, libPath, `package lib

// Classify classifies n.
func Classify(n int) string {
	if n == 999 {
		return "uncovered"
	}
	if n < 0 {
		return "neg"
	}
	return "nonneg"
}
`)
	out, err := runRapidDiffScript(tempRepo, "--base", "master", "--rapid-checks", "20")
	if err == nil {
		t.Fatalf("expected rapid-diff.sh to fail on uncovered branch, got pass:\n%s", out)
	}
	if !strings.Contains(out, "lib/lib.go:6 (func Classify)") {
		t.Fatalf("expected exact file:line diagnostic for lib/lib.go:6, got:\n%s", out)
	}

	// 2. Verify .githooks/pre-push blocks branch push with the same failure,
	//    and allows tag push / branch deletion without failing.
	headOID := strings.TrimSpace(mustGit(t, tempRepo, "rev-parse", "HEAD"))
	hookOut, hookErr := runHook(tempRepo, "refs/heads/feat "+headOID+" refs/heads/feat 0000000000000000000000000000000000000000\n")
	if hookErr == nil {
		t.Fatalf("expected pre-push hook to fail on uncovered code, got:\n%s", hookOut)
	}
	if !strings.Contains(hookOut, "lib/lib.go:6") {
		t.Fatalf("expected pre-push hook output to report lib/lib.go:6, got:\n%s", hookOut)
	}
	delOut, delErr := runHook(tempRepo, "(delete) 0000000000000000000000000000000000000000 refs/heads/old "+headOID+"\n")
	if delErr != nil {
		t.Fatalf("expected pre-push hook to skip branch deletion, got %v:\n%s", delErr, delOut)
	}
	tagOut, tagErr := runHook(tempRepo, "refs/tags/v1.0.0 "+headOID+" refs/tags/v1.0.0 0000000000000000000000000000000000000000\n")
	if tagErr != nil {
		t.Fatalf("expected pre-push hook to skip tag push, got %v:\n%s", tagErr, tagOut)
	}

	// 3. Bare //norapid: with no reason must FAIL immediately.
	writeFile(t, libPath, `package lib

// Classify classifies n.
func Classify(n int) string {
	if n == 999 {
		return "uncovered" //norapid:
	}
	if n < 0 {
		return "neg"
	}
	return "nonneg"
}
`)
	out, err = runRapidDiffScript(tempRepo, "--base", "master", "--rapid-checks", "20")
	if err == nil || !strings.Contains(out, "lib/lib.go:6") || !strings.Contains(out, "non-empty reason") {
		t.Fatalf("expected bare //norapid: to fail at lib/lib.go:6, got err=%v:\n%s", err, out)
	}

	// 4. Bare //nomutant:all with no reason must FAIL immediately.
	writeFile(t, libPath, `package lib

// Classify classifies n.
func Classify(n int) string {
	if n < 0 { //nomutant:all
		return "neg"
	}
	return "nonneg"
}
`)
	out, err = runRapidDiffScript(tempRepo, "--base", "master", "--rapid-checks", "20")
	if err == nil || !strings.Contains(out, "lib/lib.go:5") || !strings.Contains(out, "non-empty reason") {
		t.Fatalf("expected reasonless //nomutant:all to fail at lib/lib.go:5, got err=%v:\n%s", err, out)
	}

	// 5. Valid //norapid: <reason> on an unreachable branch PASSES and logs suppression.
	writeFile(t, libPath, `package lib

// Classify classifies n.
func Classify(n int) string {
	if n == 999 {
		return "uncovered" //norapid: synthetic unreachable wiring test
	}
	if n < 0 {
		return "neg"
	}
	return "nonneg"
}
`)
	out, err = runRapidDiffScript(tempRepo, "--base", "master", "--rapid-checks", "20")
	if err != nil || !strings.Contains(out, "rapid:diff: PASS") || !strings.Contains(out, "suppressed lib/lib.go:6") {
		t.Fatalf("expected valid //norapid: <reason> to pass, got err=%v:\n%s", err, out)
	}

	// 6. Cross-module fallback: modify ONLY lib/lib.go so consumer is NOT in Phase 1;
	//    lib's own TestRapid only draws [-5, 5], while consumer's committed TestRapid
	//    draws n == 42, proving Phase 2 cross-module fallback finds and covers line 6.
	writeFile(t, libPath, `package lib

// Classify classifies n.
func Classify(n int) string {
	if n == 42 {
		return "answer"
	}
	if n < 0 {
		return "neg"
	}
	return "nonneg"
}
`)
	out, err = runRapidDiffScript(tempRepo, "--base", "master", "--rapid-checks", "20")
	if err != nil || !strings.Contains(out, "checking cross-module Rapid coverage") || !strings.Contains(out, "rapid:diff: PASS") {
		t.Fatalf("expected cross-module fallback to pass, got err=%v:\n%s", err, out)
	}

	// 7. Skipped TestRapid* test must FAIL.
	writeFile(t, filepath.Join(tempRepo, "lib", "rapid_test.go"), `package lib

import "testing"

// TestRapidSkipped intentionally skips to test rejection.
func TestRapidSkipped(t *testing.T) {
	t.Skip("skipped")
}
`)
	out, err = runRapidDiffScript(tempRepo, "--base", "master", "--rapid-checks", "20")
	if err == nil || !strings.Contains(out, "skipped rapid property test") {
		t.Fatalf("expected skipped TestRapid* to fail, got err=%v:\n%s", err, out)
	}
}

// findRepoRoot locates the repository root containing go.mod.
func findRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not find go.mod above %s", dir)
		}
		dir = parent
	}
}

// initTempGitRepo creates a self-contained Go module and Git repo on branch
// "master" containing tools/rapiddiff, rapid-diff.sh, pre-push, lib, and consumer.
func initTempGitRepo(t *testing.T, repoRoot string) string {
	t.Helper()
	dir := t.TempDir()

	// Copy go.mod/go.sum dependencies pinned in the host module cache so `go test` runs offline.
	goMod := `module example.com/e2e

go 1.27.0

require (
	go.yaml.in/yaml/v3 v3.0.6
	pgregory.net/rapid v1.3.0
)
`
	writeFile(t, filepath.Join(dir, "go.mod"), goMod)
	copyFile(t, filepath.Join(repoRoot, "go.sum"), filepath.Join(dir, "go.sum"))
	writeFile(t, filepath.Join(dir, ".gremlins.yaml"), "unleash:\n  exclude-files:\n    - '^excluded/'\n")

	// Copy tools/rapiddiff production files and shell scripts.
	for _, name := range []string{"config.go", "coverage.go", "diff.go", "directives.go", "main.go", "packages.go"} {
		copyFile(t, filepath.Join(repoRoot, "tools", "rapiddiff", name), filepath.Join(dir, "tools", "rapiddiff", name))
	}
	copyFile(t, filepath.Join(repoRoot, ".github", "scripts", "rapid-diff.sh"), filepath.Join(dir, ".github", "scripts", "rapid-diff.sh"))
	_ = os.Chmod(filepath.Join(dir, ".github", "scripts", "rapid-diff.sh"), 0o755)
	copyFile(t, filepath.Join(repoRoot, ".githooks", "pre-push"), filepath.Join(dir, ".githooks", "pre-push"))
	_ = os.Chmod(filepath.Join(dir, ".githooks", "pre-push"), 0o755)

	writeFile(t, filepath.Join(dir, "lib", "lib.go"), `package lib

// Classify classifies n.
func Classify(n int) string {
	if n < 0 {
		return "neg"
	}
	return "nonneg"
}
`)
	writeFile(t, filepath.Join(dir, "lib", "rapid_test.go"), `package lib

import (
	"testing"

	"pgregory.net/rapid"
)

// TestRapidClassify exercises Classify for negative and non-negative values.
func TestRapidClassify(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		n := rapid.IntRange(-5, 5).Draw(rt, "n")
		got := Classify(n)
		if (n < 0 && got != "neg") || (n >= 0 && got != "nonneg") {
			rt.Fatalf("Classify(%d) = %q", n, got)
		}
	})
}
`)
	writeFile(t, filepath.Join(dir, "consumer", "consumer.go"), `package consumer

import "example.com/e2e/lib"

// Label wraps lib.Classify.
func Label(n int) string {
	return lib.Classify(n)
}
`)
	writeFile(t, filepath.Join(dir, "consumer", "rapid_test.go"), `package consumer

import (
	"testing"

	"pgregory.net/rapid"
)

// TestRapidLabel exercises Label including n == 42 for cross-module fallback.
func TestRapidLabel(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		n := rapid.SampledFrom([]int{-1, 0, 42}).Draw(rt, "n")
		if Label(n) == "" {
			rt.Fatalf("empty label")
		}
	})
}
`)

	mustGit(t, dir, "init", "-b", "master")
	mustGit(t, dir, "config", "user.email", "test@example.com")
	mustGit(t, dir, "config", "user.name", "Test")
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "commit", "-m", "chore(test): initial commit")
	return dir
}

// writeFile creates parent directories and writes content to path.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// copyFile copies src to dst creating parent directories as needed.
func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dst, err)
	}
	in, err := os.Open(src)
	if err != nil {
		t.Fatalf("open %s: %v", src, err)
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		t.Fatalf("create %s: %v", dst, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		t.Fatalf("copy %s -> %s: %v", src, dst, err)
	}
	if err := out.Close(); err != nil {
		t.Fatalf("close %s: %v", dst, err)
	}
}

// mustGit executes git in dir and fails t on error.
func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
	return string(out)
}

// runRapidDiffScript executes .github/scripts/rapid-diff.sh in dir and returns combined output.
func runRapidDiffScript(dir string, args ...string) (string, error) {
	cmd := exec.Command(filepath.Join(dir, ".github", "scripts", "rapid-diff.sh"), args...)
	cmd.Dir = dir
	cmd.Env = withoutMiseAndGoFlags(os.Environ())
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// runHook executes .githooks/pre-push in dir with stdinData on stdin.
func runHook(dir, stdinData string) (string, error) {
	cmd := exec.Command(filepath.Join(dir, ".githooks", "pre-push"), "origin", "https://example.invalid/repo.git")
	cmd.Dir = dir
	cmd.Stdin = bytes.NewBufferString(stdinData)
	// Clear PATH's mise lookup fallback by pointing directly to .github/scripts/rapid-diff.sh
	// via BASE=master and RAPID_CHECKS=20; the temp repo has no mise.toml so force script path.
	env := withoutMiseAndGoFlags(os.Environ())
	env = append(env, "BASE=master", "RAPID_CHECKS=20")
	cmd.Env = stripMiseFromPath(env)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// withoutMiseAndGoFlags removes GOFLAGS so nested `go test` runs inside a
// Gremlins `-short` run behave cleanly.
func withoutMiseAndGoFlags(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if strings.HasPrefix(kv, "GOFLAGS=") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// stripMiseFromPath removes directories containing a mise binary so the hook
// exercises its direct .github/scripts/rapid-diff.sh path inside temp repos
// that have no mise.toml.
func stripMiseFromPath(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if !strings.HasPrefix(kv, "PATH=") {
			out = append(out, kv)
			continue
		}
		var kept []string
		for entry := range strings.SplitSeq(strings.TrimPrefix(kv, "PATH="), string(os.PathListSeparator)) {
			if entry == "" {
				continue
			}
			if _, err := os.Stat(filepath.Join(entry, "mise")); err == nil {
				continue
			}
			kept = append(kept, entry)
		}
		out = append(out, "PATH="+strings.Join(kept, string(os.PathListSeparator)))
	}
	return out
}
