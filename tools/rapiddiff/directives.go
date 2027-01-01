package main

import (
	"cmp"
	"fmt"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// directiveIssue describes a malformed, bare, dangling, or unregistered
// annotation or property test found during static auditing.
type directiveIssue struct {
	File    string
	Line    int
	Message string
}

// String formats the issue as "file:line: message".
func (d directiveIssue) String() string {
	return fmt.Sprintf("%s:%d: %s", d.File, d.Line, d.Message)
}

// execFuncRange records the line span and executable statement lines of a
// production function whose body must be instrumented in Go coverprofiles.
type execFuncRange struct {
	StartLine int
	EndLine   int
	ExecLines []int
}

// fileAnalysis holds the parsed executable token lines, valid //norapid
// suppression ranges, enclosing function names, executable functions, and
// directive issues for a single production Go source file.
type fileAnalysis struct {
	CodeLines       map[int]bool
	SuppressedLines map[int]string
	FuncNames       map[int]string
	ExecFuncs       []execFuncRange
	Lines           []string
	Issues          []directiveIssue
}

// mutatorTokenPattern matches a valid Gremlins mutator identifier or "all".
var mutatorTokenPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// prodAnalyzer holds parsed AST context while validating directives in one file.
type prodAnalyzer struct {
	fset            *token.FileSet
	file            *ast.File
	relPath         string
	packageLine     int
	tokenLines      map[int]bool
	directiveLines  map[int]bool
	docCommentFuncs map[*ast.Comment]*ast.FuncDecl
	analysis        *fileAnalysis
}

// analyzeProdFile parses src for relPath, validates all //norapid and
// //nomutant directives, and computes code lines, suppression lines,
// executable functions, and enclosing function labels.
func analyzeProdFile(relPath string, src []byte) (*fileAnalysis, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, relPath, src, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", relPath, err)
	}

	codeLines := collectCodeLines(relPath, src)
	tokenLines := collectTokenLines(fset, file)
	pa := &prodAnalyzer{
		fset:            fset,
		file:            file,
		relPath:         relPath,
		packageLine:     fset.Position(file.Package).Line,
		tokenLines:      tokenLines,
		directiveLines:  collectDirectiveLines(fset, file, tokenLines),
		docCommentFuncs: collectFuncDocComments(file),
		analysis: &fileAnalysis{
			CodeLines:       codeLines,
			SuppressedLines: make(map[int]string),
			FuncNames:       collectFuncNames(fset, file),
			ExecFuncs:       collectExecFuncs(fset, file, codeLines),
			Lines:           strings.Split(strings.ReplaceAll(string(src), "\r\n", "\n"), "\n"),
		},
	}

	for _, cg := range file.Comments {
		for _, c := range cg.List {
			pa.inspectComment(c)
		}
	}

	return pa.analysis, nil
}

// inspectComment validates one comment in a production Go file and records
// any directive issues or //norapid suppression spans.
func (p *prodAnalyzer) inspectComment(c *ast.Comment) {
	line := p.fset.Position(c.Pos()).Line
	if msg, isNomutant := validateNomutantComment(c.Text); isNomutant {
		if msg != "" {
			p.analysis.Issues = append(p.analysis.Issues, directiveIssue{File: p.relPath, Line: line, Message: msg})
		}
		return
	}

	reason, msg, isNorapid := validateNorapidComment(c.Text)
	if !isNorapid {
		return
	}
	if msg != "" {
		p.analysis.Issues = append(p.analysis.Issues, directiveIssue{File: p.relPath, Line: line, Message: msg})
		return
	}

	p.applyNorapid(c, line, reason)
}

