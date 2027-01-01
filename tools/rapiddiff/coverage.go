package main

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// blockKey uniquely identifies one instrumented basic block in a Go coverprofile.
type blockKey struct {
	File      string
	StartLine int
	StartCol  int
	EndLine   int
	EndCol    int
}

// coverBlock stores statement and execution counts for one coverprofile block.
type coverBlock struct {
	Key     blockKey
	NumStmt int
	Count   int
}

// testEvent mirrors the fields emitted by `go test -json`.
type testEvent struct {
	Action  string `json:"Action"`
	Package string `json:"Package"`
	Test    string `json:"Test"`
	Output  string `json:"Output"`
}

// testKey uniquely identifies one test within one Go package.
type testKey struct {
	Package string
	Test    string
}

// uncoveredSpan represents a contiguous range of changed, executable,
// unsuppressed lines that no TestRapid* test executed.
type uncoveredSpan struct {
	File      string
	StartLine int
	EndLine   int
	FuncName  string
	Snippet   string
}

// String formats an uncoveredSpan as an actionable file:line diagnostic.
func (u uncoveredSpan) String() string {
	loc := fmt.Sprintf("%s:%d", u.File, u.StartLine)
	if u.EndLine > u.StartLine {
		loc = fmt.Sprintf("%s:%d-%d", u.File, u.StartLine, u.EndLine)
	}
	if u.FuncName != "" {
		loc = fmt.Sprintf("%s (%s)", loc, u.FuncName)
	}
	if u.Snippet != "" {
		return fmt.Sprintf("%s: %s", loc, u.Snippet)
	}
	return loc
}

// suppressedHit records an executable changed line exempted via //norapid:.
type suppressedHit struct {
	File   string
	Line   int
	Reason string
}

// coverageReport summarizes diff property coverage across changed files.
type coverageReport struct {
	Uncovered      []uncoveredSpan
	Suppressed     []suppressedHit
	UncoveredFiles map[string]bool
	CoveredBlocks  int
}

// rapidOKPattern extracts the completed case count from Rapid's test output.
var rapidOKPattern = regexp.MustCompile(`\[rapid\] OK, passed ([0-9]+) tests `)

// parseCoverProfile reads a Go coverprofile into dst, normalizing file paths
// relative to modulePath and summing block counts across runs.
func parseCoverProfile(r io.Reader, modulePath string, dst map[blockKey]coverBlock) error {
	scanner := newLineScanner(r)
	prefix := ""
	if modulePath != "" {
		prefix = strings.TrimSuffix(modulePath, "/") + "/"
	}

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "mode:") {
			continue
		}
		block, err := parseCoverLine(line, prefix)
		if err != nil {
			return err
		}
		existing := dst[block.Key]
		existing.Key = block.Key
		existing.NumStmt = block.NumStmt
		existing.Count += block.Count
		dst[block.Key] = existing
	}

	if err := scanner.Err(); err != nil {
		return fmt.Errorf("read coverprofile: %w", err)
	}
	return nil
}

// parseCoverLine parses one "file:sL.sC,eL.eC numStmt count" coverprofile entry.
func parseCoverLine(line, modulePrefix string) (coverBlock, error) {
	fields := strings.Fields(line)
	if len(fields) != 3 {
		return coverBlock{}, fmt.Errorf("malformed coverprofile line %q", line)
	}

	colon := strings.LastIndexByte(fields[0], ':')
	if colon <= 0 {
		return coverBlock{}, fmt.Errorf("malformed coverprofile location %q", fields[0])
	}

	file := filepath.ToSlash(fields[0][:colon])
	file = strings.TrimPrefix(file, modulePrefix)

	startLine, startCol, endLine, endCol, err := parseCoverRange(fields[0][colon+1:])
	if err != nil {
		return coverBlock{}, fmt.Errorf("parse coverprofile range in %q: %w", line, err)
	}
	numStmt, err := strconv.Atoi(fields[1])
	if err != nil || numStmt < 0 {
		return coverBlock{}, fmt.Errorf("invalid statement count in %q", line)
	}
	count, err := strconv.Atoi(fields[2])
	if err != nil || count < 0 {
		return coverBlock{}, fmt.Errorf("invalid execution count in %q", line)
	}

	return coverBlock{
		Key: blockKey{
			File:      file,
			StartLine: startLine,
			StartCol:  startCol,
			EndLine:   endLine,
			EndCol:    endCol,
		},
		NumStmt: numStmt,
		Count:   count,
	}, nil
}

