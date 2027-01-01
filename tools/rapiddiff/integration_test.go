package main

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestDiffScriptEndToEnd runs .github/scripts/rapid-diff.sh and
// .githooks/pre-push offline (GOPROXY=off, empty GOMODCACHE) against real
// temporary Git repositories covering uncovered failures, non-checked-out
// branch pushes, startup-only init execution, TestMain early exit,
// cross-module fallback, valid/bare escape-hatch annotations, and skipped tests.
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
	emptyModCache := t.TempDir()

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
	out, err := runRapidDiffScript(tempRepo, emptyModCache, "--base", "master", "--rapid-checks", "20")
	if err == nil {
		t.Fatalf("expected rapid-diff.sh to fail on uncovered branch, got pass:\n%s", out)
	}
	if !strings.Contains(out, "lib/lib.go:6 (func Classify)") {
		t.Fatalf("expected exact file:line diagnostic for lib/lib.go:6, got:\n%s", out)
	}

	// 2. Commit the uncovered change on a separate branch "feat", switch back to
	//    clean "master", and verify .githooks/pre-push STILL inspects feat's OID
	//    and blocks the push rather than checking the clean master checkout.
	mustGit(t, tempRepo, "checkout", "-b", "feat")
	mustGit(t, tempRepo, "add", "lib/lib.go")
	mustGit(t, tempRepo, "commit", "-m", "feat(lib): add uncovered branch")
	featOID := strings.TrimSpace(mustGit(t, tempRepo, "rev-parse", "HEAD"))
	mustGit(t, tempRepo, "checkout", "master")

	hookOut, hookErr := runHook(t, tempRepo, emptyModCache, "refs/heads/feat "+featOID+" refs/heads/feat 0000000000000000000000000000000000000000\n")
	if hookErr == nil {
		t.Fatalf("expected pre-push hook to fail on pushed non-checked-out feat OID, got:\n%s", hookOut)
	}
	if !strings.Contains(hookOut, "lib/lib.go:6") {
		t.Fatalf("expected pre-push hook output to report lib/lib.go:6, got:\n%s", hookOut)
	}
	// HEAD:feat refspec supplies "HEAD" as local_ref and "refs/heads/feat" as remote_ref.
	headRefOut, headRefErr := runHook(t, tempRepo, emptyModCache, "HEAD "+featOID+" refs/heads/feat 0000000000000000000000000000000000000000\n")
	if headRefErr == nil {
		t.Fatalf("expected pre-push hook to fail on HEAD:feat refspec push, got:\n%s", headRefOut)
	}
	if !strings.Contains(headRefOut, "lib/lib.go:6") {
		t.Fatalf("expected pre-push hook output for HEAD:feat to report lib/lib.go:6, got:\n%s", headRefOut)
	}
	delOut, delErr := runHook(t, tempRepo, emptyModCache, "(delete) 0000000000000000000000000000000000000000 refs/heads/old "+featOID+"\n")
	if delErr != nil {
		t.Fatalf("expected pre-push hook to skip branch deletion, got %v:\n%s", delErr, delOut)
	}
	tagOut, tagErr := runHook(t, tempRepo, emptyModCache, "refs/tags/v1.0.0 "+featOID+" refs/tags/v1.0.0 0000000000000000000000000000000000000000\n")
	if tagErr != nil {
		t.Fatalf("expected pre-push hook to skip tag push, got %v:\n%s", tagErr, tagOut)
	}

	// Switch back to feat and verify an uncommitted .gremlins.yaml excluding
	// ^lib/ cannot bypass the hook for committed feat (oid == HEAD): the hook
	// must fall back to an isolated clone of the committed tree and still fail.
	mustGit(t, tempRepo, "checkout", "feat")
	gremlinsPath := filepath.Join(tempRepo, ".gremlins.yaml")
	writeFile(t, gremlinsPath, "unleash:\n  exclude-files:\n    - '^lib/'\n")
	dirtyCfgOut, dirtyCfgErr := runHook(t, tempRepo, emptyModCache, "refs/heads/feat "+featOID+" refs/heads/feat 0000000000000000000000000000000000000000\n")
	if dirtyCfgErr == nil {
		t.Fatalf("expected pre-push hook to ignore uncommitted .gremlins.yaml and fail on committed lib/lib.go:6, got:\n%s", dirtyCfgOut)
	}
	if !strings.Contains(dirtyCfgOut, "lib/lib.go:6") {
		t.Fatalf("expected pre-push hook with dirty .gremlins.yaml to report lib/lib.go:6, got:\n%s", dirtyCfgOut)
	}
	mustGit(t, tempRepo, "checkout", "--", ".gremlins.yaml")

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
	out, err = runRapidDiffScript(tempRepo, emptyModCache, "--base", "master", "--rapid-checks", "20")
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
	out, err = runRapidDiffScript(tempRepo, emptyModCache, "--base", "master", "--rapid-checks", "20")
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
	out, err = runRapidDiffScript(tempRepo, emptyModCache, "--base", "master", "--rapid-checks", "20")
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
	out, err = runRapidDiffScript(tempRepo, emptyModCache, "--base", "master", "--rapid-checks", "20")
	if err != nil || !strings.Contains(out, "checking cross-module Rapid coverage") || !strings.Contains(out, "rapid:diff: PASS") {
		t.Fatalf("expected cross-module fallback to pass, got err=%v:\n%s", err, out)
	}

	// 7. Startup-only execution (var X = StartupInit() with zero TestRapid* in its
	//    package) must NOT be credited as Rapid coverage even when another package
	//    in the diff completes a TestRapid* test.
	writeFile(t, filepath.Join(tempRepo, "initonly", "initonly.go"), `package initonly

// Boot runs at package initialization time.
var Boot = StartupInit()

// StartupInit executes during package init, not inside a Rapid property.
func StartupInit() int {
	return 1
}
`)
	writeFile(t, filepath.Join(tempRepo, "initonly", "initonly_test.go"), `package initonly

import "testing"

// TestUnitOnly is a plain unit test with no TestRapid* property.
func TestUnitOnly(t *testing.T) {
	if Boot != 1 {
		t.Fatal("bad boot")
	}
}
`)
	out, err = runRapidDiffScript(tempRepo, emptyModCache, "--base", "master", "--rapid-checks", "20")
	if err == nil || !strings.Contains(out, "initonly/initonly.go:8 (func StartupInit)") {
		t.Fatalf("expected startup-only init execution without Rapid test to fail at initonly/initonly.go:8, got err=%v:\n%s", err, out)
	}
	_ = os.RemoveAll(filepath.Join(tempRepo, "initonly"))

	// 8. TestMain exiting early with os.Exit(0) produces a header-only coverprofile
	//    and must FAIL for both FuncDecl and package-level FuncLit rather than
	//    treating missing blocks as covered.
	writeFile(t, filepath.Join(tempRepo, "earlyexit", "earlyexit.go"), `package earlyexit

// Run computes a value.
func Run() int {
	return 7
}

// RunLit is a package-level function literal.
var RunLit = func() int {
	return 9
}
`)
	writeFile(t, filepath.Join(tempRepo, "earlyexit", "earlyexit_test.go"), `package earlyexit

import (
	"os"
	"testing"
)

// TestMain exits 0 without calling m.Run(), leaving a header-only coverprofile.
func TestMain(m *testing.M) {
	os.Exit(0)
}
`)
	out, err = runRapidDiffScript(tempRepo, emptyModCache, "--base", "master", "--rapid-checks", "20")
	if err == nil || !strings.Contains(out, "earlyexit/earlyexit.go:5 (func Run)") || !strings.Contains(out, "earlyexit/earlyexit.go:10: return 9") {
		t.Fatalf("expected TestMain early exit header-only profile to fail at lines 5 and 10, got err=%v:\n%s", err, out)
	}
	_ = os.RemoveAll(filepath.Join(tempRepo, "earlyexit"))

	// 9. Skipped TestRapid* test must FAIL.
	writeFile(t, filepath.Join(tempRepo, "lib", "rapid_test.go"), `package lib

import "testing"

// TestRapidSkipped intentionally skips to test rejection.
func TestRapidSkipped(t *testing.T) {
	t.Skip("skipped")
}
`)
	out, err = runRapidDiffScript(tempRepo, emptyModCache, "--base", "master", "--rapid-checks", "20")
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