// applyNorapid resolves the target lines of a valid //norapid comment
// or records an issue when it is file-level or dangling.
func (p *prodAnalyzer) applyNorapid(c *ast.Comment, line int, reason string) {
	if line <= p.packageLine {
		p.analysis.Issues = append(p.analysis.Issues, directiveIssue{
			File:    p.relPath,
			Line:    line,
			Message: "//norapid directive is not allowed at file level; place it on a specific function or statement",
		})
		return
	}

	if p.tokenLines[line] {
		p.suppressInline(line, reason)
		return
	}

	if fn := p.docCommentFuncs[c]; fn != nil {
		markLineRange(p.analysis.SuppressedLines, p.fset.Position(fn.Pos()).Line, p.fset.Position(fn.End()).Line, reason)
		return
	}

	targetLine := nextNonDirectiveLine(line, p.directiveLines)
	node, found := targetNodeForOwnLineNorapid(p.fset, p.file, targetLine)
	if !found {
		p.analysis.Issues = append(p.analysis.Issues, directiveIssue{
			File:    p.relPath,
			Line:    line,
			Message: "//norapid directive applies to no function or statement; place it directly above or inline on the target",
		})
		return
	}

	markLineRange(p.analysis.SuppressedLines, p.fset.Position(node.Pos()).Line, p.fset.Position(node.End()).Line, reason)
}

// suppressInline marks the line of an end-of-line //norapid directive,
// plus either the full function whose opening brace is on line or the
// outermost non-block statement or spec ending on line.
func (p *prodAnalyzer) suppressInline(line int, reason string) {
	if fn, ok := funcOpeningOnLine(p.fset, p.file, line); ok {
		markLineRange(p.analysis.SuppressedLines, p.fset.Position(fn.Pos()).Line, p.fset.Position(fn.End()).Line, reason)
		return
	}

	p.analysis.SuppressedLines[line] = reason
	if node, ok := outermostStmtEndingOnLine(p.fset, p.file, line); ok {
		markLineRange(p.analysis.SuppressedLines, p.fset.Position(node.Pos()).Line, p.fset.Position(node.End()).Line, reason)
	}
}

// markLineRange records reason for every line in [start, end].
func markLineRange(dst map[int]string, start, end int, reason string) {
	for offset := range end - start + 1 {
		dst[start+offset] = reason
	}
}

// validateNorapidComment checks whether text is a //norapid directive and
// returns its reason or an error message if bare or missing a reason.
func validateNorapidComment(text string) (string, string, bool) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "//") {
		return "", "", false
	}

	rest := strings.TrimLeft(strings.TrimPrefix(trimmed, "//"), " \t")
	if !strings.HasPrefix(rest, "norapid") {
		return "", "", false
	}
	afterWord := rest[len("norapid"):]
	if afterWord != "" && afterWord[0] != ':' && !unicode.IsSpace(rune(afterWord[0])) {
		return "", "", false
	}

	if !strings.HasPrefix(afterWord, ":") {
		return "", "bare //norapid directive requires a colon and non-empty reason (e.g. //norapid: <reason>)", true
	}

	reason := strings.TrimSpace(afterWord[1:])
	if !hasAlphanumeric(reason) {
		return "", "//norapid directive requires a non-empty reason (e.g. //norapid: <reason>)", true
	}

	return reason, "", true
}

// validateNomutantComment checks whether text is a //nomutant directive and
// returns an error message when it is legacy/spaced, malformed, or lacks a
// non-empty reason.
func validateNomutantComment(text string) (string, bool) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "//") {
		return "", false
	}

	if !strings.HasPrefix(trimmed, "//nomutant:") {
		if isNomutantMention(trimmed) {
			return "malformed //nomutant directive: use //nomutant:<mutator> <reason> with no space after //", true
		}
		return "", false
	}

	typeList, reason := splitMutatorListAndReason(trimmed[len("//nomutant:"):])
	if !validMutatorList(typeList) {
		return "malformed //nomutant directive: expected valid mutator name(s) before reason (e.g. //nomutant:conditionals-negation <reason>)", true
	}
	if !hasAlphanumeric(reason) {
		return "//nomutant directive requires a non-empty reason (e.g. //nomutant:<mutator> <reason>)", true
	}

	return "", true
}