// parseCoverRange parses "startLine.startCol,endLine.endCol".
func parseCoverRange(span string) (int, int, int, int, error) {
	startPart, endPart, ok := strings.Cut(span, ",")
	if !ok {
		return 0, 0, 0, 0, fmt.Errorf("missing comma in %q", span)
	}
	sLine, sCol, err := parseLineCol(startPart)
	if err != nil {
		return 0, 0, 0, 0, err
	}
	eLine, eCol, err := parseLineCol(endPart)
	if err != nil {
		return 0, 0, 0, 0, err
	}
	return sLine, sCol, eLine, eCol, nil
}

// parseLineCol parses "line.col" into positive integers.
func parseLineCol(part string) (int, int, error) {
	lineText, colText, ok := strings.Cut(part, ".")
	if !ok {
		return 0, 0, fmt.Errorf("missing dot in %q", part)
	}
	line, err := strconv.Atoi(lineText)
	if err != nil || line < 1 {
		return 0, 0, fmt.Errorf("invalid line in %q", part)
	}
	col, err := strconv.Atoi(colText)
	if err != nil || col < 1 {
		return 0, 0, fmt.Errorf("invalid column in %q", part)
	}
	return line, col, nil
}

// effectiveEndLine returns the last line that contains executable code of b.
// Go coverprofiles place the end of a trailing block statement at column 1 of
// the closing brace line; when the prefix before EndCol is whitespace only,
// that closing line belongs to the brace rather than the statement.
func effectiveEndLine(b coverBlock, lines []string) int {
	if b.Key.EndLine <= b.Key.StartLine {
		return b.Key.EndLine
	}
	if b.Key.EndCol <= 1 {
		return b.Key.EndLine - 1
	}
	idx := b.Key.EndLine - 1
	if idx >= len(lines) {
		return b.Key.EndLine
	}
	lineText := lines[idx]
	limit := min(b.Key.EndCol-1, len(lineText))
	if strings.TrimSpace(lineText[:limit]) == "" {
		return b.Key.EndLine - 1
	}
	return b.Key.EndLine
}

// rapidEventState accumulates validation state from a `go test -json` stream.
type rapidEventState struct {
	expectedChecks int
	hasFailure     bool
	allOutput      []string
	skips          []string
	mismatches     []string
	started        map[testKey]bool
	completed      map[testKey]bool
}

// validateRapidEvents verifies a `go test -json -run '^TestRapid'` stream:
// no build or test failures, no skipped tests, every [rapid] OK completion
// matches expectedChecks, and every started TestRapid* test completed rapid.Check.
// It returns the number of completed TestRapid* properties in the stream so
// callers only credit coverage profiles from binaries that actually ran Rapid.
func validateRapidEvents(r io.Reader, expectedChecks int) (int, error) {
	state := &rapidEventState{
		expectedChecks: expectedChecks,
		started:        make(map[testKey]bool),
		completed:      make(map[testKey]bool),
	}

	scanner := newLineScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev testEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			return 0, fmt.Errorf("parse go test json event %q: %w", line, err)
		}
		state.record(ev)
	}
	if err := scanner.Err(); err != nil {
		return 0, fmt.Errorf("read go test json events: %w", err)
	}

	if err := state.finalize(); err != nil {
		return 0, err
	}
	return len(state.completed), nil
}

// record updates state with one decoded `go test -json` event.
func (s *rapidEventState) record(ev testEvent) {
	if ev.Output != "" {
		s.allOutput = append(s.allOutput, ev.Output)
	}
	switch ev.Action {
	case "fail", "build-fail":
		s.hasFailure = true
	case "skip":
		s.recordSkip(ev)
	case "run":
		if ev.Test != "" {
			s.started[testKey{Package: ev.Package, Test: ev.Test}] = true
		}
	case "output":
		s.recordRapidOutput(ev)
	}
}

// recordSkip notes a skipped Rapid test or package.
func (s *rapidEventState) recordSkip(ev testEvent) {
	if ev.Test != "" {
		s.skips = append(s.skips, fmt.Sprintf("%s %s", ev.Package, ev.Test))
		return
	}
	if ev.Package != "" {
		s.skips = append(s.skips, ev.Package)
	}
}

