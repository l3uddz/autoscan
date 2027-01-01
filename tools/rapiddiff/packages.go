package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
)

// goPackage captures the subset of `go list -json ./...` metadata needed to
// map changed files to packages and compute reverse importers.
type goPackage struct {
	ImportPath     string `json:"ImportPath"`
	Module         *goModule
	GoFiles        []string `json:"GoFiles"`
	CgoFiles       []string `json:"CgoFiles"`
	IgnoredGoFiles []string `json:"IgnoredGoFiles"`
	TestGoFiles    []string `json:"TestGoFiles"`
	XTestGoFiles   []string `json:"XTestGoFiles"`
	Deps           []string `json:"Deps"`
	TestImports    []string `json:"TestImports"`
	XTestImports   []string `json:"XTestImports"`
}

// goModule holds the module import path from `go list -json`.
type goModule struct {
	Path string `json:"Path"`
}

// diffPlan describes which packages need Phase 1 Rapid test runs and which
// changed production files are active versus skipped by build constraints.
type diffPlan struct {
	ModulePath           string            `json:"module_path"`
	Phase1Packages       []string          `json:"phase1_packages"`
	ChangedProdPackages  []string          `json:"changed_prod_packages"`
	ChangedTestPackages  []string          `json:"changed_test_packages"`
	CompiledProdFiles    map[string]string `json:"compiled_prod_files"`
	SkippedBuildTagFiles []string          `json:"skipped_build_tag_files"`
}

// fallbackPlan describes the Phase 2 cross-module Rapid run needed when some
// changed production packages still have uncovered lines after Phase 1.
type fallbackPlan struct {
	CoverPkg []string `json:"coverpkg"`
	Packages []string `json:"packages"`
}

// parseGoListJSON decodes a stream of concatenated JSON objects from
// `go list -json ./...`.
func parseGoListJSON(r io.Reader) ([]goPackage, error) {
	dec := json.NewDecoder(r)
	var pkgs []goPackage
	for {
		var pkg goPackage
		err := dec.Decode(&pkg)
		if errors.Is(err, io.EOF) {
			return pkgs, nil
		}
		if err != nil {
			return nil, fmt.Errorf("decode go list json: %w", err)
		}
		pkgs = append(pkgs, pkg)
	}
}

// packageRelDir returns the slash-separated directory of pkg relative to its
// module root, or "" for the root package.
func packageRelDir(pkg goPackage) string {
	if pkg.Module == nil || pkg.ImportPath == pkg.Module.Path {
		return ""
	}
	return strings.TrimPrefix(pkg.ImportPath, pkg.Module.Path+"/")
}

// joinRelFile joins a package relative directory with a file basename using
// forward slashes.
func joinRelFile(relDir, name string) string {
	if relDir == "" {
		return name
	}
	return path.Join(relDir, name)
}

// diffPlanner accumulates per-package file classifications into a diffPlan.
type diffPlanner struct {
	changed  map[string][]lineRange
	plan     diffPlan
	prodPkgs map[string]bool
	testPkgs map[string]bool
	phase1   map[string]bool
}

// buildDiffPlan maps changed Go files onto the module's packages and splits
// compiled production files, build-tag-ignored files, and changed test packages.
func buildDiffPlan(pkgs []goPackage, changed map[string][]lineRange) diffPlan {
	dp := &diffPlanner{
		changed:  changed,
		plan:     diffPlan{CompiledProdFiles: make(map[string]string)},
		prodPkgs: make(map[string]bool),
		testPkgs: make(map[string]bool),
		phase1:   make(map[string]bool),
	}

	for _, pkg := range pkgs {
		if dp.plan.ModulePath == "" && pkg.Module != nil {
			dp.plan.ModulePath = pkg.Module.Path
		}
		dp.classifyPackage(pkg)
	}

	dp.plan.ChangedProdPackages = sortedKeys(dp.prodPkgs)
	dp.plan.ChangedTestPackages = sortedKeys(dp.testPkgs)
	dp.plan.Phase1Packages = sortedKeys(dp.phase1)
	sort.Strings(dp.plan.SkippedBuildTagFiles)
	return dp.plan
}