// isNomutantMention reports whether a // comment starts with an unprefixed or
// spaced "nomutant" directive token.
func isNomutantMention(trimmed string) bool {
	rest := strings.TrimLeft(strings.TrimPrefix(trimmed, "//"), " \t")
	if !strings.HasPrefix(rest, "nomutant") {
		return false
	}
	rest = rest[len("nomutant"):]
	return rest == "" || rest[0] == ':' || unicode.IsSpace(rune(rest[0]))
}

// splitMutatorListAndReason splits "a-b, c-d reason" into the comma-separated
// mutator type list and the trailing reason text, matching Gremlins's grammar.
func splitMutatorListAndReason(rest string) (string, string) {
	for i, r := range rest {
		if !unicode.IsSpace(r) {
			continue
		}
		after := strings.TrimLeftFunc(rest[i:], unicode.IsSpace)
		prevComma := strings.HasSuffix(strings.TrimRightFunc(rest[:i], unicode.IsSpace), ",")
		if prevComma || strings.HasPrefix(after, ",") {
			continue
		}
		return strings.TrimSpace(rest[:i]), strings.TrimSpace(after)
	}

	return strings.TrimSpace(rest), ""
}

// validMutatorList reports whether raw is a non-empty comma-separated list of
// valid lowercase Gremlins mutator identifiers.
func validMutatorList(raw string) bool {
	if raw == "" {
		return false
	}
	for part := range strings.SplitSeq(raw, ",") {
		name := strings.TrimSpace(part)
		if !mutatorTokenPattern.MatchString(name) {
			return false
		}
	}
	return true
}

// hasAlphanumeric reports whether s contains at least one Unicode letter or digit.
func hasAlphanumeric(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

// collectCodeLines scans src and marks each line that contains at least one
// non-comment, non-brace Go code token.
func collectCodeLines(filename string, src []byte) map[int]bool {
	lines := make(map[int]bool)
	fset := token.NewFileSet()
	tf := fset.AddFile(filename, fset.Base(), len(src))

	var s scanner.Scanner
	s.Init(tf, src, nil, 0)
	for pos, tok, lit := s.Scan(); tok != token.EOF; pos, tok, lit = s.Scan() {
		if isIgnoredCodeToken(tok, lit) {
			continue
		}
		lines[fset.Position(pos).Line] = true
	}

	return lines
}

// isIgnoredCodeToken reports whether a scanned token should not count as an
// executable code change by itself (synthetic semicolons and lone braces).
func isIgnoredCodeToken(tok token.Token, lit string) bool {
	if tok == token.LBRACE || tok == token.RBRACE {
		return true
	}
	return tok == token.SEMICOLON && lit == "\n"
}

// collectTokenLines marks every line where any non-comment AST node starts or ends.
func collectTokenLines(fset *token.FileSet, file *ast.File) map[int]bool {
	lines := make(map[int]bool)
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			return false
		}
		if _, isCG := n.(*ast.CommentGroup); isCG {
			return false
		}
		lines[fset.Position(n.Pos()).Line] = true
		lines[fset.Position(n.End()).Line] = true
		return true
	})
	return lines
}

// collectFuncDocComments maps every comment inside a function's doc comment
// group to its FuncDecl so //norapid: directives anywhere in a function doc
// comment resolve to that function.
func collectFuncDocComments(file *ast.File) map[*ast.Comment]*ast.FuncDecl {
	out := make(map[*ast.Comment]*ast.FuncDecl)
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Doc == nil || fn.Body == nil {
			continue
		}
		for _, c := range fn.Doc.List {
			out[c] = fn
		}
	}
	return out
}