// recordRapidOutput checks Rapid completion lines for expected case counts.
func (s *rapidEventState) recordRapidOutput(ev testEvent) {
	if ev.Test == "" {
		return
	}
	match := rapidOKPattern.FindStringSubmatch(ev.Output)
	if match == nil {
		return
	}
	got, err := strconv.Atoi(match[1])
	if err != nil || got != s.expectedChecks {
		s.mismatches = append(s.mismatches, fmt.Sprintf("%s %s completed %s cases, expected %d", ev.Package, ev.Test, match[1], s.expectedChecks))
		return
	}
	s.completed[testKey{Package: ev.Package, Test: ev.Test}] = true
}

// finalize converts accumulated Rapid event violations into a single error.
func (s *rapidEventState) finalize() error {
	if s.hasFailure {
		return fmt.Errorf("rapid tests failed:\n%s", strings.Join(s.allOutput, ""))
	}
	if len(s.skips) > 0 {
		sort.Strings(s.skips)
		return fmt.Errorf("skipped rapid property test(s): %s", strings.Join(s.skips, ", "))
	}
	if len(s.mismatches) > 0 {
		sort.Strings(s.mismatches)
		return fmt.Errorf("rapid case count mismatch: %s", strings.Join(s.mismatches, "; "))
	}

	var incomplete []string
	for key := range s.started {
		if !s.completed[key] {
			incomplete = append(incomplete, fmt.Sprintf("%s %s", key.Package, key.Test))
		}
	}
	if len(incomplete) > 0 {
		sort.Strings(incomplete)
		return fmt.Errorf("incomplete rapid property test(s) (did not complete rapid.Check): %s", strings.Join(incomplete, ", "))
	}
	return nil
}

// evaluateCoverage evaluates every changed compiled production file against
// merged coverprofile blocks and valid //norapid suppressions.
func evaluateCoverage(
	compiledFiles map[string]string,
	changed map[string][]lineRange,
	blocks map[blockKey]coverBlock,
	analyses map[string]*fileAnalysis,
) coverageReport {
	blocksByFile := groupBlocksByFile(blocks)
	files := sortedStringKeys(compiledFiles)

	report := coverageReport{
		UncoveredFiles: make(map[string]bool),
	}

	for _, file := range files {
		analysis := analyses[file]
		if analysis == nil {
			continue
		}
		fileUncovered, fileSuppressed, coveredCount := evaluateFileCoverage(file, changed[file], blocksByFile[file], analysis)
		report.Suppressed = append(report.Suppressed, fileSuppressed...)
		report.CoveredBlocks += coveredCount
		if len(fileUncovered) == 0 {
			continue
		}
		report.UncoveredFiles[file] = true
		report.Uncovered = append(report.Uncovered, groupUncoveredSpans(file, fileUncovered, analysis)...)
	}

	return report
}

// groupBlocksByFile buckets coverprofile blocks by relative file path.
func groupBlocksByFile(blocks map[blockKey]coverBlock) map[string][]coverBlock {
	grouped := make(map[string][]coverBlock)
	for _, b := range blocks {
		grouped[b.Key.File] = append(grouped[b.Key.File], b)
	}
	return grouped
}

// evaluateFileCoverage collects uncovered lines, //norapid-suppressed hits,
// and the count of covered changed blocks for a single production file.
// Changed executable functions that have no credited instrumentation blocks
// (such as after TestMain early exit or a binary with zero completed Rapid
// properties) are treated as unmeasured/uncovered rather than covered.
func evaluateFileCoverage(
	file string,
	ranges []lineRange,
	fileBlocks []coverBlock,
	analysis *fileAnalysis,
) ([]int, []suppressedHit, int) {
	uncoveredSet := make(map[int]bool)
	suppressedSet := make(map[int]string)
	coveredBlocks := 0

	for _, b := range fileBlocks {
		effEnd := effectiveEndLine(b, analysis.Lines)
		touched := collectTouchedCodeLines(b.Key.StartLine, effEnd, ranges, analysis.CodeLines)
		if len(touched) == 0 {
			continue
		}
		if b.Count > 0 {
			coveredBlocks++
			continue
		}
		recordUncoveredLines(touched, analysis.SuppressedLines, uncoveredSet, suppressedSet)
	}

	recordUnmeasuredFuncs(analysis, ranges, fileBlocks, uncoveredSet, suppressedSet)

	uncovered := sortedIntKeys(uncoveredSet)
	suppressedLines := sortedIntMapKeys(suppressedSet)
	hits := make([]suppressedHit, 0, len(suppressedLines))
	for _, line := range suppressedLines {
		hits = append(hits, suppressedHit{File: file, Line: line, Reason: suppressedSet[line]})
	}
	return uncovered, hits, coveredBlocks
}