// initTempGitRepo creates a self-contained offline Go module and Git repo on
// branch "master" containing tools/rapiddiff, rapid-diff.sh, pre-push, local
// vendored/cached module replacements, lib, and consumer.
func initTempGitRepo(t *testing.T, repoRoot string) string {
	t.Helper()
	dir := t.TempDir()

	// Stage local copies of the two module dependencies so child go commands run
	// completely offline with GOPROXY=off and an empty GOMODCACHE.
	stageLocalModule(t, repoRoot, "go.yaml.in/yaml/v3", filepath.Join(dir, "deps", "yaml"))
	stageLocalModule(t, repoRoot, "pgregory.net/rapid", filepath.Join(dir, "deps", "rapid"))

	goMod := `module example.com/e2e

go 1.27.0

require (
	go.yaml.in/yaml/v3 v3.0.6
	pgregory.net/rapid v1.3.0
)

replace (
	go.yaml.in/yaml/v3 => ./deps/yaml
	pgregory.net/rapid => ./deps/rapid
)
`
	writeFile(t, filepath.Join(dir, "go.mod"), goMod)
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

// stageLocalModule copies a local module's Go sources from repoRoot/vendor or
// the host module cache into dstDir and ensures a go.mod exists for offline
// replace directives.
func stageLocalModule(t *testing.T, repoRoot, modPath, dstDir string) {
	t.Helper()
	srcDir := filepath.Join(repoRoot, "vendor", filepath.FromSlash(modPath))
	if _, err := os.Stat(srcDir); err != nil {
		cmd := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", modPath)
		cmd.Dir = repoRoot
		cmd.Env = withEnvVar(os.Environ(), "GOPROXY", "off")
		out, listErr := cmd.CombinedOutput()
		if listErr != nil {
			t.Fatalf("resolve local module %s offline: %v\n%s", modPath, listErr, out)
		}
		srcDir = strings.TrimSpace(string(out))
	}
	copyDir(t, srcDir, dstDir)
	modFile := filepath.Join(dstDir, "go.mod")
	if _, err := os.Stat(modFile); os.IsNotExist(err) {
		writeFile(t, modFile, "module "+modPath+"\n\ngo 1.21\n")
	}
}

// copyDir recursively copies non-test module source files from srcDir to
// dstDir, omitting *_test.go files, testdata, and .git metadata so cached
// module copies match vendored dependency trees.
func copyDir(t *testing.T, srcDir, dstDir string) {
	t.Helper()
	err := filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != srcDir && (d.Name() == "testdata" || d.Name() == ".git") {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(dstDir, rel), 0o755)
		}
		if strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		copyFile(t, path, filepath.Join(dstDir, rel))
		return nil
	})
	if err != nil {
		t.Fatalf("copyDir %s -> %s: %v", srcDir, dstDir, err)
	}
}

