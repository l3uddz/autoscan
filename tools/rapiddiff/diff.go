package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"strconv"
	"strings"
)

// lineRange is an inclusive 1-based line interval in a source file.
type lineRange struct {
	Start int
	End   int
}

// Buffer sizes for line scanners reading git diffs, coverprofiles, and test JSON.
const (
	scannerInitBytes = 65536
	scannerMaxBytes  = 4194304
)

// newLineScanner returns a bufio.Scanner configured for large diff, coverage,
// and go test -json lines.
func newLineScanner(r io.Reader) *bufio.Scanner {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, scannerInitBytes), scannerMaxBytes)
	return scanner
}

// diffParser tracks file headers and remaining new-file hunk lines so added
// source lines (such as "+++ b/other.go") are never misread as headers.
type diffParser struct {
	currentFile string
	newRem      int
	changes     map[string][]lineRange
}

// parseUnifiedDiff extracts added and modified line ranges per file from
// unified git diff output generated with --unified=0.
func parseUnifiedDiff(r io.Reader) (map[string][]lineRange, error) {
	dp := &diffParser{changes: make(map[string][]lineRange)}
	scanner := newLineScanner(r)

	for scanner.Scan() {
		if err := dp.processLine(scanner.Text()); err != nil {
			return nil, err
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read diff: %w", err)
	}

	return dp.changes, nil
}

// processLine consumes hunk body lines while new-file lines remain in the
// active hunk and parses file and hunk headers outside hunk content.
func (dp *diffParser) processLine(line string) error {
	if dp.newRem > 0 {
		if dp.consumeHunkBodyLine(line) {
			return nil
		}
		dp.newRem = 0
	}

	if nextFile, ok := parseDiffTargetPath(line); ok {
		dp.currentFile = nextFile
		return nil
	}
	if dp.currentFile == "" || !strings.HasPrefix(line, "@@ ") {
		return nil
	}

	rng, newCount, err := parseHunkHeader(line)
	if err != nil {
		return fmt.Errorf("parse diff hunk for %s: %w", dp.currentFile, err)
	}
	if newCount > 0 {
		dp.newRem = newCount
		dp.changes[dp.currentFile] = append(dp.changes[dp.currentFile], rng)
	}
	return nil
}

// consumeHunkBodyLine reports whether line belongs to the active hunk's body
// and decrements newRem for added ('+') and context (' ') lines.
func (dp *diffParser) consumeHunkBodyLine(line string) bool {
	if line == "" {
		return false
	}
	switch line[0] {
	case '+', ' ':
		dp.newRem--
		return true
	case '-', '\\':
		return true
	default:
		return false
	}
}

// parseDiffTargetPath parses a "+++ " header line into a slash-normalized
// relative path, returning an empty path for deleted files ("/dev/null").
func parseDiffTargetPath(line string) (string, bool) {
	if !strings.HasPrefix(line, "+++ ") {
		return "", false
	}

	target := strings.TrimPrefix(line, "+++ ")
	target, _, _ = strings.Cut(target, "\t")
	if unquoted, err := strconv.Unquote(target); err == nil {
		target = unquoted
	}
	if target == "/dev/null" {
		return "", true
	}

	target = strings.TrimPrefix(target, "b/")
	return filepath.ToSlash(target), true
}

// parseHunkHeader parses the "+newStart[,newCount]" range from a unified diff
// "@@" header, returning newCount == 0 for pure deletions.
func parseHunkHeader(line string) (lineRange, int, error) {
	fields := strings.Fields(line)
	if len(fields) < 3 || !strings.HasPrefix(fields[1], "-") || !strings.HasPrefix(fields[2], "+") {
		return lineRange{}, 0, fmt.Errorf("malformed hunk header %q", line)
	}

	newStart, newCount, err := parseHunkSpan(strings.TrimPrefix(fields[2], "+"))
	if err != nil {
		return lineRange{}, 0, err
	}
	if newCount == 0 {
		return lineRange{}, 0, nil
	}

	return lineRange{Start: newStart, End: newStart + newCount - 1}, newCount, nil
}

// parseHunkSpan parses "start[,count]" into non-negative start and count
// values (defaulting count to 1 when omitted).
func parseHunkSpan(spec string) (int, int, error) {
	startText, countText, hasCount := strings.Cut(spec, ",")
	start, err := strconv.Atoi(startText)
	if err != nil || start < 0 {
		return 0, 0, fmt.Errorf("invalid hunk start %q", spec)
	}
	if !hasCount {
		return start, 1, nil
	}
	count, err := strconv.Atoi(countText)
	if err != nil || count < 0 {
		return 0, 0, fmt.Errorf("invalid hunk count %q", spec)
	}
	return start, count, nil
}

// parseNullSeparatedPaths splits NUL-delimited file paths from git ls-files -z
// into slash-normalized relative paths.
func parseNullSeparatedPaths(data []byte) []string {
	if len(data) == 0 {
		return nil
	}

	parts := bytes.Split(data, []byte{0})
	paths := make([]string, 0, len(parts))
	for _, raw := range parts {
		if len(raw) == 0 {
			continue
		}
		paths = append(paths, filepath.ToSlash(string(raw)))
	}

	return paths
}

// mergeChangedGoFiles combines unified diff hunks and untracked files, keeping
// only .go files. Every line of an untracked file is treated as changed.
func mergeChangedGoFiles(diffChanges map[string][]lineRange, untracked []string) map[string][]lineRange {
	merged := make(map[string][]lineRange)
	for file, ranges := range diffChanges {
		if !strings.HasSuffix(file, ".go") || len(ranges) == 0 {
			continue
		}
		merged[file] = append([]lineRange(nil), ranges...)
	}

	for _, file := range untracked {
		if !strings.HasSuffix(file, ".go") {
			continue
		}
		merged[file] = []lineRange{{Start: 1, End: math.MaxInt}}
	}

	return merged
}

// lineInRanges reports whether line falls within at least one inclusive range.
func lineInRanges(line int, ranges []lineRange) bool {
	for _, r := range ranges {
		if line >= r.Start && line <= r.End {
			return true
		}
	}
	return false
}
