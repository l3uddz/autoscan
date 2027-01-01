package main

import (
	"go/ast"
	"go/token"
	"strings"
	"testing"
)

// TestValidateDirectivesBoundaryCases checks boundary inputs for //norapid and
// //nomutant comment validation, including spaced, empty, comma-list, and
// non-directive comment forms.
func TestValidateDirectivesBoundaryCases(t *testing.T) {
	t.Parallel()

	norapidCases := []struct {
		name       string
		comment    string
		wantMatch  bool
		wantReason string
		wantErr    bool
	}{
		{name: "valid inline", comment: "//norapid: OS signal path", wantMatch: true, wantReason: "OS signal path"},
		{name: "valid gofmt doc form", comment: "// norapid: wiring only", wantMatch: true, wantReason: "wiring only"},
		{name: "valid no-space doc directive", comment: "//norapid:wiring entry point", wantMatch: true, wantReason: "wiring entry point"},
		{name: "bare norapid", comment: "//norapid", wantMatch: true, wantErr: true},
		{name: "bare spaced norapid", comment: "// norapid", wantMatch: true, wantErr: true},
		{name: "empty reason", comment: "//norapid:   ", wantMatch: true, wantErr: true},
		{name: "punctuation only reason", comment: "//norapid: ---", wantMatch: true, wantErr: true},
		{name: "non-comment", comment: "/* norapid */", wantMatch: false},
		{name: "prose mentioning norapid", comment: "// handles //norapid: comments", wantMatch: false},
		{name: "prefix word", comment: "//norapidity check", wantMatch: false},
	}

	for _, tc := range norapidCases {
		t.Run("norapid/"+tc.name, func(t *testing.T) {
			t.Parallel()
			reason, msg, matched := validateNorapidComment(tc.comment)
			if matched != tc.wantMatch {
				t.Fatalf("matched = %v, want %v", matched, tc.wantMatch)
			}
			if (msg != "") != tc.wantErr {
				t.Fatalf("err msg = %q, wantErr=%v", msg, tc.wantErr)
			}
			if reason != tc.wantReason {
				t.Fatalf("reason = %q, want %q", reason, tc.wantReason)
			}
		})
	}

	nomutantCases := []struct {
		name      string
		comment   string
		wantMatch bool
		wantErr   bool
	}{
		{name: "valid single mutator", comment: "//nomutant:conditionals-negation subprocess tested", wantMatch: true, wantErr: false},
		{name: "valid multi mutator with spaces around comma", comment: "//nomutant:arithmetic-base , invert-logical equivalent", wantMatch: true, wantErr: false},
		{name: "valid all", comment: "//nomutant:all unreachable OS branch", wantMatch: true, wantErr: false},
		{name: "reasonless all", comment: "//nomutant:all", wantMatch: true, wantErr: true},
		{name: "reasonless mutator", comment: "//nomutant:conditionals-negation", wantMatch: true, wantErr: true},
		{name: "punctuation-only reason", comment: "//nomutant:all ---", wantMatch: true, wantErr: true},
		{name: "bare nomutant", comment: "//nomutant", wantMatch: true, wantErr: true},
		{name: "spaced nomutant", comment: "// nomutant:all reason", wantMatch: true, wantErr: true},
		{name: "empty type list", comment: "//nomutant: reason", wantMatch: true, wantErr: true},
		{name: "trailing comma empty token", comment: "//nomutant:all, reason", wantMatch: true, wantErr: true},
		{name: "invalid mutator token", comment: "//nomutant:BAD_NAME reason", wantMatch: true, wantErr: true},
		{name: "non-comment", comment: "/* nomutant */", wantMatch: false, wantErr: false},
		{name: "prose mentioning nomutant", comment: "// explain //nomutant:all", wantMatch: false, wantErr: false},
		{name: "word with prefix", comment: "//nomutants here", wantMatch: false, wantErr: false},
	}

	for _, tc := range nomutantCases {
		t.Run("nomutant/"+tc.name, func(t *testing.T) {
			t.Parallel()
			msg, matched := validateNomutantComment(tc.comment)
			if matched != tc.wantMatch {
				t.Fatalf("matched = %v, want %v", matched, tc.wantMatch)
			}
			if (msg != "") != tc.wantErr {
				t.Fatalf("err msg = %q, wantErr=%v", msg, tc.wantErr)
			}
		})
	}
}