// recordUnmeasuredFuncs marks changed executable lines inside functions that
// have no coverprofile block overlapping them as uncovered (or suppressed when
// annotated with //norapid:).
func recordUnmeasuredFuncs(
	analysis *fileAnalysis,
	ranges []lineRange,
	fileBlocks []coverBlock,
	uncoveredSet map[int]bool,
	suppressedSet map[int]string,
) {
	for _, fn := range analysis.ExecFuncs {
		if hasBlockInRange(fileBlocks, fn.StartLine, fn.EndLine) {
			continue
		}
		var changedLines []int
		for _, line := range fn.ExecLines {
			if lineInRanges(line, ranges) {
				changedLines = append(changedLines, line)
			}
		}
		recordUncoveredLines(changedLines, analysis.SuppressedLines, uncoveredSet, suppressedSet)
	}
}

// hasBlockInRange reports whether any credited coverprofile block starts
// inside [startLine, endLine].
func hasBlockInRange(fileBlocks []coverBlock, startLine, endLine int) bool {
	for _, b := range fileBlocks {
		if b.Key.StartLine >= startLine && b.Key.StartLine <= endLine {
			return true
		}
	}
	return false
}

// collectTouchedCodeLines returns the line numbers in [start, end] that are
// both changed in the diff and contain non-comment Go code tokens.
func collectTouchedCodeLines(start, end int, ranges []lineRange, codeLines map[int]bool) []int {
	var touched []int
	for offset := range end - start + 1 {
		line := start + offset
		if lineInRanges(line, ranges) && codeLines[line] {
			touched = append(touched, line)
		}
	}
	return touched
}

// recordUncoveredLines splits touched lines from a zero-count block into
// suppressed hits and uncovered lines.
func recordUncoveredLines(touched []int, suppressed map[int]string, uncoveredSet map[int]bool, suppressedSet map[int]string) {
	for _, line := range touched {
		if reason, ok := suppressed[line]; ok {
			suppressedSet[line] = reason
			continue
		}
		uncoveredSet[line] = true
	}
}

// groupUncoveredSpans merges contiguous uncovered line numbers inside the same
// function into compact uncoveredSpan diagnostics.
func groupUncoveredSpans(file string, lines []int, analysis *fileAnalysis) []uncoveredSpan {
	var spans []uncoveredSpan
	for _, line := range lines {
		fn := analysis.FuncNames[line]
		if len(spans) > 0 {
			last := &spans[len(spans)-1]
			if line == last.EndLine+1 && fn == last.FuncName {
				last.EndLine = line
				continue
			}
		}
		spans = append(spans, uncoveredSpan{
			File:      file,
			StartLine: line,
			EndLine:   line,
			FuncName:  fn,
			Snippet:   trimmedLine(analysis.Lines, line),
		})
	}
	return spans
}

// trimmedLine returns the trimmed 1-based line from lines, or "" if out of range.
func trimmedLine(lines []string, line int) string {
	idx := line - 1
	if idx < 0 || idx >= len(lines) {
		return ""
	}
	return strings.TrimSpace(lines[idx])
}

// sortedStringKeys returns the keys of m in lexicographical order.
func sortedStringKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// sortedIntKeys returns the true keys of m in ascending order.
func sortedIntKeys(m map[int]bool) []int {
	keys := make([]int, 0, len(m))
	for k, ok := range m {
		if ok {
			keys = append(keys, k)
		}
	}
	sort.Ints(keys)
	return keys
}

// sortedIntMapKeys returns the keys of m in ascending order.
func sortedIntMapKeys(m map[int]string) []int {
	keys := make([]int, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	return keys
}
