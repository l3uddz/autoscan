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

// parseUnifiedDiff extracts added and modified line ranges per file from
// unified git diff output generated with --unified=0.
func parseUnifiedDiff(r io.Reader) (map[string][]lineRange, error) {
	changes := make(map[string][]lineRange)
	scanner := newLineScanner(r)

	currentFile := ""
	for scanner.Scan() {
		nextFile, err := processDiffLine(scanner.Text(), currentFile, changes)
		if err != nil {
			return nil, err
		}
		currentFile = nextFile
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read diff: %w", err)
	}

	return changes, nil
}

// processDiffLine handles one line of a unified diff, updating currentFile or
// appending a parsed hunk range to changes.
func processDiffLine(line, currentFile string, changes map[string][]lineRange) (string, error) {
	if nextFile, ok := parseDiffTargetPath(line); ok {
		return nextFile, nil
	}
	if currentFile == "" || !strings.HasPrefix(line, "@@ ") {
		return currentFile, nil
	}
	rng, ok, err := parseHunkHeader(line)
	if err != nil {
		return "", fmt.Errorf("parse diff hunk for %s: %w", currentFile, err)
	}
	if ok {
		changes[currentFile] = append(changes[currentFile], rng)
	}
	return currentFile, nil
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

// parseHunkHeader parses the "+start[,count]" range from a unified diff "@@"
// header. Pure deletions (count == 0) return ok=false.
func parseHunkHeader(line string) (lineRange, bool, error) {
	fields := strings.Fields(line)
	if len(fields) < 3 || !strings.HasPrefix(fields[2], "+") {
		return lineRange{}, false, fmt.Errorf("malformed hunk header %q", line)
	}

	spec := strings.TrimPrefix(fields[2], "+")
	startText, countText, hasCount := strings.Cut(spec, ",")
	start, err := strconv.Atoi(startText)
	if err != nil || start < 0 {
		return lineRange{}, false, fmt.Errorf("invalid hunk start %q", spec)
	}

	count := 1
	if hasCount {
		count, err = strconv.Atoi(countText)
		if err != nil || count < 0 {
			return lineRange{}, false, fmt.Errorf("invalid hunk count %q", spec)
		}
	}
	if count == 0 {
		return lineRange{}, false, nil
	}

	return lineRange{Start: start, End: start + count - 1}, true, nil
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
