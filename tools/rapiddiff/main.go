package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Exit codes returned by runCLI to coordinate with .github/scripts/rapid-diff.sh.
const (
	exitOK             = 0
	exitFailed         = 1
	exitFallbackNeeded = 2
)

// cliOptions stores parsed command-line options for one rapiddiff invocation.
type cliOptions struct {
	mode        string
	dir         string
	gremlins    string
	diffPath    string
	untracked   string
	packages    string
	runsPath    string
	fallbackOut string
	base        string
	rapidChecks int
	final       bool
}

// testRunRecord pairs one test binary's `go test -json` event file with its
// coverprofile so startup-only runs without completed Rapid tests are never
// credited as Rapid coverage.
type testRunRecord struct {
	Package string `json:"package"`
	Events  string `json:"events"`
	Cover   string `json:"cover"`
}

// main runs the rapiddiff CLI and exits with its status code.
func main() { //norapid: process entry point invokes os.Exit
	os.Exit(runCLI(os.Args[1:], os.Stdout, os.Stderr))
}

// runCLI parses CLI arguments, executes the requested mode, and returns an exit code.
func runCLI(args []string, stdout, stderr io.Writer) int {
	opts, err := parseCLIOptions(args, stderr)
	if err != nil {
		return exitFailed
	}

	switch opts.mode {
	case "directives":
		return runDirectivesMode(opts, stdout, stderr)
	case "plan":
		return runPlanMode(opts, stdout, stderr)
	case "evaluate":
		return runEvaluateMode(opts, stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "rapid:diff: unknown -mode %q (want directives, plan, or evaluate)\n", opts.mode)
		return exitFailed
	}
}

// parseCLIOptions parses flag arguments into cliOptions.
func parseCLIOptions(args []string, stderr io.Writer) (cliOptions, error) {
	var opts cliOptions
	fs := flag.NewFlagSet("rapiddiff", flag.ContinueOnError)
	fs.SetOutput(stderr)

	fs.StringVar(&opts.mode, "mode", "directives", "mode: directives, plan, or evaluate")
	fs.StringVar(&opts.dir, "dir", ".", "repository root directory")
	fs.StringVar(&opts.gremlins, "gremlins", ".gremlins.yaml", "path to Gremlins configuration file")
	fs.StringVar(&opts.diffPath, "diff", "", "path to unified diff file")
	fs.StringVar(&opts.untracked, "untracked", "", "path to NUL-separated untracked files list")
	fs.StringVar(&opts.packages, "packages", "", "path to go list -json output file")
	fs.StringVar(&opts.runsPath, "runs", "", "path to JSONL manifest pairing per-package events and coverprofiles")
	fs.StringVar(&opts.fallbackOut, "fallback-out", "", "path to write Phase 2 fallback JSON plan")
	fs.StringVar(&opts.base, "base", "origin/master", "base git ref label for diagnostics")
	fs.IntVar(&opts.rapidChecks, "rapid-checks", 100, "expected Rapid case count per property")
	fs.BoolVar(&opts.final, "final", false, "do not request a cross-module fallback pass")

	if err := fs.Parse(args); err != nil {
		return cliOptions{}, err
	}
	if opts.rapidChecks < 1 {
		_, _ = fmt.Fprintf(stderr, "rapid:diff: -rapid-checks must be >= 1, got %d\n", opts.rapidChecks)
		return cliOptions{}, fmt.Errorf("invalid rapid-checks: %d", opts.rapidChecks)
	}
	return opts, nil
}

// runDirectivesMode audits all //norapid and //nomutant directives and
// TestRapid function names across the repository.
func runDirectivesMode(opts cliOptions, stdout, stderr io.Writer) int {
	patterns, err := loadExcludePatterns(resolveConfigPath(opts.dir, opts.gremlins))
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rapid:diff: %v\n", err)
		return exitFailed
	}

	issues, err := auditWorkspaceDirectives(opts.dir, patterns)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rapid:diff: %v\n", err)
		return exitFailed
	}
	if len(issues) > 0 {
		writeDirectiveIssues(stderr, issues)
		return exitFailed
	}

	_, _ = fmt.Fprintln(stdout, "rapid:diff: escape-hatch annotations and TestRapid names OK")
	return exitOK
}

