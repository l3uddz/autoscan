package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// failingReader always returns errReadBoom to exercise scanner and decoder error paths.
type failingReader struct{}

// errReadBoom is the sentinel error returned by failingReader.
var errReadBoom = errors.New("read failed")

// Read always fails with errReadBoom.
func (failingReader) Read([]byte) (int, error) {
	return 0, errReadBoom
}

// failingWriter always returns errWriteBoom to exercise JSON encoder error paths.
type failingWriter struct{}

// errWriteBoom is the sentinel error returned by failingWriter.
var errWriteBoom = errors.New("write failed")

// Write always fails with errWriteBoom.
func (failingWriter) Write([]byte) (int, error) {
	return 0, errWriteBoom
}

// TestRapidUnifiedDiffAndExclusions verifies unified diff parsing, NUL-delimited
// untracked paths, and .gremlins.yaml exclude-files filtering preserve exact
// changed line ranges and ignore deletions, non-Go files, and excluded paths.
func TestRapidUnifiedDiffAndExclusions(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		pkg := rapid.SampledFrom([]string{"pkg/alpha", "pkg/beta", "internal/wire"}).Draw(rt, "pkg")
		start1 := rapid.IntRange(1, 50).Draw(rt, "start1")
		count1 := rapid.IntRange(1, 5).Draw(rt, "count1")
		start2 := rapid.IntRange(start1+count1+2, 90).Draw(rt, "start2")
		delLine := rapid.IntRange(1, 20).Draw(rt, "delLine")
		useQuoted := rapid.Bool().Draw(rt, "quoted")

		targetHeader := fmt.Sprintf("+++ b/%s/code.go\t2027-01-01", pkg)
		if useQuoted {
			targetHeader = fmt.Sprintf("+++ %q", fmt.Sprintf("b/%s/code.go", pkg))
		}

		diffText := strings.Join([]string{
			fmt.Sprintf("diff --git a/%s/code.go b/%s/code.go", pkg, pkg),
			targetHeader,
			fmt.Sprintf("@@ -%d,2 +%d,0 @@", delLine, delLine),
			fmt.Sprintf("@@ -%d,0 +%d,%d @@", start1, start1, count1),
			fmt.Sprintf("@@ -%d +%d @@", start2, start2),
			"diff --git a/deleted.go b/deleted.go",
			"+++ /dev/null",
			"@@ -1,3 +0,0 @@",
			"diff --git a/README.md b/README.md",
			"+++ b/README.md",
			"@@ -1 +1 @@",
			"diff --git a/vendor/dep/x.go b/vendor/dep/x.go",
			"+++ b/vendor/dep/x.go",
			"@@ -1,0 +1,2 @@",
		}, "\n") + "\n"

		parsed, err := parseUnifiedDiff(strings.NewReader(diffText))
		if err != nil {
			rt.Fatalf("parseUnifiedDiff failed: %v", err)
		}

		untrackedRaw := []byte(pkg + "/new.go\x00notes.txt\x00dist/out.go\x00")
		untracked := parseNullSeparatedPaths(untrackedRaw)
		if got := parseNullSeparatedPaths(nil); got != nil {
			rt.Fatalf("expected nil for empty untracked data, got %v", got)
		}

		merged := mergeChangedGoFiles(parsed, untracked)
		codeFile := pkg + "/code.go"
		newFile := pkg + "/new.go"

		if !lineInRanges(start1, merged[codeFile]) || !lineInRanges(start1+count1-1, merged[codeFile]) {
			rt.Fatalf("expected hunk [%d,%d] in %v", start1, start1+count1-1, merged[codeFile])
		}
		if !lineInRanges(start2, merged[codeFile]) || lineInRanges(start2+1, merged[codeFile]) {
			rt.Fatalf("unexpected single-line hunk membership at %d in %v", start2, merged[codeFile])
		}
		if !lineInRanges(999, merged[newFile]) {
			rt.Fatalf("expected untracked %s to cover all lines, got %v", newFile, merged[newFile])
		}
		if _, ok := merged["README.md"]; ok {
			rt.Fatalf("non-Go file should be excluded from merged Go changes")
		}

		dir := t.TempDir()
		cfgPath := filepath.Join(dir, ".gremlins.yaml")
		yamlBody := "unleash:\n  exclude-files:\n    - '^internal/wire/'\n"
		if err := os.WriteFile(cfgPath, []byte(yamlBody), 0o600); err != nil {
			rt.Fatalf("write config: %v", err)
		}

		patterns, err := loadExcludePatterns(cfgPath)
		if err != nil {
			rt.Fatalf("loadExcludePatterns failed: %v", err)
		}
		wantExcluded := pkg == "internal/wire"
		if got := isExcludedPath(codeFile, patterns); got != wantExcluded {
			rt.Fatalf("isExcludedPath(%q) = %v, want %v", codeFile, got, wantExcluded)
		}
		if !isExcludedPath("vendor/dep/x.go", patterns) || !isExcludedPath("dist/out.go", patterns) {
			rt.Fatalf("vendor/ and dist/ paths must always be excluded")
		}

		// Exercise missing/empty config and error paths deterministically.
		if p, err := loadExcludePatterns(""); err != nil || p != nil {
			rt.Fatalf("empty config path should return nil, got %v, %v", p, err)
		}
		if p, err := loadExcludePatterns(filepath.Join(dir, "missing.yaml")); err != nil || p != nil {
			rt.Fatalf("missing config path should return nil, got %v, %v", p, err)
		}
		if _, err := loadExcludePatterns(dir); err == nil {
			rt.Fatalf("reading a directory as config must fail")
		}
		badYAML := filepath.Join(dir, "bad.yaml")
		_ = os.WriteFile(badYAML, []byte("unleash: [broken"), 0o600)
		if _, err := loadExcludePatterns(badYAML); err == nil {
			rt.Fatalf("invalid YAML must fail")
		}
		badRegex := filepath.Join(dir, "badre.yaml")
		_ = os.WriteFile(badRegex, []byte("unleash:\n  exclude-files:\n    - '['\n"), 0o600)
		if _, err := loadExcludePatterns(badRegex); err == nil {
			rt.Fatalf("invalid exclude-files regexp must fail")
		}
		if _, err := parseUnifiedDiff(failingReader{}); err == nil {
			rt.Fatalf("failing reader must fail parseUnifiedDiff")
		}
		for _, badDiff := range []string{
			"+++ b/a.go\n@@ -1\n",
			"+++ b/a.go\n@@ bad\n",
			"+++ b/a.go\n@@ bad +1 @@\n",
			"+++ b/a.go\n@@ -1 +x @@\n",
			"+++ b/a.go\n@@ -1 +-1,1 @@\n",
			"+++ b/a.go\n@@ -1 +1,bad @@\n",
			"+++ b/a.go\n@@ -1 +1,-1 @@\n",
		} {
			if _, err := parseUnifiedDiff(strings.NewReader(badDiff)); err == nil {
				rt.Fatalf("expected error for malformed diff %q", badDiff)
			}
		}
		// Added raw string line starting with "++ b/other.go" becomes "+++ b/other.go"
		// inside a hunk and must NOT switch currentFile away from a.go.
		rawDiff := strings.Join([]string{
			"diff --git a/a.go b/a.go",
			"+++ b/a.go",
			"@@ -2,1 +2,2 @@",
			"-old",
			`\ No newline at end of file`,
			"+++ b/other.go",
			"+line3",
			"@@ -10,1 +11,1 @@",
			"",
			"@@ -20,2 +21,2 @@",
			" context",
			"-old22",
			"+new22",
		}, "\n") + "\n"
		rawParsed, err := parseUnifiedDiff(strings.NewReader(rawDiff))
		if err != nil {
			rt.Fatalf("parseUnifiedDiff raw string diff failed: %v", err)
		}
		if _, leaked := rawParsed["other.go"]; leaked {
			rt.Fatalf("added '+++ b/other.go' line leaked as target file header: %v", rawParsed)
		}
		if !lineInRanges(2, rawParsed["a.go"]) || !lineInRanges(3, rawParsed["a.go"]) || !lineInRanges(11, rawParsed["a.go"]) || !lineInRanges(22, rawParsed["a.go"]) {
			rt.Fatalf("expected a.go lines 2, 3, 11, and 22, got %v", rawParsed["a.go"])
		}
		// +0,0 is a valid pure deletion header when deleting an entire file.
		if got, err := parseUnifiedDiff(strings.NewReader("+++ b/a.go\n@@ -1,2 +0,0 @@\n")); err != nil || len(got) != 0 {
			rt.Fatalf("+0,0 deletion must succeed with 0 ranges, got %v err=%v", got, err)
		}
		// Leading/repeated NUL bytes and non-Go paths before Go paths exercise continue branches.
		untrackedMixed := parseNullSeparatedPaths([]byte("\x00notes.txt\x00\x00" + pkg + "/new.go\x00"))
		if len(untrackedMixed) != 2 || untrackedMixed[0] != "notes.txt" || untrackedMixed[1] != pkg+"/new.go" {
			rt.Fatalf("unexpected parseNullSeparatedPaths: %v", untrackedMixed)
		}
		if merged2 := mergeChangedGoFiles(nil, untrackedMixed); len(merged2) != 1 || len(merged2[pkg+"/new.go"]) != 1 {
			rt.Fatalf("non-Go untracked entry must not stop processing later Go files, got %v", merged2)
		}
	})
}