// TestUncoveredGroupingAndExprTypeFallback verifies uncovered spans split
// across function boundaries and non-contiguous lines, and checks fallback
// receiver formatting.
func TestUncoveredGroupingAndExprTypeFallback(t *testing.T) {
	t.Parallel()

	src := strings.Join([]string{
		"package demo",
		"",
		"func A() int {",
		"\tx := 1",
		"\ty := 2",
		"\tz := 3",
		"\treturn x + y + z",
		"}",
		"func B() int {",
		"\treturn 4",
		"}",
	}, "\n") + "\n"

	analysis, err := analyzeProdFile("demo.go", []byte(src))
	if err != nil {
		t.Fatalf("analyzeProdFile: %v", err)
	}

	blocks := map[blockKey]coverBlock{
		{File: "demo.go", StartLine: 4, StartCol: 2, EndLine: 7, EndCol: 17}: {
			Key:     blockKey{File: "demo.go", StartLine: 4, StartCol: 2, EndLine: 7, EndCol: 17},
			NumStmt: 4,
			Count:   0,
		},
		{File: "demo.go", StartLine: 10, StartCol: 2, EndLine: 10, EndCol: 10}: {
			Key:     blockKey{File: "demo.go", StartLine: 10, StartCol: 2, EndLine: 10, EndCol: 10},
			NumStmt: 1,
			Count:   0,
		},
	}

	changed := map[string][]lineRange{
		"demo.go": {{Start: 4, End: 5}, {Start: 7, End: 7}, {Start: 10, End: 10}},
	}

	report := evaluateCoverage(
		map[string]string{"demo.go": "mod/demo", "missing.go": "mod/demo"},
		changed,
		blocks,
		map[string]*fileAnalysis{"demo.go": analysis},
	)
	if len(report.Uncovered) != 3 {
		t.Fatalf("expected 3 uncovered spans, got %v", report.Uncovered)
	}
	if report.Uncovered[0].String() != "demo.go:4-5 (func A): x := 1" {
		t.Fatalf("span[0] = %q", report.Uncovered[0].String())
	}
	if report.Uncovered[1].String() != "demo.go:7 (func A): return x + y + z" {
		t.Fatalf("span[1] = %q", report.Uncovered[1].String())
	}
	if report.Uncovered[2].String() != "demo.go:10 (func B): return 4" {
		t.Fatalf("span[2] = %q", report.Uncovered[2].String())
	}
	if got := analysis.FuncNames[2]; got != "" {
		t.Fatalf("blank line before func A must have empty func label, got %q", got)
	}
	if got := analysis.FuncNames[12]; got != "" {
		t.Fatalf("line after func B must have empty func label, got %q", got)
	}

	if got := exprTypeName(&ast.StructType{}); got != "?" {
		t.Fatalf("expected fallback receiver '?', got %q", got)
	}
}

// TestSortDirectiveIssuesOrdering verifies deterministic sorting by file, line,
// and message.
func TestSortDirectiveIssuesOrdering(t *testing.T) {
	t.Parallel()

	issues := []directiveIssue{
		{File: "b.go", Line: 2, Message: "z"},
		{File: "a.go", Line: 5, Message: "b"},
		{File: "a.go", Line: 5, Message: "a"},
		{File: "a.go", Line: 2, Message: "c"},
	}
	sortDirectiveIssues(issues)

	want := []string{"a.go:2: c", "a.go:5: a", "a.go:5: b", "b.go:2: z"}
	for i, w := range want {
		if got := issues[i].String(); got != w {
			t.Fatalf("issues[%d] = %q, want %q", i, got, w)
		}
	}
}

// TestReverseImportersDirectAndTransitive verifies direct, transitive,
// test-import, and alreadyRun exclusion rules.
func TestReverseImportersDirectAndTransitive(t *testing.T) {
	t.Parallel()

	pkgs := []goPackage{
		{ImportPath: "mod/base"},
		{ImportPath: "mod/mid", Deps: []string{"mod/base"}},
		{ImportPath: "mod/top", Deps: []string{"mod/mid", "mod/base"}},
		{ImportPath: "mod/testdirect", TestImports: []string{"mod/base"}},
		{ImportPath: "mod/xtesttrans", XTestImports: []string{"mod/mid"}},
		{ImportPath: "mod/unrelated", Deps: []string{"fmt"}},
	}

	targets := map[string]bool{"mod/base": true}
	alreadyRun := map[string]bool{"mod/base": true, "mod/mid": true}
	got := findReverseImporters(pkgs, targets, alreadyRun)
	want := []string{"mod/testdirect", "mod/top", "mod/xtesttrans"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("findReverseImporters = %v, want %v", got, want)
	}
}