// runPlanMode audits directives and emits a JSON diffPlan for Phase 1.
func runPlanMode(opts cliOptions, stdout, stderr io.Writer) int {
	patterns, err := loadExcludePatterns(resolveConfigPath(opts.dir, opts.gremlins))
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rapid:diff: %v\n", err)
		return exitFailed
	}

	issues, err := auditWorkspaceDirectives(opts.dir, patterns)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rapid:diff: %v\n", err)
		return exitFailed
	}
	if len(issues) > 0 {
		writeDirectiveIssues(stderr, issues)
		return exitFailed
	}

	_, plan, _, err := loadDiffInputs(opts, patterns)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rapid:diff: %v\n", err)
		return exitFailed
	}

	if err := json.NewEncoder(stdout).Encode(plan); err != nil {
		_, _ = fmt.Fprintf(stderr, "rapid:diff: encode plan: %v\n", err)
		return exitFailed
	}
	return exitOK
}

// evaluateInputs holds all validated data required to evaluate diff coverage.
type evaluateInputs struct {
	pkgs     []goPackage
	plan     diffPlan
	changed  map[string][]lineRange
	blocks   map[blockKey]coverBlock
	analyses map[string]*fileAnalysis
}

// loadEvaluateInputs validates per-binary Rapid events and loads diff,
// package, credited coverage, and parsed AST inputs for evaluate mode.
func loadEvaluateInputs(opts cliOptions) (*evaluateInputs, error) {
	patterns, err := loadExcludePatterns(resolveConfigPath(opts.dir, opts.gremlins))
	if err != nil {
		return nil, err
	}
	runs, err := readRunsManifest(opts.runsPath)
	if err != nil {
		return nil, err
	}
	pkgs, plan, changed, err := loadDiffInputs(opts, patterns)
	if err != nil {
		return nil, err
	}
	blocks, err := loadCreditedCoverage(runs, plan.ModulePath, opts.rapidChecks)
	if err != nil {
		return nil, err
	}
	analyses, err := analyzeCompiledFiles(opts.dir, plan.CompiledProdFiles)
	if err != nil {
		return nil, err
	}
	return &evaluateInputs{
		pkgs:     pkgs,
		plan:     plan,
		changed:  changed,
		blocks:   blocks,
		analyses: analyses,
	}, nil
}

// runEvaluateMode validates Rapid test events and evaluates diff property
// coverage, emitting a Phase 2 fallback plan when cross-module coverage can help.
func runEvaluateMode(opts cliOptions, stdout, stderr io.Writer) int {
	in, err := loadEvaluateInputs(opts)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rapid:diff: %v\n", err)
		return exitFailed
	}

	report := evaluateCoverage(in.plan.CompiledProdFiles, in.changed, in.blocks, in.analyses)
	if len(report.Uncovered) == 0 {
		writePassSummary(stdout, opts.base, in.plan, report)
		return exitOK
	}

	if !opts.final {
		if code, handled := writeFallbackIfNeeded(opts.fallbackOut, in.pkgs, in.plan, report.UncoveredFiles); handled {
			if code == exitFailed {
				_, _ = fmt.Fprintf(stderr, "rapid:diff: write fallback plan %s failed\n", opts.fallbackOut)
			}
			return code
		}
	}

	writeUncoveredFailure(stderr, opts.base, report.Uncovered)
	return exitFailed
}