// TestRapidDirectiveAuditAndSuppression verifies valid //norapid and //nomutant
// directives suppress exact scopes while bare, spaced, dangling, file-level,
// and unregistered rapid.Check forms are rejected with file:line diagnostics.
func TestRapidDirectiveAuditAndSuppression(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		reason := rapid.SampledFrom([]string{
			"process entry point invokes os.Exit",
			"OS syscall failure path",
			"capacity hint only",
		}).Draw(rt, "reason")
		mutator := rapid.SampledFrom([]string{
			"all",
			"conditionals-negation",
			"arithmetic-base, invert-logical",
		}).Draw(rt, "mutator")
		badKind := rapid.SampledFrom([]string{
			"bare-norapid",
			"empty-norapid",
			"punct-norapid",
			"file-norapid",
			"dangling-norapid",
			"bare-nomutant",
			"spaced-nomutant",
			"empty-nomutant-list",
			"reasonless-nomutant",
			"unregistered-default",
			"unregistered-alias",
			"unregistered-dot",
			"unregistered-paren",
		}).Draw(rt, "badKind")

		validProd := fmt.Sprintf(`package sample

// T is a generic receiver type.
type T[A any, B any] struct{}

// Wire runs startup wiring.
func Wire() int { //norapid: %s
	x := 1
	return x
}

// OwnLine exercises stacked directives and method receivers.
//
//norapid:wiring %s
//nomutant:%s %s
func (t *T[int, string]) OwnLine(v int) int {
	// ordinary prose comment mentioning //norapid: in the middle
	if v > 0 { //nomutant:%s %s
		return v +
			1 //norapid: %s
	}
	fn := func() int { //norapid: %s
		return 2
	}
	//norapid: %s
	if v < 0 {
		return fn()
	}
	return 0
}

// SingleType exercises single-parameter generic receiver formatting.
func (t T[int, string]) SingleType() int { return 1 }

// OtherType exercises non-generic receiver formatting.
type Other struct{}

// Plain exercises plain value receiver formatting.
func (Other) Plain() int { return 1 }

// SingleGeneric exercises single index receiver.
type Box[E any] struct{}

// Unwrap returns zero.
func (Box[E]) Unwrap() int { return 0 }

// norapid: %s
// DocFirst verifies a //norapid directive above prose doc lines still binds to the function.
func DocFirst() int {
	type localT struct{}
	var _ localT
	;
	return 7
}

// EmptyBody has no executable statements.
func EmptyBody() {}

// InlineNomutant verifies an own-line //norapid above a statement with an inline //nomutant
// attaches to that statement rather than skipping to the next line, while stacked own-line
// directives above a statement attach to that statement.
func InlineNomutant(v int) int {
	//norapid: %s
	x := 1 //nomutant:all %s
	//norapid: %s
	//nomutant:conditionals-negation %s
	if v > 0 {
		return x + v
	}
	return x
}
`, reason, reason, mutator, reason, mutator, reason, reason, reason, reason, reason, reason, reason, reason, reason)

		analysis, err := analyzeProdFile("sample/valid.go", []byte(validProd))
		if err != nil {
			rt.Fatalf("analyzeProdFile valid failed: %v", err)
		}
		if len(analysis.Issues) != 0 {
			rt.Fatalf("expected 0 issues for valid directives, got %v", analysis.Issues)
		}
		if analysis.SuppressedLines[8] == "" || analysis.SuppressedLines[9] == "" || analysis.SuppressedLines[10] == "" {
			rt.Fatalf("expected Wire body lines 8-10 to be suppressed, got %v", analysis.SuppressedLines)
		}
		if analysis.SuppressedLines[16] == "" || analysis.SuppressedLines[19] == "" || analysis.SuppressedLines[20] == "" || analysis.SuppressedLines[23] == "" || analysis.SuppressedLines[27] == "" {
			rt.Fatalf("expected OwnLine stacked/inline-multiline/closure/if suppressions, got %v", analysis.SuppressedLines)
		}
		if analysis.SuppressedLines[50] == "" || analysis.SuppressedLines[54] == "" {
			rt.Fatalf("expected DocFirst doc-comment directive to suppress lines 50-54, got %v", analysis.SuppressedLines)
		}
		if analysis.SuppressedLines[64] == "" || analysis.SuppressedLines[67] == "" || analysis.SuppressedLines[68] == "" || analysis.SuppressedLines[70] != "" {
			rt.Fatalf("expected InlineNomutant line 64 and stacked if lines 67-68 suppressed, line 70 NOT suppressed, got %v", analysis.SuppressedLines)
		}
		if analysis.CodeLines[17] {
			rt.Fatalf("comment-only line 17 must not be marked as code line")
		}
		if !analysis.CodeLines[8] {
			rt.Fatalf("executable assignment line 8 must be marked as code line")
		}
		if analysis.FuncNames[8] != "func Wire" || analysis.FuncNames[16] != "func (*T).OwnLine" {
			rt.Fatalf("unexpected func labels: %q, %q", analysis.FuncNames[8], analysis.FuncNames[16])
		}
		if analysis.FuncNames[33] != "func (T).SingleType" || analysis.FuncNames[39] != "func (Other).Plain" || analysis.FuncNames[45] != "func (Box).Unwrap" {
			rt.Fatalf("unexpected generic/single-line func labels: %q, %q, %q", analysis.FuncNames[33], analysis.FuncNames[39], analysis.FuncNames[45])
		}

		dir := t.TempDir()
		_ = os.MkdirAll(filepath.Join(dir, ".git"), 0o755)
		_ = os.MkdirAll(filepath.Join(dir, "testdata"), 0o755)
		_ = os.MkdirAll(filepath.Join(dir, "sub"), 0o755)
		_ = os.WriteFile(filepath.Join(dir, ".git", "ignored.go"), []byte("package bad\n//norapid\n"), 0o600)
		_ = os.WriteFile(filepath.Join(dir, "testdata", "ignored.go"), []byte("package bad\n//norapid\n"), 0o600)
		_ = os.WriteFile(filepath.Join(dir, "sub", "ok.go"), []byte(validProd), 0o600)
		_ = os.WriteFile(filepath.Join(dir, "sub", "ok_test.go"), []byte(`package sample

import (
	"testing"
	"pgregory.net/rapid"
	_ "fmt"
)

func TestMain(m *testing.M) {}
func helper(t *testing.T) { rapid.Check(t, func(t *rapid.T) {}) }
func TestRapidValid(t *testing.T) { rapid.Check(t, func(t *rapid.T) {}) }
func TestUnit(t *testing.T) { _ = t }
`), 0o600)
		_ = os.WriteFile(filepath.Join(dir, "sub", "README.txt"), []byte("not go"), 0o600)

		okIssues, err := auditWorkspaceDirectives(dir, nil)
		if err != nil || len(okIssues) != 0 {
			rt.Fatalf("expected clean workspace audit, got issues=%v err=%v", okIssues, err)
		}

		badFile, badSrc := buildInvalidFixture(badKind)
		fullBad := filepath.Join(dir, filepath.FromSlash(badFile))
		_ = os.WriteFile(fullBad, []byte(badSrc), 0o600)

		issues, err := auditWorkspaceDirectives(dir, nil)
		if err != nil {
			rt.Fatalf("auditWorkspaceDirectives failed for %s: %v", badKind, err)
		}
		if len(issues) == 0 {
			rt.Fatalf("expected violation for %s, got none", badKind)
		}
		if !strings.Contains(issues[0].String(), badFile+":") {
			rt.Fatalf("expected diagnostic with %s:line, got %q", badFile, issues[0].String())
		}

		// Ordinary block comment and unrelated calls exercise non-directive branches.
		extraSrc := `package sample
/* block comment */
func Extra() {}
`
		if _, err := analyzeProdFile("sample/extra.go", []byte(extraSrc)); err != nil {
			rt.Fatalf("analyzeProdFile extra failed: %v", err)
		}
		if got := exprTypeName(&ast.StructType{}); got != "?" {
			rt.Fatalf("expected fallback receiver ?, got %q", got)
		}

		// Test file without rapid import, plus Test* with non-rapid calls.
		if iss, err := auditTestFileRapidNames("sample/norapid_test.go", []byte("package sample\nimport \"testing\"\nfunc TestPlain(t *testing.T) {}\n")); err != nil || len(iss) != 0 {
			rt.Fatalf("plain test file should produce 0 issues, got %v, %v", iss, err)
		}
		nonRapidCalls := `package sample
import (
	"fmt"
	"testing"
	"pgregory.net/rapid"
)
type fakeRapid struct{ Check func() }
func getFn() func() { return func() {} }
func TestOtherCalls(t *testing.T) {
	_ = rapid.Int()
	fmt.Println("hi")
	getFn()()
	func() {}()
	{
		rapid := fakeRapid{Check: func() {}}
		(rapid.Check)()
	}
	var x int
	x = 1
	_ = x
	if rapid := (fakeRapid{Check: func() {}}); true {
		rapid.Check()
	} else {
		var rapid = fakeRapid{Check: func() {}}
		rapid.Check()
	}
	for rapid := (fakeRapid{Check: func() {}}); false; rapid = (fakeRapid{}) {
		rapid.Check()
	}
loop:
	for _, rapid := range []fakeRapid{{Check: func() {}}} {
		rapid.Check()
		break loop
	}
	var idx int
	for idx = range []int{1} {
		_ = idx
	}
	switch rapid := any(fakeRapid{Check: func() {}}).(type) {
	case fakeRapid:
		rapid.Check()
	}
	switch rapid := (fakeRapid{Check: func() {}}); true {
	case true:
		rapid.Check()
	}
	ch := make(chan fakeRapid, 1)
	select {
	case rapid := <-ch:
		rapid.Check()
	default:
	}
	_ = func(rapid fakeRapid) (out int) {
		rapid.Check()
		return out
	}
	{
		type rapid struct{}
		_ = rapid{}
	}
}
`
		if iss, err := auditTestFileRapidNames("sample/other_test.go", []byte(nonRapidCalls)); err != nil || len(iss) != 0 {
			rt.Fatalf("non-rapid and shadowed Check calls should produce 0 issues, got %v, %v", iss, err)
		}
		// Unshadowed calls across block/control/closure/LHS/RHS/case/comm positions must still be flagged.
		unshadowedCases := []string{
			"package sample\nimport (\n\t\"testing\"\n\t\"pgregory.net/rapid\"\n)\nfunc TestAfterBlockShadow(t *testing.T) {\n\t{ rapid := struct{ Check func() }{}; (rapid.Check)() }\n\t((rapid).Check)(t, func(rt *rapid.T) {})\n}\n",
			"package sample\nimport (\n\t\"testing\"\n\t\"pgregory.net/rapid\"\n)\nfunc TestInDefineRHS(t *testing.T) {\n\trapid := rapid.MakeCheck(func(rt *rapid.T) {})\n\t_ = rapid\n}\n",
			"package sample\nimport (\n\t\"testing\"\n\t\"pgregory.net/rapid\"\n)\nfunc TestInAssignLHS(t *testing.T) {\n\tvar arr [1]int\n\tarr[len(fmt.Sprint(rapid.MakeCheck(func(rt *rapid.T) {})))%1] = 1\n}\n",
			"package sample\nimport (\n\t\"testing\"\n\t\"pgregory.net/rapid\"\n)\nfunc TestInDeclInit(t *testing.T) {\n\tvar rapid = rapid.MakeCheck(func(rt *rapid.T) {})\n\t_ = rapid\n}\n",
			"package sample\nimport (\n\t\"testing\"\n\t\"pgregory.net/rapid\"\n)\nfunc TestInRangeX(t *testing.T) {\n\tfor range []any{rapid.MakeCheck(func(rt *rapid.T) {})} {}\n}\n",
			"package sample\nimport (\n\t\"testing\"\n\t\"pgregory.net/rapid\"\n)\nfunc TestInRangeAssignKey(t *testing.T) {\n\tvar arr [1]int\n\tfor arr[len(fmt.Sprint(rapid.MakeCheck(func(rt *rapid.T) {})))%1] = range []int{1} {}\n}\n",
			"package sample\nimport (\n\t\"testing\"\n\t\"pgregory.net/rapid\"\n)\nfunc TestInSwitchCase(t *testing.T) {\n\tswitch any(nil) {\n\tcase rapid.MakeCheck(func(rt *rapid.T) {}):\n\t}\n}\n",
			"package sample\nimport (\n\t\"testing\"\n\t\"pgregory.net/rapid\"\n)\nfunc TestInSelectComm(t *testing.T) {\n\tch := make(chan any, 1)\n\tselect {\n\tcase ch <- rapid.MakeCheck(func(rt *rapid.T) {}):\n\t}\n}\n",
			"package sample\nimport (\n\t\"testing\"\n\t\"pgregory.net/rapid\"\n)\nfunc TestInFuncLit(t *testing.T) {\n\tf := func() { rapid.Check(t, func(rt *rapid.T) {}) }\n\tf()\n}\n",
			"package sample\nimport (\n\t\"testing\"\n\t\"pgregory.net/rapid\"\n)\nfunc TestInIfCond(t *testing.T) {\n\tif x := 1; x > 0 && rapid.MakeCheck(func(rt *rapid.T) {}) != nil {}\n}\n",
			"package sample\nimport (\n\t\"testing\"\n\t\"pgregory.net/rapid\"\n)\nfunc TestInIfBody(t *testing.T) {\n\tif true { rapid.Check(t, func(rt *rapid.T) {}) }\n}\n",
			"package sample\nimport (\n\t\"testing\"\n\t\"pgregory.net/rapid\"\n)\nfunc TestInSecondClosure(t *testing.T) {\n\t_ = []any{func() { rapid.Check(t, func(rt *rapid.T) {}) }, func() {}}\n}\n",
		}
		for i, src := range unshadowedCases {
			if iss, err := auditTestFileRapidNames("sample/unshadowed_test.go", []byte(src)); err != nil || len(iss) != 1 {
				rt.Fatalf("unshadowed case %d expected 1 issue, got %v err=%v", i, iss, err)
			}
		}
		// Sort ordering across multiple files, lines, and messages.
		multiIssues := []directiveIssue{
			{File: "b.go", Line: 2, Message: "z"},
			{File: "a.go", Line: 5, Message: "b"},
			{File: "a.go", Line: 5, Message: "a"},
			{File: "a.go", Line: 2, Message: "c"},
		}
		sortDirectiveIssues(multiIssues)
		if multiIssues[0].String() != "a.go:2: c" || multiIssues[3].String() != "b.go:2: z" {
			rt.Fatalf("unexpected sorted issues: %v", multiIssues)
		}
		// Empty mutator list check.
		if validMutatorList("") || validMutatorList("all, ") {
			rt.Fatalf("empty mutator list must be invalid")
		}
		// Excluded file, unreadable .go path, and broken *_test.go in workspace walk.
		walkDir := t.TempDir()
		_ = os.MkdirAll(filepath.Join(walkDir, "excluded"), 0o755)
		_ = os.WriteFile(filepath.Join(walkDir, "excluded", "skip.go"), []byte("package skip\nfunc f() {\n\t//norapid\n}\n"), 0o600)
		cfgWalk := filepath.Join(walkDir, ".gremlins.yaml")
		_ = os.WriteFile(cfgWalk, []byte("unleash:\n  exclude-files:\n    - '^excluded/'\n"), 0o600)
		walkPatterns, _ := loadExcludePatterns(cfgWalk)
		if iss, err := auditWorkspaceDirectives(walkDir, walkPatterns); err != nil || len(iss) != 0 {
			rt.Fatalf("excluded dir should be skipped, got %v %v", iss, err)
		}
		badTestDir := t.TempDir()
		_ = os.WriteFile(filepath.Join(badTestDir, "broken_test.go"), []byte("package b\nfunc (\n"), 0o600)
		if _, err := auditWorkspaceDirectives(badTestDir, nil); err == nil {
			rt.Fatalf("broken test file must error in workspace audit")
		}
		badProdDir := t.TempDir()
		_ = os.WriteFile(filepath.Join(badProdDir, "broken.go"), []byte("package b\nfunc (\n"), 0o600)
		if _, err := auditWorkspaceDirectives(badProdDir, nil); err == nil {
			rt.Fatalf("broken prod file must error in workspace audit")
		}
		unreadableDir := t.TempDir()
		var dummyIssues []directiveIssue
		if err := auditWalkedGoFile(unreadableDir, filepath.Join(unreadableDir, "missing.go"), nil, &dummyIssues); err == nil {
			rt.Fatalf("missing .go file must error in auditWalkedGoFile")
		}

		// Verify syntax errors propagate cleanly from prod and test parsers.
		if _, err := analyzeProdFile("broken.go", []byte("package broken\nfunc (")); err == nil {
			rt.Fatalf("expected parse error for broken prod file")
		}
		if _, err := auditTestFileRapidNames("broken_test.go", []byte("package broken\nfunc (")); err == nil {
			rt.Fatalf("expected parse error for broken test file")
		}
		// Ensure unrelated comments like //norapids or //nomutants do not false-positive.
		if _, msg, ok := validateNorapidComment("//norapids are not directives"); ok || msg != "" {
			rt.Fatalf("unexpected match on non-directive comment")
		}
		if msg, ok := validateNomutantComment("//nomutants are not directives"); ok || msg != "" {
			rt.Fatalf("unexpected match on non-directive nomutant comment")
		}
	})
}