// TestCopyDirOmitsUpstreamTests verifies staging cached module sources drops
// *_test.go files and testdata directories while keeping production Go files.
func TestCopyDirOmitsUpstreamTests(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	dst := t.TempDir()
	writeFile(t, filepath.Join(src, "rapid.go"), "package rapid\n")
	writeFile(t, filepath.Join(src, "rapid_test.go"), "package rapid\nfunc TestFailure_Trivial() {}\n")
	writeFile(t, filepath.Join(src, "testdata", "sample.txt"), "data\n")

	copyDir(t, src, dst)

	if _, err := os.Stat(filepath.Join(dst, "rapid.go")); err != nil {
		t.Fatalf("expected rapid.go copied: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "rapid_test.go")); !os.IsNotExist(err) {
		t.Fatalf("expected rapid_test.go omitted, got err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "testdata")); !os.IsNotExist(err) {
		t.Fatalf("expected testdata omitted, got err=%v", err)
	}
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

// runRapidDiffScript executes .github/scripts/rapid-diff.sh offline in dir.
func runRapidDiffScript(dir, emptyModCache string, args ...string) (string, error) {
	cmd := exec.Command(filepath.Join(dir, ".github", "scripts", "rapid-diff.sh"), args...)
	cmd.Dir = dir
	cmd.Env = offlineGoEnv(os.Environ(), emptyModCache)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// runHook executes .githooks/pre-push offline in dir with stdinData on stdin,
// hiding only `mise` from PATH while preserving every other tool in shared dirs.
func runHook(t *testing.T, dir, emptyModCache, stdinData string) (string, error) {
	t.Helper()
	cmd := exec.Command(filepath.Join(dir, ".githooks", "pre-push"), "origin", "https://example.invalid/repo.git")
	cmd.Dir = dir
	cmd.Stdin = bytes.NewBufferString(stdinData)
	env := offlineGoEnv(os.Environ(), emptyModCache)
	env = append(env, "BASE=master", "RAPID_CHECKS=20")
	cmd.Env = hideMiseOnlyFromPath(t, env)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// withEnvVar returns a copy of env with key set to value (replacing any
// existing entry for key).
func withEnvVar(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			continue
		}
		out = append(out, kv)
	}
	return append(out, prefix+value)
}

// offlineGoEnv strips GOFLAGS and forces GOPROXY=off with an empty GOMODCACHE
// so child go commands prove they never require network downloads.
func offlineGoEnv(env []string, emptyModCache string) []string {
	out := make([]string, 0, len(env)+2)
	for _, kv := range env {
		if strings.HasPrefix(kv, "GOFLAGS=") || strings.HasPrefix(kv, "GOPROXY=") || strings.HasPrefix(kv, "GOMODCACHE=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "GOPROXY=off", "GOMODCACHE="+emptyModCache)
}

// hideMiseOnlyFromPath replaces any PATH directory containing `mise` with a
// temporary symlink directory containing every sibling entry except `mise`, so
// tools like `go` and `jq` sharing that directory remain on PATH.
func hideMiseOnlyFromPath(t *testing.T, env []string) []string {
	t.Helper()
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if !strings.HasPrefix(kv, "PATH=") {
			out = append(out, kv)
			continue
		}
		var updated []string
		for entry := range strings.SplitSeq(strings.TrimPrefix(kv, "PATH="), string(os.PathListSeparator)) {
			if entry == "" {
				continue
			}
			if _, err := os.Stat(filepath.Join(entry, "mise")); err != nil {
				updated = append(updated, entry)
				continue
			}
			shadow := t.TempDir()
			items, err := os.ReadDir(entry)
			if err != nil {
				continue
			}
			for _, item := range items {
				if item.Name() == "mise" {
					continue
				}
				_ = os.Symlink(filepath.Join(entry, item.Name()), filepath.Join(shadow, item.Name()))
			}
			updated = append(updated, shadow)
		}
		out = append(out, "PATH="+strings.Join(updated, string(os.PathListSeparator)))
	}
	return out
}