// writeFallbackIfNeeded checks whether unrun consuming packages exist for the
// uncovered files and writes a Phase 2 fallbackPlan to outPath when they do.
func writeFallbackIfNeeded(outPath string, pkgs []goPackage, plan diffPlan, uncoveredFiles map[string]bool) (int, bool) {
	uncoveredPkgs := make(map[string]bool)
	for file := range uncoveredFiles {
		uncoveredPkgs[plan.CompiledProdFiles[file]] = true
	}
	alreadyRun := make(map[string]bool, len(plan.Phase1Packages))
	for _, pkg := range plan.Phase1Packages {
		alreadyRun[pkg] = true
	}

	importers := findReverseImporters(pkgs, uncoveredPkgs, alreadyRun)
	if len(importers) == 0 || outPath == "" {
		return 0, false
	}

	fb := fallbackPlan{
		CoverPkg: sortedKeys(uncoveredPkgs),
		Packages: importers,
	}
	data, err := json.Marshal(fb)
	if err != nil { //nomutant:conditionals-negation fallbackPlan holds only string slices so json.Marshal cannot fail
		return exitFailed, true //norapid: fallbackPlan holds only string slices so json.Marshal cannot fail
	}
	if err := os.WriteFile(outPath, data, 0o600); err != nil {
		return exitFailed, true
	}
	return exitFallbackNeeded, true
}

// loadDiffInputs reads the diff patch, untracked list, and `go list -json`
// metadata, filters excluded files, and computes the diffPlan.
func loadDiffInputs(opts cliOptions, patterns []*regexp.Regexp) ([]goPackage, diffPlan, map[string][]lineRange, error) {
	diffChanges, err := readDiffFile(opts.diffPath)
	if err != nil {
		return nil, diffPlan{}, nil, err
	}
	untracked, err := readUntrackedFile(opts.untracked)
	if err != nil {
		return nil, diffPlan{}, nil, err
	}
	pkgs, err := readPackagesFile(opts.packages)
	if err != nil {
		return nil, diffPlan{}, nil, err
	}

	rawChanged := mergeChangedGoFiles(diffChanges, untracked)
	changed := make(map[string][]lineRange, len(rawChanged))
	for file, ranges := range rawChanged {
		if !isExcludedPath(file, patterns) {
			changed[file] = ranges
		}
	}

	return pkgs, buildDiffPlan(pkgs, changed), changed, nil
}

// readDiffFile opens and parses the unified diff file at path.
func readDiffFile(path string) (map[string][]lineRange, error) {
	if path == "" {
		return map[string][]lineRange{}, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open diff file: %w", err)
	}
	defer f.Close()
	return parseUnifiedDiff(f)
}

// readUntrackedFile reads the NUL-delimited untracked file list at path.
func readUntrackedFile(path string) ([]string, error) {
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read untracked list: %w", err)
	}
	return parseNullSeparatedPaths(data), nil
}

// readPackagesFile opens and decodes the `go list -json` file at path.
func readPackagesFile(path string) ([]goPackage, error) {
	if path == "" {
		return nil, errors.New("-packages file is required")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open packages file: %w", err)
	}
	defer f.Close()
	return parseGoListJSON(f)
}

// readRunsManifest opens and parses a JSONL file of per-package testRunRecord entries.
func readRunsManifest(path string) ([]testRunRecord, error) {
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open runs manifest: %w", err)
	}
	defer f.Close()
	return parseRunsManifest(f)
}

// parseRunsManifest decodes JSONL testRunRecord entries from r.
func parseRunsManifest(r io.Reader) ([]testRunRecord, error) {
	var runs []testRunRecord
	scanner := newLineScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var rec testRunRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			return nil, fmt.Errorf("parse runs manifest entry %q: %w", line, err)
		}
		runs = append(runs, rec)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read runs manifest: %w", err)
	}
	return runs, nil
}