// collectExecFuncs records every top-level function declaration and
// package-level function literal that contains executable statements, along
// with its executable code lines, so missing coverprofile instrumentation
// cannot silently pass as covered.
func collectExecFuncs(fset *token.FileSet, file *ast.File, codeLines map[int]bool) []execFuncRange {
	var funcs []execFuncRange
	ast.Inspect(file, func(n ast.Node) bool {
		body := funcBody(n)
		if body == nil {
			return true
		}
		execLines := collectBodyExecLines(fset, body, codeLines)
		if len(execLines) > 0 {
			funcs = append(funcs, execFuncRange{
				StartLine: fset.Position(n.Pos()).Line,
				EndLine:   fset.Position(n.End()).Line,
				ExecLines: execLines,
			})
		}
		return false
	})
	return funcs
}

// funcBody returns the body block of a function declaration or function
// literal, or nil for any other AST node or bodyless declaration.
func funcBody(n ast.Node) *ast.BlockStmt {
	switch fn := n.(type) {
	case *ast.FuncDecl:
		return fn.Body
	case *ast.FuncLit:
		return fn.Body
	default:
		return nil
	}
}

// collectBodyExecLines collects sorted code lines belonging to executable
// statements in body.
func collectBodyExecLines(fset *token.FileSet, body *ast.BlockStmt, codeLines map[int]bool) []int {
	lineSet := make(map[int]bool)
	for _, stmt := range body.List {
		if !isExecutableStmt(stmt) {
			continue
		}
		start := fset.Position(stmt.Pos()).Line
		end := fset.Position(stmt.End()).Line
		for offset := range end - start + 1 {
			line := start + offset
			if codeLines[line] {
				lineSet[line] = true
			}
		}
	}
	return sortedIntKeys(lineSet)
}

// isExecutableStmt reports whether stmt produces executable instructions that
// Go coverprofiles instrument (excluding empty statements and type/const decls).
func isExecutableStmt(stmt ast.Stmt) bool {
	if _, isEmpty := stmt.(*ast.EmptyStmt); isEmpty {
		return false
	}
	declStmt, isDecl := stmt.(*ast.DeclStmt)
	if !isDecl {
		return true
	}
	gen, ok := declStmt.Decl.(*ast.GenDecl)
	return ok && gen.Tok == token.VAR
}

// collectDirectiveLines marks own-line (no code tokens on the same line)
// //norapid or //nomutant comments so stacked directives attach to the same
// target declaration or statement without skipping code lines that carry inline
// directives.
func collectDirectiveLines(fset *token.FileSet, file *ast.File, tokenLines map[int]bool) map[int]bool {
	lines := make(map[int]bool)
	for _, cg := range file.Comments {
		for _, c := range cg.List {
			line := fset.Position(c.Pos()).Line
			if !tokenLines[line] && isDirectiveComment(c.Text) {
				lines[line] = true
			}
		}
	}
	return lines
}

// isDirectiveComment reports whether text is a //norapid or //nomutant directive.
func isDirectiveComment(text string) bool {
	_, _, isNorapid := validateNorapidComment(text)
	_, isNomutant := validateNomutantComment(text)
	return isNorapid || isNomutant
}

// nextNonDirectiveLine advances past consecutive own-line directive comments
// to find the line on which the annotated declaration or statement begins.
func nextNonDirectiveLine(line int, directiveLines map[int]bool) int {
	next := line + 1
	for directiveLines[next] {
		next++
	}
	return next
}

// targetNodeForOwnLineNorapid returns the outermost function declaration or
// statement starting at line (ast.Inspect visits outer nodes before children).
func targetNodeForOwnLineNorapid(fset *token.FileSet, file *ast.File, line int) (ast.Node, bool) {
	var best ast.Node

	ast.Inspect(file, func(n ast.Node) bool {
		if best != nil {
			return false
		}
		if isNorapidTargetNode(n) && fset.Position(n.Pos()).Line == line {
			best = n
			return false
		}
		return true
	})

	return best, best != nil
}

// isNorapidTargetNode reports whether n is a function declaration or executable
// statement that an own-line //norapid directive may annotate.
func isNorapidTargetNode(n ast.Node) bool {
	switch n.(type) {
	case *ast.FuncDecl, ast.Stmt:
		return true
	default:
		return false
	}
}

