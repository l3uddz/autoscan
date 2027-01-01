// Package main implements rapiddiff, the diff-scoped Rapid property coverage
// and escape-hatch annotation gate for autoscan.
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

// gremlinsConfig mirrors the exclude-files subset of .gremlins.yaml so
// rapiddiff shares file exclusions with mutation testing.
type gremlinsConfig struct {
	Unleash struct {
		ExcludeFiles []string `yaml:"exclude-files"`
	} `yaml:"unleash"`
}

// loadExcludePatterns reads unleash.exclude-files regular expressions from
// path. A missing file returns an empty slice and no error.
func loadExcludePatterns(path string) ([]*regexp.Regexp, error) {
	if path == "" {
		return nil, nil
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read gremlins config %s: %w", path, err)
	}

	var cfg gremlinsConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse gremlins config %s: %w", path, err)
	}

	patterns := make([]*regexp.Regexp, 0, len(cfg.Unleash.ExcludeFiles))
	for _, raw := range cfg.Unleash.ExcludeFiles {
		re, err := regexp.Compile(raw)
		if err != nil {
			return nil, fmt.Errorf("compile gremlins exclude-files %q: %w", raw, err)
		}
		patterns = append(patterns, re)
	}

	return patterns, nil
}

// isExcludedPath reports whether relPath is ignored as vendored, built, or
// matched by a Gremlins exclude-files pattern.
func isExcludedPath(relPath string, patterns []*regexp.Regexp) bool {
	slash := filepath.ToSlash(relPath)
	if strings.HasPrefix(slash, "vendor/") || strings.HasPrefix(slash, "dist/") {
		return true
	}

	for _, re := range patterns {
		if re.MatchString(slash) {
			return true
		}
	}

	return false
}