// buildInvalidFixture returns a relative file path and Go source exhibiting badKind.
func buildInvalidFixture(badKind string) (string, string) {
	switch badKind {
	case "bare-norapid":
		return "sub/bad.go", "package sample\nfunc f() int {\n\treturn 1 //norapid\n}\n"
	case "empty-norapid":
		return "sub/bad.go", "package sample\nfunc f() int {\n\treturn 1 //norapid:   \n}\n"
	case "punct-norapid":
		return "sub/bad.go", "package sample\nfunc f() int {\n\treturn 1 //norapid: ---\n}\n"
	case "file-norapid":
		return "sub/bad.go", "//norapid: whole file\npackage sample\nfunc f() int { return 1 }\n"
	case "dangling-norapid":
		return "sub/bad.go", "package sample\nfunc f() int {\n\t//norapid: applies to nothing\n\n\treturn 1\n}\n"
	case "bare-nomutant":
		return "sub/bad.go", "package sample\nfunc f() int {\n\treturn 1 + 2 //nomutant\n}\n"
	case "spaced-nomutant":
		return "sub/bad.go", "package sample\nfunc f() int {\n\treturn 1 + 2 // nomutant:all reason\n}\n"
	case "empty-nomutant-list":
		return "sub/bad.go", "package sample\nfunc f() int {\n\treturn 1 + 2 //nomutant: reason\n}\n"
	case "reasonless-nomutant":
		return "sub/bad.go", "package sample\nfunc f() int {\n\treturn 1 + 2 //nomutant:all\n}\n"
	case "unregistered-default":
		return "sub/bad_test.go", "package sample\nimport (\n\t\"testing\"\n\t\"pgregory.net/rapid\"\n)\nfunc TestProp(t *testing.T) { rapid.Check(t, func(t *rapid.T) {}) }\n"
	case "unregistered-alias":
		return "sub/bad_test.go", "package sample\nimport (\n\t\"testing\"\n\trp \"pgregory.net/rapid\"\n)\nfunc TestPropAlias(t *testing.T) { _ = rp.MakeCheck(func(t *rp.T) {}) }\n"
	case "unregistered-paren":
		return "sub/bad_test.go", "package sample\nimport (\n\t\"testing\"\n\t\"pgregory.net/rapid\"\n)\nfunc TestPropParen(t *testing.T) { (rapid.Check)(t, func(t *rapid.T) {}) }\n"
	default:
		return "sub/bad_test.go", "package sample\nimport (\n\t\"testing\"\n\t. \"pgregory.net/rapid\"\n)\nfunc TestPropDot(t *testing.T) { Check(t, func(t *T) {}) }\n"
	}
}