// classifyPackage records which changed files belong to pkg as active
// production files (including CgoFiles), build-tag-ignored production files,
// or test files.
func (dp *diffPlanner) classifyPackage(pkg goPackage) {
	relDir := packageRelDir(pkg)
	recordProd := func(rel string) {
		dp.plan.CompiledProdFiles[rel] = pkg.ImportPath
	}
	goMatched := hasChangedFiles(relDir, pkg.GoFiles, dp.changed, recordProd)
	cgoMatched := hasChangedFiles(relDir, pkg.CgoFiles, dp.changed, recordProd)
	if goMatched || cgoMatched {
		dp.prodPkgs[pkg.ImportPath] = true
		dp.phase1[pkg.ImportPath] = true
	}

	hasChangedFiles(relDir, pkg.IgnoredGoFiles, dp.changed, func(rel string) {
		if !strings.HasSuffix(rel, "_test.go") {
			dp.plan.SkippedBuildTagFiles = append(dp.plan.SkippedBuildTagFiles, rel)
		}
	})

	if hasChangedFiles(relDir, pkg.TestGoFiles, dp.changed, nil) ||
		hasChangedFiles(relDir, pkg.XTestGoFiles, dp.changed, nil) {
		dp.testPkgs[pkg.ImportPath] = true
		dp.phase1[pkg.ImportPath] = true
	}
}

// hasChangedFiles reports whether any file in names under relDir is present in
// changed, invoking onMatch for each match when non-nil.
func hasChangedFiles(relDir string, names []string, changed map[string][]lineRange, onMatch func(string)) bool {
	matched := false
	for _, f := range names {
		rel := joinRelFile(relDir, f)
		if _, ok := changed[rel]; !ok {
			continue
		}
		matched = true
		if onMatch != nil {
			onMatch(rel)
		}
	}
	return matched
}

// findReverseImporters returns all packages in pkgs that were not in alreadyRun
// and directly or transitively import a different package in targets (via
// production or test imports), so Phase 2 can measure cross-package coverage.
func findReverseImporters(pkgs []goPackage, targets map[string]bool, alreadyRun map[string]bool) []string {
	depsByPkg := make(map[string]map[string]bool, len(pkgs))
	for _, pkg := range pkgs {
		set := make(map[string]bool, len(pkg.Deps))
		for _, dep := range pkg.Deps {
			set[dep] = true
		}
		depsByPkg[pkg.ImportPath] = set
	}

	var importers []string
	for _, pkg := range pkgs {
		if alreadyRun[pkg.ImportPath] {
			continue
		}
		if packageImportsOtherTarget(pkg, targets, depsByPkg) {
			importers = append(importers, pkg.ImportPath)
		}
	}

	sort.Strings(importers)
	return importers
}

// packageImportsOtherTarget reports whether pkg or any of its test imports
// depends on at least one package in targets other than pkg itself.
func packageImportsOtherTarget(pkg goPackage, targets map[string]bool, depsByPkg map[string]map[string]bool) bool {
	if mapIntersectsOther(depsByPkg[pkg.ImportPath], targets, pkg.ImportPath) {
		return true
	}
	if importsReachOtherTarget(pkg.TestImports, pkg.ImportPath, targets, depsByPkg) {
		return true
	}
	return importsReachOtherTarget(pkg.XTestImports, pkg.ImportPath, targets, depsByPkg)
}

// importsReachOtherTarget reports whether any import in imports is itself a
// target other than self or transitively depends on one.
func importsReachOtherTarget(imports []string, self string, targets map[string]bool, depsByPkg map[string]map[string]bool) bool {
	for _, imp := range imports {
		if (targets[imp] && imp != self) || mapIntersectsOther(depsByPkg[imp], targets, self) {
			return true
		}
	}
	return false
}

// mapIntersectsOther reports whether a and b share at least one true key other
// than self.
func mapIntersectsOther(a, b map[string]bool, self string) bool {
	for k := range b {
		if k != self && a[k] {
			return true
		}
	}
	return false
}

// sortedKeys returns the true keys of m in lexicographical order.
func sortedKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k, ok := range m {
		if ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}