// TestImportHelpersEdgeCases verifies isRapidCheckCall,
// isUnregisteredTestName, and AST directive boundary behaviors.
func TestImportHelpersEdgeCases(t *testing.T) {
	t.Parallel()

	if isRapidCheckCall(&ast.FuncLit{}, map[string]bool{"rapid": true}, nil) {
		t.Fatalf("FuncLit is not a rapid check call")
	}
	if isRapidCheckCall(&ast.SelectorExpr{X: &ast.Ident{Name: "other"}, Sel: &ast.Ident{Name: "Check"}}, map[string]bool{"rapid": true}, nil) {
		t.Fatalf("other.Check must not match rapid")
	}
	if isRapidCheckCall(&ast.SelectorExpr{X: &ast.CallExpr{}, Sel: &ast.Ident{Name: "Check"}}, map[string]bool{"rapid": true}, nil) {
		t.Fatalf("non-ident selector must not match rapid")
	}
	if isRapidCheckCall(&ast.SelectorExpr{X: &ast.Ident{Name: "rapid"}, Sel: &ast.Ident{Name: "Check"}}, map[string]bool{"rapid": true}, map[string]bool{"rapid": true}) {
		t.Fatalf("shadowed rapid.Check must not match rapid")
	}
	if !isRapidCheckCall(&ast.Ident{Name: "MakeCheck"}, map[string]bool{".": true}, nil) {
		t.Fatalf("dot-imported MakeCheck must match rapid")
	}
	if isRapidCheckCall(&ast.Ident{Name: "MakeCheck"}, map[string]bool{".": true}, map[string]bool{"MakeCheck": true}) {
		t.Fatalf("shadowed dot-imported MakeCheck must not match rapid")
	}
	if isRapidCheckCall(&ast.Ident{Name: "Check"}, map[string]bool{"rapid": true}, nil) {
		t.Fatalf("non-dot-imported Check must not match rapid")
	}
	if isRapidCheckCall(&ast.Ident{Name: "Other"}, map[string]bool{".": true}, nil) {
		t.Fatalf("dot-imported Other must not match rapid")
	}
	if isUnregisteredTestName("Helper") || isUnregisteredTestName("TestMain") || isUnregisteredTestName("TestRapidOk") {
		t.Fatalf("unexpected unregistered classification")
	}
	if !isUnregisteredTestName("TestOtherProp") {
		t.Fatalf("TestOtherProp should be flagged if it calls rapid.Check")
	}
}