// funcOpeningOnLine returns the function declaration or function literal whose
// opening brace sits on line.
func funcOpeningOnLine(fset *token.FileSet, file *ast.File, line int) (ast.Node, bool) {
	var found ast.Node
	ast.Inspect(file, func(n ast.Node) bool {
		if found != nil {
			return false
		}
		lbrace, ok := funcBodyLbrace(n)
		if ok && fset.Position(lbrace).Line == line {
			found = n
			return false
		}
		return true
	})
	return found, found != nil
}

// funcBodyLbrace returns the opening brace position of a function declaration
// or function literal that has a body.
func funcBodyLbrace(n ast.Node) (token.Pos, bool) {
	if body := funcBody(n); body != nil {
		return body.Lbrace, true
	}
	return token.NoPos, false
}

// outermostStmtEndingOnLine returns the outermost non-block statement or spec
// ending on line, matching Gremlins's inline suppression scope.
func outermostStmtEndingOnLine(fset *token.FileSet, file *ast.File, line int) (ast.Node, bool) {
	var best ast.Node
	ast.Inspect(file, func(n ast.Node) bool {
		if best != nil {
			return false
		}
		switch n.(type) {
		case nil, *ast.CommentGroup:
			return false
		case *ast.BlockStmt, *ast.CaseClause, *ast.CommClause:
			return true
		case ast.Stmt, ast.Spec:
			if fset.Position(n.End()).Line == line {
				best = n
				return false
			}
		}
		return true
	})
	return best, best != nil
}

// collectFuncNames maps every line inside a top-level function or method to a
// readable function label for diagnostics.
func collectFuncNames(fset *token.FileSet, file *ast.File) map[int]string {
	names := make(map[int]string)
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		label := formatFuncLabel(fn)
		start := fset.Position(fn.Pos()).Line
		end := fset.Position(fn.End()).Line
		for offset := range end - start + 1 {
			names[start+offset] = label
		}
	}
	return names
}

// formatFuncLabel returns "func Name" or "func (Recv).Name" for fn.
func formatFuncLabel(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return "func " + fn.Name.Name
	}
	return fmt.Sprintf("func (%s).%s", exprTypeName(fn.Recv.List[0].Type), fn.Name.Name)
}

// exprTypeName extracts the base type identifier from a method receiver expression.
func exprTypeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return "*" + exprTypeName(t.X)
	case *ast.Ident:
		return t.Name
	case *ast.IndexExpr:
		return exprTypeName(t.X)
	case *ast.IndexListExpr:
		return exprTypeName(t.X)
	default:
		return "?"
	}
}

// auditTestFileRapidNames flags top-level Test* functions in *_test.go files
// that call rapid.Check or rapid.MakeCheck without using the TestRapid prefix.
func auditTestFileRapidNames(relPath string, src []byte) ([]directiveIssue, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, relPath, src, 0)
	if err != nil {
		return nil, fmt.Errorf("parse test file %s: %w", relPath, err)
	}

	rapidNames := rapidImportNames(file)
	if len(rapidNames) == 0 {
		return nil, nil
	}

	var issues []directiveIssue
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Body == nil {
			continue
		}
		if !isUnregisteredTestName(fn.Name.Name) {
			continue
		}
		if callsRapidCheck(fn, rapidNames) {
			issues = append(issues, directiveIssue{
				File:    relPath,
				Line:    fset.Position(fn.Pos()).Line,
				Message: fmt.Sprintf("unregistered Rapid property test %s: rename to TestRapid... so rapid and rapid:diff execute it", fn.Name.Name),
			})
		}
	}

	return issues, nil
}

// rapidImportNames collects local identifiers bound to pgregory.net/rapid.
func rapidImportNames(file *ast.File) map[string]bool {
	names := make(map[string]bool)
	for _, imp := range file.Imports {
		if imp.Path.Value != `"pgregory.net/rapid"` {
			continue
		}
		if imp.Name != nil {
			if imp.Name.Name != "_" {
				names[imp.Name.Name] = true
			}
			continue
		}
		names["rapid"] = true
	}
	return names
}