// loadCreditedCoverage validates each test binary's event stream and merges
// its coverprofile only when that binary actually completed at least one
// TestRapid* property.
func loadCreditedCoverage(runs []testRunRecord, modulePath string, expectedChecks int) (map[blockKey]coverBlock, error) {
	blocks := make(map[blockKey]coverBlock)
	for _, run := range runs {
		completed, err := validateOneEventFile(run.Events, expectedChecks)
		if err != nil {
			return nil, err
		}
		if completed == 0 || run.Cover == "" {
			continue
		}
		if err := loadOneCoverFile(run.Cover, modulePath, blocks); err != nil {
			return nil, err
		}
	}
	return blocks, nil
}

// validateOneEventFile opens and validates one `go test -json` event file.
func validateOneEventFile(path string, expectedChecks int) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, fmt.Errorf("open test events %s: %w", path, err)
	}
	defer f.Close()
	return validateRapidEvents(f, expectedChecks)
}

// loadOneCoverFile parses one coverprofile into dst.
func loadOneCoverFile(path, modulePath string, dst map[blockKey]coverBlock) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open coverprofile %s: %w", path, err)
	}
	defer f.Close()
	return parseCoverProfile(f, modulePath, dst)
}

// analyzeCompiledFiles parses every active changed production file in rootDir.
func analyzeCompiledFiles(rootDir string, compiledFiles map[string]string) (map[string]*fileAnalysis, error) {
	analyses := make(map[string]*fileAnalysis, len(compiledFiles))
	for _, rel := range sortedStringKeys(compiledFiles) {
		fullPath := filepath.Join(rootDir, filepath.FromSlash(rel))
		src, err := os.ReadFile(fullPath)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", rel, err)
		}
		analysis, err := analyzeProdFile(rel, src)
		if err != nil {
			return nil, err
		}
		analyses[rel] = analysis
	}
	return analyses, nil
}

// resolveConfigPath resolves a relative config path against rootDir.
func resolveConfigPath(rootDir, cfgPath string) string {
	if cfgPath == "" || filepath.IsAbs(cfgPath) {
		return cfgPath
	}
	return filepath.Join(rootDir, cfgPath)
}

// writeDirectiveIssues prints all escape-hatch and TestRapid naming violations.
func writeDirectiveIssues(w io.Writer, issues []directiveIssue) {
	_, _ = fmt.Fprintln(w, "FAIL: invalid escape-hatch annotation or unregistered Rapid property test:")
	for _, issue := range issues {
		_, _ = fmt.Fprintf(w, "  %s\n", issue)
	}
}

// writePassSummary prints the summary of a green diff property coverage check.
func writePassSummary(w io.Writer, base string, plan diffPlan, report coverageReport) {
	for _, hit := range report.Suppressed {
		_, _ = fmt.Fprintf(w, "rapid:diff: suppressed %s:%d (//norapid: %s)\n", hit.File, hit.Line, hit.Reason)
	}
	for _, file := range plan.SkippedBuildTagFiles {
		_, _ = fmt.Fprintf(w, "rapid:diff: note: %s skipped by active GOOS/GOARCH build constraints\n", file)
	}
	_, _ = fmt.Fprintf(w, "rapid:diff: PASS (%d changed block(s) across %d changed production file(s) covered by Rapid since %s)\n", report.CoveredBlocks, len(plan.CompiledProdFiles), base)
}

// writeUncoveredFailure prints exact file:line diagnostics for uncovered lines.
func writeUncoveredFailure(w io.Writer, base string, spans []uncoveredSpan) {
	_, _ = fmt.Fprintf(w, "FAIL: uncovered executable production Go lines changed since %s (no TestRapid* test executed them):\n", base)
	for _, span := range spans {
		_, _ = fmt.Fprintf(w, "  %s\n", span)
	}
	_, _ = fmt.Fprintln(w, "Add or extend a TestRapid* property in <pkg>/rapid_test.go covering these paths, or annotate strictly untestable wiring/OS error paths with:")
	_, _ = fmt.Fprintln(w, "  //norapid: <reason>")
}