// TestCoverageAndDiffBoundaryCases kills exact boundary, loop-control, and
// MC/DC mutants across coverage, diff, directive, and package helpers.
func TestCoverageAndDiffBoundaryCases(t *testing.T) {
	t.Parallel()

	// Coverprofile parsing boundaries: colon==0, numStmt==0, line==1, col==1, and additive count merging.
	dst := map[blockKey]coverBlock{}
	if err := parseCoverProfile(strings.NewReader(":1.1,1.2 1 1\n"), "mod", dst); err == nil {
		t.Fatalf("leading colon location must fail")
	}
	if err := parseCoverProfile(strings.NewReader("mod/a.go:1.1,1.2 0 2\nmod/a.go:1.1,1.2 0 3\n"), "mod", dst); err != nil {
		t.Fatalf("line=1 col=1 numStmt=0 must succeed: %v", err)
	}
	k := blockKey{File: "a.go", StartLine: 1, StartCol: 1, EndLine: 1, EndCol: 2}
	if dst[k].Count != 5 {
		t.Fatalf("merged block count = %d, want 5", dst[k].Count)
	}

	// effectiveEndLine and trimmedLine boundaries.
	lines := []string{"line1", "\t}", "line3"}
	if got := effectiveEndLine(coverBlock{Key: blockKey{StartLine: 2, EndLine: 2, EndCol: 1}}, lines); got != 2 {
		t.Fatalf("single-line EndCol=1 should return 2, got %d", got)
	}
	if got := effectiveEndLine(coverBlock{Key: blockKey{StartLine: 1, EndLine: 2, EndCol: 1}}, nil); got != 1 {
		t.Fatalf("multi-line EndCol=1 with nil lines should trim to 1, got %d", got)
	}
	if got := effectiveEndLine(coverBlock{Key: blockKey{StartLine: 1, EndLine: 4, EndCol: 1}}, lines); got != 3 {
		t.Fatalf("multi-line EndCol=1 past len(lines) should trim to 3, got %d", got)
	}
	if got := effectiveEndLine(coverBlock{Key: blockKey{StartLine: 1, EndLine: 3, EndCol: 2}}, lines); got != 3 {
		t.Fatalf("last line with code before EndCol=2 should stay 3, got %d", got)
	}
	if got := effectiveEndLine(coverBlock{Key: blockKey{StartLine: 1, EndLine: 4, EndCol: 2}}, lines); got != 4 {
		t.Fatalf("EndLine == len(lines)+1 should stay 4, got %d", got)
	}
	if trimmedLine(lines, 0) != "" || trimmedLine(lines, 1) != "line1" || trimmedLine(lines, 3) != "line3" || trimmedLine(lines, 4) != "" {
		t.Fatalf("trimmedLine boundary mismatch")
	}
	// Exact 3-field hunk header without trailing @@ (len(fields) == 3) and large-line scanner check.
	if rng, newCnt, err := parseHunkHeader("@@ -1 +7"); err != nil || newCnt != 1 || rng.Start != 7 || rng.End != 7 {
		t.Fatalf("3-field hunk header = %+v newCnt=%d err=%v", rng, newCnt, err)
	}
	// Context, deletion, and added hunk body lines transitioning directly into
	// a next file's "+++ " header (without intervening "diff --git") prove exact
	// newRem countdown for both '+' and ' ' lines, plus reset on non-body headers.
	hunkBodyDiff := strings.Join([]string{
		"+++ b/body.go",
		"@@ -1,2 +1,2 @@",
		" keep",
		"-drop",
		"+replace",
		"+++ b/next.go",
		"@@ -3,1 +3,2 @@",
		"+add1",
		"@@ -9,0 +9,1 @@",
		"+add9",
	}, "\n") + "\n"
	hunkParsed, err := parseUnifiedDiff(strings.NewReader(hunkBodyDiff))
	if err != nil || !lineInRanges(1, hunkParsed["body.go"]) || !lineInRanges(2, hunkParsed["body.go"]) || !lineInRanges(3, hunkParsed["next.go"]) || !lineInRanges(9, hunkParsed["next.go"]) {
		t.Fatalf("hunk body diff parsed = %v err=%v", hunkParsed, err)
	}
	longComment := "+++ b/big.go\n@@ -1 +1 @@\n+" + strings.Repeat("a", 80000) + "\n"
	if got, err := parseUnifiedDiff(strings.NewReader(longComment)); err != nil || len(got["big.go"]) != 1 {
		t.Fatalf("scanner must handle lines >64KiB, got %v err=%v", got, err)
	}

	// evaluateCoverage: nil analysis before real file, covered file before uncovered file,
	// untouched block before touched block, suppressed line before unsuppressed line, and CoveredBlocks sum.
	covA := &fileAnalysis{
		CodeLines:       map[int]bool{2: true, 4: true},
		SuppressedLines: map[int]string{},
		FuncNames:       map[int]string{2: "func A", 4: "func A"},
		Lines:           []string{"", "a1", "", "a2"},
	}
	covB := &fileAnalysis{
		CodeLines:       map[int]bool{2: true, 3: true, 5: true, 6: true},
		SuppressedLines: map[int]string{5: "reason"},
		FuncNames:       map[int]string{2: "func B", 3: "func B", 5: "func B", 6: "func B"},
		Lines:           []string{"", "b1", "b2", "", "bSup", "bUncov"},
	}
	rep := evaluateCoverage(
		map[string]string{"a_nil.go": "m/p", "b_cov.go": "m/p", "c_mix.go": "m/p"},
		map[string][]lineRange{
			"b_cov.go": {{Start: 2, End: 4}},
			"c_mix.go": {{Start: 3, End: 6}},
		},
		map[blockKey]coverBlock{
			{File: "b_cov.go", StartLine: 2, StartCol: 1, EndLine: 2, EndCol: 5}: {Key: blockKey{File: "b_cov.go", StartLine: 2, StartCol: 1, EndLine: 2, EndCol: 5}, Count: 1},
			{File: "b_cov.go", StartLine: 4, StartCol: 1, EndLine: 4, EndCol: 5}: {Key: blockKey{File: "b_cov.go", StartLine: 4, StartCol: 1, EndLine: 4, EndCol: 5}, Count: 1},
			{File: "c_mix.go", StartLine: 2, StartCol: 1, EndLine: 2, EndCol: 5}: {Key: blockKey{File: "c_mix.go", StartLine: 2, StartCol: 1, EndLine: 2, EndCol: 5}, Count: 0},
			{File: "c_mix.go", StartLine: 3, StartCol: 1, EndLine: 3, EndCol: 5}: {Key: blockKey{File: "c_mix.go", StartLine: 3, StartCol: 1, EndLine: 3, EndCol: 5}, Count: 1},
			{File: "c_mix.go", StartLine: 5, StartCol: 1, EndLine: 6, EndCol: 8}: {Key: blockKey{File: "c_mix.go", StartLine: 5, StartCol: 1, EndLine: 6, EndCol: 8}, Count: 0},
		},
		map[string]*fileAnalysis{"b_cov.go": covA, "c_mix.go": covB},
	)
	if rep.CoveredBlocks != 3 {
		t.Fatalf("CoveredBlocks = %d, want 3", rep.CoveredBlocks)
	}
	if len(rep.Suppressed) != 1 || rep.Suppressed[0].Line != 5 {
		t.Fatalf("Suppressed = %+v, want line 5", rep.Suppressed)
	}
	if len(rep.Uncovered) != 1 || rep.Uncovered[0].StartLine != 6 || rep.Uncovered[0].EndLine != 6 {
		t.Fatalf("Uncovered = %+v, want c_mix.go:6", rep.Uncovered)
	}
	// Deterministic untouched-before-touched block order in evaluateFileCoverage.
	uLines, _, covCnt := evaluateFileCoverage("c_mix.go", []lineRange{{Start: 5, End: 6}}, []coverBlock{
		{Key: blockKey{File: "c_mix.go", StartLine: 2, StartCol: 1, EndLine: 2, EndCol: 5}, Count: 0},
		{Key: blockKey{File: "c_mix.go", StartLine: 5, StartCol: 1, EndLine: 6, EndCol: 8}, Count: 0},
	}, covB)
	if covCnt != 0 || len(uLines) != 1 || uLines[0] != 6 {
		t.Fatalf("evaluateFileCoverage untouched-before-touched = %v, %d", uLines, covCnt)
	}

	// Directive AST boundaries: package-line //norapid:, lone braces, explicit ';',
	// two func literals on one line, nested stmt ending on same line, and blank/non-rapid imports.
	pkgLineSrc := "package demo //norapid: on package line\nfunc f() {}\n"
	if a, err := analyzeProdFile("pkgline.go", []byte(pkgLineSrc)); err != nil || len(a.Issues) != 1 {
		t.Fatalf("expected 1 file-level issue on package line, got %v err=%v", a.Issues, err)
	}
	// An own-line //norapid: inside a function body must NOT skip over ordinary
	// prose comments to bind to a later statement.
	proseSepSrc := "package demo\nfunc f() int {\n\t//norapid: separated by prose\n\t// ordinary prose comment\n\treturn 1\n}\n"
	if a, err := analyzeProdFile("prosesep.go", []byte(proseSepSrc)); err != nil || len(a.Issues) != 1 {
		t.Fatalf("expected 1 dangling issue across prose comment, got %v err=%v", a.Issues, err)
	}

	astSrc := strings.Join([]string{
		"package demo",
		"func f(ok bool) int { // inline comment before stacked directives in same CommentGroup",
		"\t//norapid: stacked after inline comment on opening brace",
		"\t//nomutant:all stacked nomutant",
		"\t{",
		"\t\tx := 1;",
		"\t\t_ = x",
		"\t}",
		"\ta := func() int { return 1 }; b := func() int { return 2 } //norapid: first func",
		"\t_ = a() + b()",
		"\tif ok { return 1 } //norapid: single line if",
		"\t//norapid: only first stmt on line",
		"\tx2 := 1; if ok {",
		"\t\t_ = x2",
		"\t}",
		"\treturn 1 +",
		"\t\t2 //norapid: multiline return ending on line 17",
		"}",
	}, "\n") + "\n"
	a, err := analyzeProdFile("ast.go", []byte(astSrc))
	if err != nil || len(a.Issues) != 0 {
		t.Fatalf("analyzeProdFile ast.go failed: %v issues=%v", err, a.Issues)
	}
	if a.CodeLines[5] || a.CodeLines[8] {
		t.Fatalf("lone brace lines 5 and 8 must not be code lines")
	}
	if !a.CodeLines[6] {
		t.Fatalf("explicit statement on line 6 must be a code line")
	}
	if a.SuppressedLines[6] == "" || a.SuppressedLines[9] == "" || a.SuppressedLines[11] == "" || a.SuppressedLines[13] == "" {
		t.Fatalf("expected lines 6, 9, 11, and 13 suppressed, got %v", a.SuppressedLines)
	}
	if a.SuppressedLines[16] == "" || a.SuppressedLines[17] == "" {
		t.Fatalf("multiline return lines 16-17 must both be suppressed, got %v", a.SuppressedLines)
	}
	if a.SuppressedLines[14] != "" {
		t.Fatalf("sibling if body on line 14 must not be suppressed by own-line directive for first stmt")
	}
	if !isIgnoredCodeToken(token.SEMICOLON, "\n") || isIgnoredCodeToken(token.SEMICOLON, ";") {
		t.Fatalf("isIgnoredCodeToken semicolon mismatch")
	}
	if !isIgnoredCodeToken(token.LBRACE, "") || !isIgnoredCodeToken(token.RBRACE, "") {
		t.Fatalf("isIgnoredCodeToken brace mismatch")
	}

	// Blank rapid import before real rapid import, and non-func / method decl before unregistered Test*.
	testSrc := strings.Join([]string{
		"package demo",
		"import (",
		"\t\"testing\"",
		"\t_ \"pgregory.net/rapid\"",
		"\trp \"pgregory.net/rapid\"",
		")",
		"type S struct{}",
		"func (S) TestMethod(t *testing.T) { rp.Check(t, func(rt *rp.T) {}) }",
		"func TestRapidRegistered(t *testing.T) { rp.Check(t, func(rt *rp.T) {}) }",
		"func TestUnreg(t *testing.T) { rp.Check(t, func(rt *rp.T) {}) }",
	}, "\n") + "\n"
	testIssues, err := auditTestFileRapidNames("demo_test.go", []byte(testSrc))
	if err != nil || len(testIssues) != 1 || testIssues[0].Line != 10 {
		t.Fatalf("expected 1 unregistered issue at line 10, got %v err=%v", testIssues, err)
	}

	// Package helpers: nil Module, unchanged-before-changed GoFiles, CgoFiles, XTestGoFiles only, self TestImport.
	pkgs := []goPackage{
		{ImportPath: "mod/nomod", GoFiles: []string{"skip.go", "hit.go"}},
		{ImportPath: "mod", Module: &goModule{Path: "mod"}, GoFiles: []string{"root.go"}},
		{ImportPath: "mod/cgoonly", Module: &goModule{Path: "mod"}, CgoFiles: []string{"cgo.go"}},
		{ImportPath: "mod/xonly", Module: &goModule{Path: "mod"}, XTestGoFiles: []string{"x_test.go"}, XTestImports: []string{"mod/xonly"}},
	}
	plan := buildDiffPlan(pkgs, map[string][]lineRange{
		"hit.go":          {{Start: 1, End: 1}},
		"cgoonly/cgo.go":  {{Start: 1, End: 1}},
		"xonly/x_test.go": {{Start: 1, End: 1}},
	})
	if plan.ModulePath != "mod" || plan.CompiledProdFiles["hit.go"] != "mod/nomod" || plan.CompiledProdFiles["cgoonly/cgo.go"] != "mod/cgoonly" || len(plan.ChangedTestPackages) != 1 || plan.ChangedTestPackages[0] != "mod/xonly" {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	if strings.Join(plan.ChangedProdPackages, ",") != "mod/cgoonly,mod/nomod" {
		t.Fatalf("ChangedProdPackages = %v, want [mod/cgoonly mod/nomod]", plan.ChangedProdPackages)
	}
	if strings.Join(plan.Phase1Packages, ",") != "mod/cgoonly,mod/nomod,mod/xonly" {
		t.Fatalf("Phase1Packages = %v, want [mod/cgoonly mod/nomod mod/xonly]", plan.Phase1Packages)
	}
	if got := findReverseImporters(pkgs, map[string]bool{"mod/xonly": true}, map[string]bool{}); len(got) != 0 {
		t.Fatalf("self XTestImport must not count as reverse importer, got %v", got)
	}

	// Unmeasured function boundary cases: non-func decl and bodyless func before
	// executable funcs, non-executable stmt before multi-line executable stmt,
	// package-level function literals (empty and executable), exact ExecLines
	// membership, and block StartLine/EndLine boundaries.
	execSrc := strings.Join([]string{
		"package execdemo",
		"type stub struct{}",
		"func extern()",
		"var emptyLit = func() {}",
		"func DeclOnly() {",
		"\ttype t struct{}",
		"\tconst c = 1",
		"\t;",
		"}",
		"func First() int {",
		"\tvar x = 1",
		"\treturn x",
		"}",
		"func Second() int {",
		"\ttype local struct{}",
		"\treturn 1 +",
		"\t\t2",
		"}",
		"var PkgLit = func() int {",
		"\treturn 9",
		"}",
	}, "\n") + "\n"
	execAnalysis, err := analyzeProdFile("exec.go", []byte(execSrc))
	if err != nil {
		t.Fatalf("analyzeProdFile exec.go: %v", err)
	}
	if len(execAnalysis.ExecFuncs) != 3 || execAnalysis.ExecFuncs[0].StartLine != 10 || execAnalysis.ExecFuncs[1].StartLine != 14 || execAnalysis.ExecFuncs[2].StartLine != 19 {
		t.Fatalf("unexpected ExecFuncs: %+v", execAnalysis.ExecFuncs)
	}
	if len(execAnalysis.ExecFuncs[0].ExecLines) != 2 || execAnalysis.ExecFuncs[0].ExecLines[0] != 11 || execAnalysis.ExecFuncs[0].ExecLines[1] != 12 {
		t.Fatalf("First ExecLines = %v, want [11 12]", execAnalysis.ExecFuncs[0].ExecLines)
	}
	if len(execAnalysis.ExecFuncs[1].ExecLines) != 2 || execAnalysis.ExecFuncs[1].ExecLines[0] != 16 || execAnalysis.ExecFuncs[1].ExecLines[1] != 17 {
		t.Fatalf("Second ExecLines = %v, want [16 17]", execAnalysis.ExecFuncs[1].ExecLines)
	}
	if len(execAnalysis.ExecFuncs[2].ExecLines) != 1 || execAnalysis.ExecFuncs[2].ExecLines[0] != 20 {
		t.Fatalf("PkgLit ExecLines = %v, want [20]", execAnalysis.ExecFuncs[2].ExecLines)
	}
	// Block strictly inside First (line 10-13) must NOT count as instrumenting
	// Second (lines 14-18) or package-level PkgLit (lines 19-21).
	onlyFirstBlock := map[blockKey]coverBlock{
		{File: "exec.go", StartLine: 10, StartCol: 1, EndLine: 13, EndCol: 1}: {
			Key:   blockKey{File: "exec.go", StartLine: 10, StartCol: 1, EndLine: 13, EndCol: 1},
			Count: 1,
		},
	}
	repUnmeasured := evaluateCoverage(
		map[string]string{"exec.go": "mod/exec"},
		map[string][]lineRange{"exec.go": {{Start: 4, End: 8}, {Start: 11, End: 12}, {Start: 16, End: 17}, {Start: 20, End: 20}}},
		onlyFirstBlock,
		map[string]*fileAnalysis{"exec.go": execAnalysis},
	)
	if len(repUnmeasured.Uncovered) != 2 || repUnmeasured.Uncovered[0].StartLine != 16 || repUnmeasured.Uncovered[0].EndLine != 17 || repUnmeasured.Uncovered[1].StartLine != 20 || repUnmeasured.Uncovered[1].EndLine != 20 {
		t.Fatalf("expected Second lines 16-17 and PkgLit line 20 unmeasured, got %+v", repUnmeasured.Uncovered)
	}
	if !hasBlockInRange([]coverBlock{{Key: blockKey{StartLine: 18}}}, 14, 18) || hasBlockInRange([]coverBlock{{Key: blockKey{StartLine: 19}}}, 14, 18) {
		t.Fatalf("hasBlockInRange upper boundary mismatch")
	}
	if !hasBlockInRange([]coverBlock{{Key: blockKey{StartLine: 14}}}, 14, 18) || hasBlockInRange([]coverBlock{{Key: blockKey{StartLine: 13}}}, 14, 18) {
		t.Fatalf("hasBlockInRange lower boundary mismatch")
	}
}