// isUnregisteredTestName reports whether name is a Go Test* entry point that
// does not match ^TestRapid (excluding TestMain).
func isUnregisteredTestName(name string) bool {
	if !strings.HasPrefix(name, "Test") || name == "TestMain" {
		return false
	}
	return !strings.HasPrefix(name, "TestRapid")
}

// rapidCallScanner walks a test function AST while tracking lexical bindings
// so calls through local variables or parameters that shadow a Rapid import
// are not mistaken for rapid.Check or rapid.MakeCheck.
type rapidCallScanner struct {
	rapidNames map[string]bool
}

// callsRapidCheck reports whether fn directly invokes rapid.Check or
// rapid.MakeCheck through any unshadowed identifier in rapidNames.
func callsRapidCheck(fn *ast.FuncDecl, rapidNames map[string]bool) bool {
	s := rapidCallScanner{rapidNames: rapidNames}
	scope := make(map[string]bool)
	bindFuncType(fn.Type, scope)
	return s.scanBlock(fn.Body.List, scope)
}

// bindFuncType records parameter and named result identifiers of ft in scope.
func bindFuncType(ft *ast.FuncType, scope map[string]bool) {
	bindFieldList(ft.Params, scope)
	bindFieldList(ft.Results, scope)
}

// bindFieldList records every named field identifier of fl in scope.
func bindFieldList(fl *ast.FieldList, scope map[string]bool) {
	if fl == nil {
		return
	}
	for _, field := range fl.List {
		bindIdents(field.Names, scope)
	}
}

// bindIdents marks every identifier name in idents as shadowed in scope.
func bindIdents(idents []*ast.Ident, scope map[string]bool) {
	for _, id := range idents {
		scope[id.Name] = true
	}
}

// bindExprIdents marks identifier expressions in exprs as shadowed in scope.
func bindExprIdents(exprs []ast.Expr, scope map[string]bool) {
	for _, expr := range exprs {
		if ident, ok := expr.(*ast.Ident); ok {
			scope[ident.Name] = true
		}
	}
}

// scanBlock scans stmts sequentially in a cloned child scope of outer.
func (s rapidCallScanner) scanBlock(stmts []ast.Stmt, outer map[string]bool) bool {
	scope := maps.Clone(outer)
	for _, stmt := range stmts {
		if s.scanStmt(stmt, scope) {
			return true
		}
	}
	return false
}

// scanStmt inspects stmt under scope, updating scope for block-local bindings
// after scanning any right-hand-side expressions.
func (s rapidCallScanner) scanStmt(stmt ast.Stmt, scope map[string]bool) bool {
	if stmt == nil {
		return false
	}
	switch st := stmt.(type) {
	case *ast.BlockStmt:
		return s.scanBlock(st.List, scope)
	case *ast.AssignStmt:
		return s.scanAssignStmt(st, scope)
	case *ast.DeclStmt:
		return s.scanDeclStmt(st, scope)
	case *ast.LabeledStmt:
		return s.scanStmt(st.Stmt, scope)
	case *ast.SelectStmt:
		return s.scanBlock(st.Body.List, scope)
	case *ast.CaseClause:
		return s.scanCaseClause(st, scope)
	case *ast.CommClause:
		return s.scanCommClause(st, scope)
	default:
		return s.scanControlStmt(st, scope)
	}
}

// scanControlStmt inspects control-flow statements that open their own
// implicit lexical block, falling back to expression scanning otherwise.
func (s rapidCallScanner) scanControlStmt(stmt ast.Stmt, outer map[string]bool) bool {
	switch st := stmt.(type) {
	case *ast.IfStmt:
		return s.scanScopedNodes(outer, st.Init, st.Cond, st.Body, st.Else)
	case *ast.ForStmt:
		return s.scanScopedNodes(outer, st.Init, st.Cond, st.Post, st.Body)
	case *ast.SwitchStmt:
		return s.scanScopedNodes(outer, st.Init, st.Tag, st.Body)
	case *ast.TypeSwitchStmt:
		return s.scanScopedNodes(outer, st.Init, st.Assign, st.Body)
	case *ast.RangeStmt:
		return s.scanRangeStmt(st, outer)
	default:
		return s.scanExpr(stmt, outer)
	}
}