// TestRapidCoverProfileAndFallbackEvaluation exercises coverprofile parsing,
// closing-brace filtering, Rapid event validation, reverse-importer discovery,
// and CLI modes (directives, plan, evaluate with Phase 2 fallback).
func TestRapidCoverProfileAndFallbackEvaluation(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		checks := rapid.IntRange(10, 200).Draw(rt, "checks")
		coverInPhase2 := rapid.Bool().Draw(rt, "coverInPhase2")
		includeFallback := rapid.Bool().Draw(rt, "includeFallback")

		dir := t.TempDir()
		modPath := "example.com/demo"
		writeTestWorkspace(t, dir)

		diffFile := filepath.Join(dir, "diff.patch")
		diffContent := strings.Join([]string{
			"diff --git a/core/core.go b/core/core.go",
			"+++ b/core/core.go",
			"@@ -4,0 +4,8 @@",
			"diff --git a/core/other_windows.go b/core/other_windows.go",
			"+++ b/core/other_windows.go",
			"@@ -1,0 +1,4 @@",
			"diff --git a/core/core_test.go b/core/core_test.go",
			"+++ b/core/core_test.go",
			"@@ -1,0 +1,2 @@",
		}, "\n") + "\n"
		if err := os.WriteFile(diffFile, []byte(diffContent), 0o600); err != nil {
			rt.Fatalf("write diff: %v", err)
		}

		pkgsFile := filepath.Join(dir, "pkgs.json")
		pkgs := []goPackage{
			{
				ImportPath: modPath,
				Module:     &goModule{Path: modPath},
				GoFiles:    []string{"root.go"},
			},
			{
				ImportPath:     modPath + "/core",
				Module:         &goModule{Path: modPath},
				GoFiles:        []string{"core.go"},
				CgoFiles:       []string{"cgo.go"},
				IgnoredGoFiles: []string{"other_windows.go", "other_windows_test.go"},
				TestGoFiles:    []string{"core_test.go"},
			},
			{
				ImportPath:   modPath + "/consumer",
				Module:       &goModule{Path: modPath},
				GoFiles:      []string{"consumer.go"},
				Deps:         []string{modPath + "/core"},
				XTestImports: []string{modPath + "/core"},
			},
			{
				ImportPath:  modPath + "/testonly",
				Module:      &goModule{Path: modPath},
				GoFiles:     []string{"t.go"},
				TestImports: []string{modPath + "/consumer"},
			},
		}
		var pkgBuf bytes.Buffer
		for _, p := range pkgs {
			_ = json.NewEncoder(&pkgBuf).Encode(p)
		}
		if err := os.WriteFile(pkgsFile, pkgBuf.Bytes(), 0o600); err != nil {
			rt.Fatalf("write pkgs: %v", err)
		}

		// 1. directives mode succeeds on clean workspace.
		var outBuf, errBuf bytes.Buffer
		if code := runCLI([]string{"-mode=directives", "-dir=" + dir}, &outBuf, &errBuf); code != exitOK {
			rt.Fatalf("directives mode failed (%d): %s", code, errBuf.String())
		}

		// 2. plan mode outputs compiled files, skipped build-tag file, and phase1 packages.
		outBuf.Reset()
		errBuf.Reset()
		planArgs := []string{"-mode=plan", "-dir=" + dir, "-diff=" + diffFile, "-packages=" + pkgsFile}
		if code := runCLI(planArgs, &outBuf, &errBuf); code != exitOK {
			rt.Fatalf("plan mode failed (%d): %s", code, errBuf.String())
		}
		var plan diffPlan
		if err := json.Unmarshal(outBuf.Bytes(), &plan); err != nil {
			rt.Fatalf("unmarshal plan: %v", err)
		}
		if len(plan.SkippedBuildTagFiles) != 1 || plan.SkippedBuildTagFiles[0] != "core/other_windows.go" {
			rt.Fatalf("unexpected skipped build tag files: %v", plan.SkippedBuildTagFiles)
		}
		if len(plan.Phase1Packages) != 1 || plan.Phase1Packages[0] != modPath+"/core" {
			rt.Fatalf("unexpected phase1 packages: %v", plan.Phase1Packages)
		}

		// 3. Phase 1 evaluate: line 5 covered, line 7 uncovered (needs fallback), line 9 suppressed.
		//    Also include a zero-Rapid startup-only run claiming count=99 for lines 6-7 to prove
		//    binaries with zero completed properties are never credited as Rapid coverage.
		events1 := filepath.Join(dir, "events1.json")
		okEventStream := buildRapidEventStream(modPath+"/core", "TestRapidCore", checks)
		_ = os.WriteFile(events1, []byte(okEventStream), 0o600)
		startupEvents := filepath.Join(dir, "startup_events.json")
		_ = os.WriteFile(startupEvents, []byte(`{"Action":"start","Package":"example.com/demo/startup"}`+"\n"+`{"Action":"pass","Package":"example.com/demo/startup"}`+"\n"), 0o600)

		cov1 := filepath.Join(dir, "cov1.out")
		cov1Text := strings.Join([]string{
			"mode: count",
			modPath + "/core/core.go:4.20,5.12 1 5",
			modPath + "/core/core.go:6.2,8.1 1 0",
			modPath + "/core/core.go:9.2,10.1 1 0",
		}, "\n") + "\n"
		_ = os.WriteFile(cov1, []byte(cov1Text), 0o600)
		startupCov := filepath.Join(dir, "startup.cov")
		_ = os.WriteFile(startupCov, []byte("mode: count\n"+modPath+"/core/core.go:6.2,8.1 1 99\n"), 0o600)

		runs1Path := filepath.Join(dir, "runs1.jsonl")
		writeRunsManifestFile(t, runs1Path, []testRunRecord{
			{Package: modPath + "/startup", Events: startupEvents, Cover: startupCov},
			{Package: modPath + "/core", Events: events1, Cover: cov1},
		})

		fallbackPath := filepath.Join(dir, "fallback.json")
		eval1Args := []string{
			"-mode=evaluate",
			"-dir=" + dir,
			"-diff=" + diffFile,
			"-packages=" + pkgsFile,
			"-runs=" + runs1Path,
			fmt.Sprintf("-rapid-checks=%d", checks),
		}
		if includeFallback {
			eval1Args = append(eval1Args, "-fallback-out="+fallbackPath)
		}

		outBuf.Reset()
		errBuf.Reset()
		code1 := runCLI(eval1Args, &outBuf, &errBuf)
		if !includeFallback {
			if code1 != exitFailed || !strings.Contains(errBuf.String(), "core/core.go:6-7 (func Compute)") {
				rt.Fatalf("expected failure with exact span, got code=%d stderr=%q", code1, errBuf.String())
			}
			return
		}
		if code1 != exitFallbackNeeded || errBuf.Len() != 0 {
			rt.Fatalf("expected fallback exit code 2 with empty stderr, got %d (stderr=%q)", code1, errBuf.String())
		}

		var fb fallbackPlan
		fbBytes, err := os.ReadFile(fallbackPath)
		if err != nil {
			rt.Fatalf("read fallback plan: %v", err)
		}
		if err := json.Unmarshal(fbBytes, &fb); err != nil {
			rt.Fatalf("unmarshal fallback plan: %v", err)
		}
		if len(fb.Packages) != 2 || fb.Packages[0] != modPath+"/consumer" || fb.Packages[1] != modPath+"/testonly" {
			rt.Fatalf("unexpected fallback packages: %v", fb.Packages)
		}

		// 4. Phase 2 evaluate with merged coverprofile.
		events2 := filepath.Join(dir, "events2.json")
		_ = os.WriteFile(events2, []byte(buildRapidEventStream(modPath+"/consumer", "TestRapidConsumer", checks)), 0o600)

		cov2 := filepath.Join(dir, "cov2.out")
		phase2Count := 0
		if coverInPhase2 {
			phase2Count = 3
		}
		cov2Text := fmt.Sprintf("mode: count\n%s/core/core.go:6.2,8.1 1 %d\n", modPath, phase2Count)
		_ = os.WriteFile(cov2, []byte(cov2Text), 0o600)

		runs2Path := filepath.Join(dir, "runs2.jsonl")
		writeRunsManifestFile(t, runs2Path, []testRunRecord{
			{Package: modPath + "/startup", Events: startupEvents, Cover: startupCov},
			{Package: modPath + "/core", Events: events1, Cover: cov1},
			{Package: modPath + "/consumer", Events: events2, Cover: cov2},
		})

		outBuf.Reset()
		errBuf.Reset()
		eval2Args := []string{
			"-mode=evaluate",
			"-dir=" + dir,
			"-diff=" + diffFile,
			"-packages=" + pkgsFile,
			"-runs=" + runs2Path,
			fmt.Sprintf("-rapid-checks=%d", checks),
			"-final",
		}
		code2 := runCLI(eval2Args, &outBuf, &errBuf)
		if coverInPhase2 {
			if code2 != exitOK || !strings.Contains(outBuf.String(), "rapid:diff: PASS") || !strings.Contains(outBuf.String(), "suppressed core/core.go:9") {
				rt.Fatalf("expected PASS with suppression note, got code=%d stdout=%q stderr=%q", code2, outBuf.String(), errBuf.String())
			}
		} else if code2 != exitFailed || !strings.Contains(errBuf.String(), "core/core.go:6-7 (func Compute)") {
			rt.Fatalf("expected FAIL with exact file:line, got code=%d stderr=%q", code2, errBuf.String())
		}
	})
}