// scanScopedNodes scans nodes in order inside a cloned child scope of outer.
func (s rapidCallScanner) scanScopedNodes(outer map[string]bool, nodes ...ast.Node) bool {
	scope := maps.Clone(outer)
	for _, n := range nodes {
		if n == nil {
			continue
		}
		if stmt, ok := n.(ast.Stmt); ok {
			if s.scanStmt(stmt, scope) {
				return true
			}
			continue
		}
		if s.scanExpr(n, scope) {
			return true
		}
	}
	return false
}

// scanAssignStmt scans assignment right-hand sides before binding LHS names
// for short variable declarations (:=), or scans both sides for assignments.
func (s rapidCallScanner) scanAssignStmt(st *ast.AssignStmt, scope map[string]bool) bool {
	if s.scanExprs(st.Rhs, scope) {
		return true
	}
	if st.Tok == token.DEFINE {
		bindExprIdents(st.Lhs, scope)
		return false
	}
	return s.scanExprs(st.Lhs, scope)
}

// scanDeclStmt scans local var/const initializers before binding declared names.
func (s rapidCallScanner) scanDeclStmt(st *ast.DeclStmt, scope map[string]bool) bool {
	if decl, ok := st.Decl.(*ast.GenDecl); ok {
		for _, spec := range decl.Specs {
			if s.scanDeclSpec(spec, scope) {
				return true
			}
		}
	}
	return false
}

// scanDeclSpec scans one local value or type spec, binding names after values.
func (s rapidCallScanner) scanDeclSpec(spec ast.Spec, scope map[string]bool) bool {
	switch sp := spec.(type) {
	case *ast.ValueSpec:
		if s.scanExprs(sp.Values, scope) {
			return true
		}
		bindIdents(sp.Names, scope)
	case *ast.TypeSpec:
		bindIdents([]*ast.Ident{sp.Name}, scope)
	}
	return false
}

// scanRangeStmt scans a for-range statement in its own child scope.
func (s rapidCallScanner) scanRangeStmt(st *ast.RangeStmt, outer map[string]bool) bool {
	scope := maps.Clone(outer)
	if s.scanExpr(st.X, scope) {
		return true
	}
	if st.Tok == token.DEFINE {
		bindExprIdents([]ast.Expr{st.Key, st.Value}, scope)
	} else if s.scanExprs([]ast.Expr{st.Key, st.Value}, scope) {
		return true
	}
	return s.scanBlock(st.Body.List, scope)
}

// scanCaseClause scans a switch case header and body in a child scope.
func (s rapidCallScanner) scanCaseClause(st *ast.CaseClause, outer map[string]bool) bool {
	scope := maps.Clone(outer)
	return s.scanExprs(st.List, scope) || s.scanBlock(st.Body, scope)
}

// scanCommClause scans a select communication clause and body in a child scope.
func (s rapidCallScanner) scanCommClause(st *ast.CommClause, outer map[string]bool) bool {
	scope := maps.Clone(outer)
	return s.scanStmt(st.Comm, scope) || s.scanBlock(st.Body, scope)
}

// scanExprs scans each expression in exprs under scope.
func (s rapidCallScanner) scanExprs(exprs []ast.Expr, scope map[string]bool) bool {
	for _, expr := range exprs {
		if s.scanExpr(expr, scope) {
			return true
		}
	}
	return false
}

// scanExpr walks root under scope, descending into nested function literals
// with their own child scopes so parameter shadowing is respected.
func (s rapidCallScanner) scanExpr(root ast.Node, scope map[string]bool) bool {
	if root == nil {
		return false
	}
	found := false
	ast.Inspect(root, func(n ast.Node) bool {
		if found {
			return false
		}
		if fl, ok := n.(*ast.FuncLit); ok {
			found = s.scanFuncLit(fl, scope)
			return false
		}
		if call, ok := n.(*ast.CallExpr); ok && isRapidCheckCall(call.Fun, s.rapidNames, scope) {
			found = true
			return false
		}
		return true
	})
	return found
}

// scanFuncLit scans a function literal body inside a cloned scope containing
// its parameter and named-result bindings.
func (s rapidCallScanner) scanFuncLit(fl *ast.FuncLit, outer map[string]bool) bool {
	fnScope := maps.Clone(outer)
	bindFuncType(fl.Type, fnScope)
	return s.scanBlock(fl.Body.List, fnScope)
}

// isRapidCheckCall reports whether fun is an unshadowed <rapid>.Check or
// <rapid>.MakeCheck call (including dot-imported and parenthesized forms).
func isRapidCheckCall(fun ast.Expr, rapidNames, shadowed map[string]bool) bool {
	switch expr := ast.Unparen(fun).(type) {
	case *ast.SelectorExpr:
		ident, ok := ast.Unparen(expr.X).(*ast.Ident)
		if !ok || shadowed[ident.Name] || !rapidNames[ident.Name] {
			return false
		}
		return expr.Sel.Name == "Check" || expr.Sel.Name == "MakeCheck"
	case *ast.Ident:
		return !shadowed[expr.Name] && rapidNames["."] && (expr.Name == "Check" || expr.Name == "MakeCheck")
	default:
		return false
	}
}

// auditWorkspaceDirectives validates //norapid and //nomutant directives in all
// non-excluded production Go files and TestRapid naming in all *_test.go files.
func auditWorkspaceDirectives(rootDir string, excludePatterns []*regexp.Regexp) ([]directiveIssue, error) {
	var issues []directiveIssue

	err := filepath.WalkDir(rootDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if shouldSkipDir(path, rootDir, d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		return auditWalkedGoFile(rootDir, path, excludePatterns, &issues)
	})
	if err != nil {
		return nil, err
	}

	sortDirectiveIssues(issues)
	return issues, nil
}

// sortDirectiveIssues orders issues by file, line, and message.
func sortDirectiveIssues(issues []directiveIssue) {
	slices.SortFunc(issues, func(a, b directiveIssue) int {
		return cmp.Or(
			cmp.Compare(a.File, b.File),
			cmp.Compare(a.Line, b.Line),
			cmp.Compare(a.Message, b.Message),
		)
	})
}

// shouldSkipDir reports whether a directory should be pruned during workspace walks.
func shouldSkipDir(path, rootDir, name string) bool {
	if path == rootDir {
		return false
	}
	return name == ".git" || name == "vendor" || name == "dist" || name == "testdata"
}

// auditWalkedGoFile inspects one .go file encountered while walking rootDir.
func auditWalkedGoFile(rootDir, path string, excludePatterns []*regexp.Regexp, issues *[]directiveIssue) error {
	if !strings.HasSuffix(path, ".go") {
		return nil
	}

	rel, err := filepath.Rel(rootDir, path)
	if err != nil { //nomutant:conditionals-negation WalkDir paths share rootDir so filepath.Rel cannot fail
		return err //norapid: WalkDir paths share rootDir so filepath.Rel cannot fail
	}
	rel = filepath.ToSlash(rel)
	if isExcludedPath(rel, excludePatterns) {
		return nil
	}

	src, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", rel, err)
	}

	if strings.HasSuffix(rel, "_test.go") {
		testIssues, err := auditTestFileRapidNames(rel, src)
		if err != nil {
			return err
		}
		*issues = append(*issues, testIssues...)
		return nil
	}

	analysis, err := analyzeProdFile(rel, src)
	if err != nil {
		return err
	}
	*issues = append(*issues, analysis.Issues...)
	return nil
}