// writeTestWorkspace creates a minimal multi-file production workspace inside dir.
func writeTestWorkspace(t *testing.T, dir string) {
	t.Helper()
	_ = os.MkdirAll(filepath.Join(dir, "core"), 0o755)
	coreSrc := strings.Join([]string{
		"package core",
		"",
		"// Compute exercises covered, uncovered, and suppressed lines.",
		"func Compute(x int) int {",
		"\tif x > 0 {",
		"\t\tx++",
		"\t\treturn x",
		"\t}",
		"\treturn -1 //norapid: defensive fallback",
		"}",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "core", "core.go"), []byte(coreSrc), 0o600); err != nil {
		t.Fatalf("write core.go: %v", err)
	}
	otherSrc := "//go:build windows\n\npackage core\nfunc winOnly() {}\n"
	if err := os.WriteFile(filepath.Join(dir, "core", "other_windows.go"), []byte(otherSrc), 0o600); err != nil {
		t.Fatalf("write other_windows.go: %v", err)
	}
}

// buildRapidEventStream builds a passing `go test -json` stream for one TestRapid* test.
func buildRapidEventStream(pkg, testName string, checks int) string {
	events := []testEvent{
		{Action: "start", Package: pkg},
		{Action: "output", Package: pkg, Output: "=== RUN   " + testName + "\n"},
		{Action: "run", Package: pkg, Test: testName},
		{Action: "output", Package: pkg, Test: testName, Output: fmt.Sprintf("    [rapid] OK, passed %d tests (1ms)\n", checks)},
		{Action: "pass", Package: pkg, Test: testName},
		{Action: "pass", Package: pkg},
	}
	var buf strings.Builder
	buf.WriteByte('\n')
	for _, ev := range events {
		b, err := json.Marshal(ev)
		if err != nil {
			panic(err)
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	return buf.String()
}

// writeRunsManifestFile writes a JSONL manifest of testRunRecord entries with
// a blank line to exercise blank-line skipping in parseRunsManifest.
func writeRunsManifestFile(t *testing.T, path string, runs []testRunRecord) {
	t.Helper()
	var buf strings.Builder
	buf.WriteByte('\n')
	for _, r := range runs {
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatalf("marshal run record: %v", err)
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(path, []byte(buf.String()), 0o600); err != nil {
		t.Fatalf("write runs manifest: %v", err)
	}
}

// TestRapidEventAndCLIErrorPaths verifies validateRapidEvents, parseCoverProfile,
// parseRunsManifest, unmeasured-function detection, and runCLI error paths.
func TestRapidEventAndCLIErrorPaths(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		checks := rapid.IntRange(5, 50).Draw(rt, "checks")
		wrong := checks + rapid.IntRange(1, 10).Draw(rt, "delta")

		// Failed test event.
		failJSON := `{"Action":"output","Package":"p","Test":"TestRapidA","Output":"boom\n"}` + "\n" +
			`{"Action":"fail","Package":"p","Test":"TestRapidA"}` + "\n"
		if _, err := validateRapidEvents(strings.NewReader(failJSON), checks); err == nil || !strings.Contains(err.Error(), "boom") {
			rt.Fatalf("expected failure output, got %v", err)
		}

		// Skipped test and skipped package.
		skipTest := `{"Action":"skip","Package":"p","Test":"TestRapidA"}` + "\n"
		if _, err := validateRapidEvents(strings.NewReader(skipTest), checks); err == nil || !strings.Contains(err.Error(), "TestRapidA") {
			rt.Fatalf("expected skipped test error, got %v", err)
		}
		skipPkg := `{"Action":"skip","Package":"p"}` + "\n"
		if _, err := validateRapidEvents(strings.NewReader(skipPkg), checks); err == nil || !strings.Contains(err.Error(), "p") {
			rt.Fatalf("expected skipped package error, got %v", err)
		}

		// Count mismatch and incomplete test (no rapid.Check).
		mismatch := buildRapidEventStream("p", "TestRapidA", wrong)
		if _, err := validateRapidEvents(strings.NewReader(mismatch), checks); err == nil || !strings.Contains(err.Error(), "mismatch") {
			rt.Fatalf("expected count mismatch error, got %v", err)
		}
		incomplete := `{"Action":"run","Package":"p","Test":"TestRapidFake"}` + "\n" +
			`{"Action":"pass","Package":"p","Test":"TestRapidFake"}` + "\n"
		if _, err := validateRapidEvents(strings.NewReader(incomplete), checks); err == nil || !strings.Contains(err.Error(), "TestRapidFake") {
			rt.Fatalf("expected incomplete error, got %v", err)
		}

		// Malformed JSON and reader error.
		if _, err := validateRapidEvents(strings.NewReader("{bad\n"), checks); err == nil {
			rt.Fatalf("expected JSON parse error")
		}
		if _, err := validateRapidEvents(failingReader{}, checks); err == nil {
			rt.Fatalf("expected reader error")
		}
		if _, err := parseRunsManifest(strings.NewReader("{bad\n")); err == nil {
			rt.Fatalf("expected runs manifest JSON parse error")
		}
		if _, err := parseRunsManifest(failingReader{}); err == nil {
			rt.Fatalf("expected runs manifest reader error")
		}

		// Malformed coverprofiles and effectiveEndLine edge cases.
		for _, bad := range []string{
			"too few\n",
			"nocolon 1 1\n",
			"a.go:1.1 1 1\n",
			"a.go:1,2.1 1 1\n",
			"a.go:0.1,2.1 1 1\n",
			"a.go:1.0,2.1 1 1\n",
			"a.go:1.1,bad.1 1 1\n",
			"a.go:1.1,2.1 -1 1\n",
			"a.go:1.1,2.1 1 -1\n",
		} {
			if err := parseCoverProfile(strings.NewReader(bad), "mod", map[blockKey]coverBlock{}); err == nil {
				rt.Fatalf("expected coverprofile parse error for %q", bad)
			}
		}
		if err := parseCoverProfile(failingReader{}, "mod", map[blockKey]coverBlock{}); err == nil {
			rt.Fatalf("expected reader error on parseCoverProfile")
		}

		// effectiveEndLine single-line, whitespace-before-EndCol, and out-of-range lines.
		lines := []string{"func f() {", "\treturn 1", "\t}"}
		if got := effectiveEndLine(coverBlock{Key: blockKey{StartLine: 2, EndLine: 2, EndCol: 10}}, lines); got != 2 {
			rt.Fatalf("single-line block should return EndLine 2, got %d", got)
		}
		if got := effectiveEndLine(coverBlock{Key: blockKey{StartLine: 2, EndLine: 3, EndCol: 2}}, lines); got != 2 {
			rt.Fatalf("expected whitespace-only prefix before brace to trim to line 2, got %d", got)
		}
		if got := effectiveEndLine(coverBlock{Key: blockKey{StartLine: 2, EndLine: 3, EndCol: 4}}, []string{"a", "b", "  x"}); got != 3 {
			rt.Fatalf("expected code before EndCol to keep line 3, got %d", got)
		}
		if got := effectiveEndLine(coverBlock{Key: blockKey{StartLine: 2, EndLine: 10, EndCol: 2}}, lines); got != 10 {
			rt.Fatalf("expected out-of-range EndLine to stay 10, got %d", got)
		}
		if got := trimmedLine(lines, 99); got != "" {
			rt.Fatalf("expected empty snippet for out-of-range line, got %q", got)
		}
		// evaluateCoverage skips files with nil analysis and untouched blocks,
		// and flags unmeasured changed executable functions (e.g. TestMain early exit).
		covRep := evaluateCoverage(
			map[string]string{"nil.go": "mod/p", "a.go": "mod/p"},
			map[string][]lineRange{"a.go": {{Start: 99, End: 100}}},
			map[blockKey]coverBlock{
				{File: "a.go", StartLine: 1, StartCol: 1, EndLine: 1, EndCol: 5}: {
					Key: blockKey{File: "a.go", StartLine: 1, StartCol: 1, EndLine: 1, EndCol: 5},
				},
			},
			map[string]*fileAnalysis{"a.go": {CodeLines: map[int]bool{1: true}, Lines: []string{"x := 1"}}},
		)
		if len(covRep.Uncovered) != 0 || covRep.CoveredBlocks != 0 {
			rt.Fatalf("untouched block and nil analysis should report 0 uncovered, got %+v", covRep)
		}
		unmeasuredAnalysis, err := analyzeProdFile("u.go", []byte("package u\nfunc F() int {\n\treturn 1\n}\n"))
		if err != nil {
			rt.Fatalf("analyzeProdFile u.go: %v", err)
		}
		unmeasuredRep := evaluateCoverage(
			map[string]string{"u.go": "mod/u"},
			map[string][]lineRange{"u.go": {{Start: 2, End: 4}}},
			map[blockKey]coverBlock{},
			map[string]*fileAnalysis{"u.go": unmeasuredAnalysis},
		)
		if len(unmeasuredRep.Uncovered) != 1 || unmeasuredRep.Uncovered[0].StartLine != 3 {
			rt.Fatalf("missing coverprofile blocks for changed executable func must be reported uncovered, got %+v", unmeasuredRep.Uncovered)
		}

		// uncoveredSpan formatting variants.
		single := uncoveredSpan{File: "a.go", StartLine: 5, EndLine: 5}.String()
		if single != "a.go:5" {
			rt.Fatalf("unexpected single span string: %q", single)
		}
		if _, err := parseGoListJSON(strings.NewReader("{bad")); err == nil {
			rt.Fatalf("expected parseGoListJSON error")
		}

		// CLI error branches (keep cleanDir separate from badDir so workspace walks stay isolated).
		var out, errOut bytes.Buffer
		cleanDir := t.TempDir()
		badDir := t.TempDir()
		_ = os.WriteFile(filepath.Join(badDir, "x.go"), []byte("package x\nfunc f() {\n\treturn //norapid\n}\n"), 0o600)

		if runCLI([]string{"-badflag"}, &out, &errOut) != exitFailed {
			rt.Fatalf("unknown flag must fail")
		}
		if runCLI([]string{"-rapid-checks=0"}, &out, &errOut) != exitFailed {
			rt.Fatalf("rapid-checks=0 must fail")
		}
		if runCLI([]string{"-mode=unknown"}, &out, &errOut) != exitFailed {
			rt.Fatalf("unknown mode must fail")
		}
		if runCLI([]string{"-mode=directives", "-dir=" + cleanDir, "-gremlins=" + cleanDir}, &out, &errOut) != exitFailed {
			rt.Fatalf("unreadable gremlins config must fail directives mode")
		}
		if runCLI([]string{"-mode=directives", "-dir=" + filepath.Join(cleanDir, "nope")}, &out, &errOut) != exitFailed {
			rt.Fatalf("missing dir must fail directives mode")
		}
		errOut.Reset()
		if runCLI([]string{"-mode=directives", "-dir=" + badDir}, &out, &errOut) != exitFailed || !strings.Contains(errOut.String(), "x.go:3") {
			rt.Fatalf("bare //norapid must fail directives mode with x.go:3, got %q", errOut.String())
		}
		errOut.Reset()
		if runCLI([]string{"-mode=plan", "-dir=" + badDir}, &out, &errOut) != exitFailed || !strings.Contains(errOut.String(), "x.go:3") {
			rt.Fatalf("bare //norapid must fail plan mode with x.go:3, got %q", errOut.String())
		}
		if runCLI([]string{"-mode=plan", "-dir=" + cleanDir, "-gremlins=" + cleanDir}, &out, &errOut) != exitFailed {
			rt.Fatalf("bad gremlins must fail plan mode")
		}
		if runCLI([]string{"-mode=plan", "-dir=" + filepath.Join(cleanDir, "nope")}, &out, &errOut) != exitFailed {
			rt.Fatalf("missing dir must fail plan mode")
		}
		if runCLI([]string{"-mode=plan", "-dir=" + cleanDir}, &out, &errOut) != exitFailed {
			rt.Fatalf("missing -packages must fail plan mode")
		}
		emptyPkgs := filepath.Join(cleanDir, "empty_pkgs.json")
		_ = os.WriteFile(emptyPkgs, nil, 0o600)
		if runCLI([]string{"-mode=plan", "-dir=" + cleanDir, "-packages=" + emptyPkgs}, failingWriter{}, &errOut) != exitFailed {
			rt.Fatalf("encode failure must fail plan mode")
		}
		if runCLI([]string{"-mode=evaluate", "-dir=" + cleanDir, "-gremlins=" + cleanDir}, &out, &errOut) != exitFailed {
			rt.Fatalf("bad gremlins must fail evaluate mode")
		}
		if runCLI([]string{"-mode=evaluate", "-dir=" + cleanDir, "-runs=" + filepath.Join(cleanDir, "missing.jsonl")}, &out, &errOut) != exitFailed {
			rt.Fatalf("missing runs manifest must fail evaluate mode")
		}
		// Missing events file referenced by runs manifest fails cleanly.
		missEvRuns := filepath.Join(cleanDir, "miss_ev.jsonl")
		writeRunsManifestFile(t, missEvRuns, []testRunRecord{{Package: "p", Events: filepath.Join(cleanDir, "missing.json")}})
		if runCLI([]string{"-mode=evaluate", "-dir=" + cleanDir, "-runs=" + missEvRuns, "-packages=" + emptyPkgs}, &out, &errOut) != exitFailed {
			rt.Fatalf("missing events file in runs manifest must fail evaluate mode")
		}
		// Verify bad events file fails in loadCreditedCoverage even when -packages is valid.
		badEvents := filepath.Join(cleanDir, "bad_events.json")
		_ = os.WriteFile(badEvents, []byte("{bad\n"), 0o600)
		badEvRuns := filepath.Join(cleanDir, "bad_ev.jsonl")
		writeRunsManifestFile(t, badEvRuns, []testRunRecord{{Package: "p", Events: badEvents}})
		errOut.Reset()
		if runCLI([]string{"-mode=evaluate", "-dir=" + cleanDir, "-runs=" + badEvRuns, "-packages=" + emptyPkgs}, &out, &errOut) != exitFailed || !strings.Contains(errOut.String(), "parse go test json") {
			rt.Fatalf("malformed events file must fail evaluate mode with json error, got %q", errOut.String())
		}
		// -rapid-checks=1 is the valid lower boundary.
		out.Reset()
		errOut.Reset()
		if runCLI([]string{"-mode=directives", "-dir=" + cleanDir, "-rapid-checks=1"}, &out, &errOut) != exitOK {
			rt.Fatalf("-rapid-checks=1 must succeed, got %q", errOut.String())
		}
		if runCLI([]string{"-mode=evaluate", "-dir=" + cleanDir, "-packages=" + filepath.Join(cleanDir, "missing.json")}, &out, &errOut) != exitFailed {
			rt.Fatalf("missing packages file must fail evaluate mode")
		}
		if runCLI([]string{"-mode=evaluate", "-dir=" + cleanDir, "-diff=" + filepath.Join(cleanDir, "missing.patch"), "-packages=" + emptyPkgs}, &out, &errOut) != exitFailed {
			rt.Fatalf("missing diff file must fail evaluate mode")
		}
		if runCLI([]string{"-mode=evaluate", "-dir=" + cleanDir, "-untracked=" + filepath.Join(cleanDir, "missing.list"), "-packages=" + emptyPkgs}, &out, &errOut) != exitFailed {
			rt.Fatalf("missing untracked file must fail evaluate mode")
		}
		// Missing and malformed coverprofile in a run with completed Rapid test fails cleanly.
		okEvents := filepath.Join(cleanDir, "ok_ev.json")
		_ = os.WriteFile(okEvents, []byte(buildRapidEventStream("p", "TestRapidP", 100)), 0o600)
		missCovRuns := filepath.Join(cleanDir, "miss_cov.jsonl")
		writeRunsManifestFile(t, missCovRuns, []testRunRecord{{Package: "p", Events: okEvents, Cover: filepath.Join(cleanDir, "missing.cov")}})
		if runCLI([]string{"-mode=evaluate", "-dir=" + cleanDir, "-packages=" + emptyPkgs, "-runs=" + missCovRuns}, &out, &errOut) != exitFailed {
			rt.Fatalf("missing cover file must fail evaluate mode")
		}
		badCov := filepath.Join(cleanDir, "bad.cov")
		_ = os.WriteFile(badCov, []byte("not a valid cover line\n"), 0o600)
		badCovRuns := filepath.Join(cleanDir, "bad_cov.jsonl")
		writeRunsManifestFile(t, badCovRuns, []testRunRecord{{Package: "p", Events: okEvents, Cover: badCov}})
		if runCLI([]string{"-mode=evaluate", "-dir=" + cleanDir, "-packages=" + emptyPkgs, "-runs=" + badCovRuns}, &out, &errOut) != exitFailed {
			rt.Fatalf("malformed cover file must fail evaluate mode")
		}
		// Unwritable fallback-out path fails cleanly.
		evalDir := t.TempDir()
		writeTestWorkspace(t, evalDir)
		pkgBytes, _ := json.Marshal(goPackage{ImportPath: "example.com/demo/core", Module: &goModule{Path: "example.com/demo"}, GoFiles: []string{"core.go"}})
		pkgBytes2, _ := json.Marshal(goPackage{ImportPath: "example.com/demo/use", Module: &goModule{Path: "example.com/demo"}, Deps: []string{"example.com/demo/core"}})
		twoPkgs := filepath.Join(evalDir, "two.json")
		_ = os.WriteFile(twoPkgs, append(append(pkgBytes, '\n'), pkgBytes2...), 0o600)
		untrackedFile := filepath.Join(evalDir, "untracked.list")
		_ = os.WriteFile(untrackedFile, []byte("core/core.go\x00"), 0o600)
		covFile := filepath.Join(evalDir, "c.cov")
		_ = os.WriteFile(covFile, []byte("mode: count\nexample.com/demo/core/core.go:5.2,7.10 1 0\n"), 0o600)
		covRuns := filepath.Join(evalDir, "cov.jsonl")
		writeRunsManifestFile(t, covRuns, []testRunRecord{{Package: "example.com/demo/core", Events: okEvents, Cover: covFile}})
		errOut.Reset()
		if runCLI([]string{
			"-mode=evaluate",
			"-dir=" + evalDir,
			"-untracked=" + untrackedFile,
			"-packages=" + twoPkgs,
			"-runs=" + covRuns,
			"-fallback-out=" + filepath.Join(evalDir, "nonexistent", "fb.json"),
		}, &out, &errOut) != exitFailed || !strings.Contains(errOut.String(), "write fallback plan") {
			rt.Fatalf("unwritable fallback-out must fail with write error, got %q", errOut.String())
		}
		// Missing source file in analyzeCompiledFiles fails cleanly.
		missingSrcPkgs := filepath.Join(evalDir, "miss_src.json")
		missPkg, _ := json.Marshal(goPackage{ImportPath: "example.com/demo/core", Module: &goModule{Path: "example.com/demo"}, GoFiles: []string{"gone.go"}})
		_ = os.WriteFile(missingSrcPkgs, missPkg, 0o600)
		missUntracked := filepath.Join(evalDir, "miss_untracked.list")
		_ = os.WriteFile(missUntracked, []byte("core/gone.go\x00"), 0o600)
		if runCLI([]string{"-mode=evaluate", "-dir=" + evalDir, "-untracked=" + missUntracked, "-packages=" + missingSrcPkgs}, &out, &errOut) != exitFailed {
			rt.Fatalf("missing compiled file must fail evaluate")
		}
		// Unparseable source file in analyzeCompiledFiles fails cleanly.
		_ = os.WriteFile(filepath.Join(evalDir, "core", "gone.go"), []byte("package core\nfunc (\n"), 0o600)
		if runCLI([]string{"-mode=evaluate", "-dir=" + evalDir, "-untracked=" + missUntracked, "-packages=" + missingSrcPkgs}, &out, &errOut) != exitFailed {
			rt.Fatalf("syntax error in compiled file must fail evaluate")
		}
		if got := resolveConfigPath(cleanDir, "/abs/path.yaml"); got != "/abs/path.yaml" {
			rt.Fatalf("absolute config path should stay unchanged, got %q", got)
		}
		if got := resolveConfigPath(cleanDir, ""); got != "" {
			rt.Fatalf("empty config path should stay empty, got %q", got)
		}
	})
}
