package stmtlint

import (
	"cmp"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/edge"
	"golang.org/x/tools/go/ast/inspector"
)

// A driver applies each suggested fix as an independent change and merges them; it makes no
// promise that fixes which each compile alone still compile together. Two fixes that each
// put `err := ...` in front of their statement in one block are each right and together
// redeclare err. So the planner walks each file in source order and records the variables
// the fixes before a statement declare. A fix that needs one of them assigns it instead,
// and joins the fix that declares it: the group's combined fix is attached to every one of
// its diagnostics, so applying any of them, or all of them, applies the group once (both
// golangci-lint and the x/tools drivers coalesce identical edits).

// plan is the planner's result: each rule's diagnostics, with their fixes attached.
type plan struct {
	diagnostics [ruleCount][]analysis.Diagnostic
}

func planPackage(pass *analysis.Pass, rules Rules) *plan {
	insp := pass.ResultOf[inspect.Analyzer].(*inspector.Inspector)
	idx := newIndex(pass.TypesInfo, pass.Files)
	planned := &plan{}
	for fileCur, src := range files(pass, insp) {
		file := fileCur.Node().(*ast.File)
		testFile := isTestFile(pass.Fset, file.Pos())
		fp := &filePlanner{
			info:       pass.TypesInfo,
			pkg:        pass.Pkg,
			fset:       pass.Fset,
			testFile:   testFile,
			fileScope:  pass.TypesInfo.Scopes[file],
			rules:      rules,
			src:        src,
			index:      idx,
			declared:   make(map[*types.Scope]map[string][]*plannedVar),
			later:      make(map[*ast.AssignStmt]*laterDecl),
			gotos:      make(map[*ast.BlockStmt][]gotoJump),
			splitLines: make(map[int]bool),
			renamed:    make(map[types.Object]bool),
			undeclared: make(map[*types.Var]bool),
		}
		fp.walk(fileCur)
		fp.report(planned)
	}
	return planned
}

// filePlanner plans one file's fixes.
type filePlanner struct {
	info *types.Info
	pkg  *types.Package
	fset *token.FileSet
	// testFile is true for a _test.go file, which only the package's test variant holds.
	testFile bool
	// fileScope holds the file's imports, to spell the types of new declarations.
	fileScope *types.Scope
	rules     Rules
	src       *source
	index     *index
	// declared holds the variables planned fixes declare, by scope and name, in source order.
	declared map[*types.Scope]map[string][]*plannedVar
	// later holds the short variable declarations, later in a block, whose variable a
	// planned one becomes.
	later map[*ast.AssignStmt]*laterDecl
	// gotos caches each function body's goto jumps.
	gotos map[*ast.BlockStmt][]gotoJump
	moved movedSpans
	// renamedUses are the uses committed renames edit: no later fix may move text holding one.
	// splitLines are the source lines whose one-line block a committed fix splits.
	splitLines map[int]bool
	// renamed are the variables committed fixes declare under fresh names.
	renamed     map[types.Object]bool
	renamedUses positions
	// undeclared are the init clause variables whose declaration committed fixes remove: the
	// clause assigns an existing variable instead, or declares a fresh name.
	undeclared map[*types.Var]bool
	findings   []*finding
}

// walk plans every statement a rule applies to, outer statements before the statements
// inside them and earlier statements before later ones, so each sees the plans before it.
func (fp *filePlanner) walk(fileCur inspector.Cursor) {
	statements := fileCur.Preorder((*ast.IfStmt)(nil), (*ast.SwitchStmt)(nil), (*ast.TypeSwitchStmt)(nil), (*ast.ReturnStmt)(nil))
	for cur := range statements {
		_, isReturn := cur.Node().(*ast.ReturnStmt)
		if isReturn {
			fp.planReturn(cur)
			fp.planReturnVar(cur)
			continue
		}
		fp.planBranch(cur)
	}
}

// finding is one diagnostic and either the plan whose group fix it carries or why it has
// none.
type finding struct {
	which    rule
	diag     analysis.Diagnostic
	stmt     *stmtPlan
	declined string
}

func (fp *filePlanner) addFinding(which rule, n ast.Node, message string) *finding {
	diag := analysis.Diagnostic{Pos: n.Pos(), End: n.End(), Message: message}
	f := &finding{which: which, diag: diag}
	fp.findings = append(fp.findings, f)
	return f
}

// decline gives every finding without a reason yet this one.
func decline(findings []*finding, reason string) {
	for _, f := range findings {
		if f.declined == "" {
			f.declined = reason
		}
	}
}

// attach gives the plan to every finding that wasn't declined.
func attach(findings []*finding, sp *stmtPlan) {
	for _, f := range findings {
		if f.declined == "" {
			f.stmt = sp
		}
	}
}

// site is where a statement's fix puts its lines: in front of the statement, or of the
// label on it, in a statement list.
type site struct {
	anchor  inspector.Cursor
	stmt    ast.Node
	pos     token.Pos
	scope   *types.Scope
	fn      function
	listEnd token.Pos
	// elseIf is set for an else-if, whose fix opens an else block around it to hold the
	// lines. scope is then the enclosing if's, which the new block's would sit in.
	elseIf bool
}

func (fp *filePlanner) siteOf(cur inspector.Cursor) (site, string) {
	var none site
	stmt := cur.Node()
	stmtPos := stmt.Pos()
	if fp.moved.contains(stmtPos) {
		return none, declinedMoved
	}
	anchor := cur
	parentKind := cur.ParentEdgeKind()
	if parentKind == edge.LabeledStmt_Stmt {
		anchor = cur.Parent()
	}
	elseIf := anchor.ParentEdgeKind() == edge.IfStmt_Else
	if !inList(anchor) && !elseIf {
		return none, declinedPlacement
	}
	fn, ok := enclosingFunction(fp.info, cur)
	if !ok {
		return none, declinedNoScope
	}
	scope := listScope(fp.info, anchor)
	if scope == nil {
		return none, declinedNoScope
	}
	anchorPos := anchor.Node().Pos()
	list := anchor.Parent().Node()
	if fp.jumpedOver(fn, list, anchorPos) {
		return none, declinedGoto
	}
	listEnd := list.End()
	found := site{anchor: anchor, stmt: stmt, pos: anchorPos, scope: scope, fn: fn, listEnd: listEnd, elseIf: elseIf}
	return found, ""
}

// jumpedOver reports whether a declaration placed at pos in list would sit between a goto
// and its label: the spec forbids a goto that brings a variable into scope. Only a forward
// goto to a label of list itself, at or after pos, can: a goto can't enter a nested block,
// and a backward one takes variables out of scope.
func (fp *filePlanner) jumpedOver(fn function, list ast.Node, pos token.Pos) bool {
	jumps, seen := fp.gotos[fn.body]
	if !seen {
		jumps = gotoJumps(fp.info, fn)
		fp.gotos[fn.body] = jumps
	}
	for _, jump := range jumps {
		crosses := jump.list == list && jump.from < pos && pos <= jump.label
		if crosses {
			return true
		}
	}
	return false
}

// plannedVar is a variable a planned fix declares in front of its statement.
type plannedVar struct {
	name  string
	typ   types.Type
	scope *types.Scope
	// pos is where the declaration goes: the start of the statement it precedes.
	pos token.Pos
	// fn is the body of the function that declares it.
	fn    *ast.BlockStmt
	owner *stmtPlan
	// lastRead is the last position where a statement of the group reads the variable.
	// Later in the block nothing else reads it, so a later statement may assign it.
	lastRead token.Pos
	// observable prevents reuse when a closure or an alias retains the variable.
	observable bool
	// source is the text of the expression whose value the variable holds, or "" when it
	// holds anything else, such as an err several statements assign.
	source string
	// inner is the variable of the init clause the fix moves, which the source still
	// resolves the name to, or nil for a fresh variable.
	inner *types.Var
}

// reusableAt reports whether a statement at pos in the function with body fn can assign pv
// a value of type t instead of declaring a variable of its own.
func (pv *plannedVar) reusableAt(fn *ast.BlockStmt, t types.Type, pos token.Pos) bool {
	sameFunction := pv.fn == fn
	identical := types.Identical(pv.typ, t)
	reusable := sameFunction && identical && !pv.observable && pv.lastRead < pos
	return reusable
}

func (fp *filePlanner) declare(pv *plannedVar) {
	byName := fp.declared[pv.scope]
	if byName == nil {
		byName = make(map[string][]*plannedVar)
		fp.declared[pv.scope] = byName
	}
	byName[pv.name] = append(byName[pv.name], pv)
}

// plannedAt returns the planned variable named name that scope holds at pos, or nil.
func (fp *filePlanner) plannedAt(scope *types.Scope, name string, pos token.Pos) *plannedVar {
	vars := fp.declared[scope][name]
	for i := len(vars) - 1; i >= 0; i-- {
		pv := vars[i]
		if pv.pos < pos {
			return pv
		}
	}
	return nil
}

// plannedIn reports whether a planned fix declares name anywhere in scope.
func (fp *filePlanner) plannedIn(scope *types.Scope, name string) bool {
	vars := fp.declared[scope][name]
	planned := len(vars) > 0
	return planned
}

// binding is what a name refers to once the planned fixes before a position are applied:
// a declaration in the source, or a planned variable.
type binding struct {
	obj     types.Object
	planned *plannedVar
}

func (b binding) none() bool {
	unbound := b.obj == nil && b.planned == nil
	return unbound
}

// lookupIn returns what scope itself declares under name, once the planned renames are in:
// a variable a fix renames no longer goes by name.
func (fp *filePlanner) lookupIn(scope *types.Scope, name string) types.Object {
	obj := scope.Lookup(name)
	if fp.renamed[obj] {
		return nil
	}
	return obj
}

// lookupParent is scope.LookupParent once the planned renames are in: past a variable a
// fix renames, name refers to the next declaration out. Past a declaration only the test
// variant sees, too (passedOver).
func (fp *filePlanner) lookupParent(scope *types.Scope, name string, pos token.Pos) (*types.Scope, types.Object) {
	found, obj := scope.LookupParent(name, pos)
	for obj != nil && fp.passedOver(obj) {
		outer := found.Parent()
		if outer == nil {
			return nil, nil
		}
		found, obj = outer.LookupParent(name, pos)
	}
	return found, obj
}

// strandsDirective reports whether the fix would move code away from a lint directive
// that covers it. A directive trailing a line suppresses what is reported on that line, and
// one on its own line suppresses the statement that follows; the fix spreads that code
// over several lines, and only the finding's own linter knows which one it lands on. That
// is a directive after a moved span on the line it ends, anywhere on a one-line block the
// fix splits, or on its own line right above a statement the fix puts several statements
// in front of. A single statement in front starts where the statement did, so a directive
// above goes on covering the code it was written for.
func (fp *filePlanner) strandsDirective(s site, d *draft, splits bool) bool {
	for _, moved := range d.spans {
		trails := fp.src.directiveFrom(moved.end)
		if trails {
			return true
		}
	}
	if splits {
		line := fp.src.tokens.Line(s.pos)
		lineStart := fp.src.tokens.LineStart(line)
		onLine := fp.src.directiveFrom(lineStart)
		return onLine
	}
	inFront := len(d.spans)
	if s.elseIf || inFront == 1 {
		return false
	}
	anchor := s.anchor.Node()
	above := fp.src.directiveAbove(anchor.Pos())
	return above
}

// carryComment returns the lines to put in front of the statement and the edits that move
// the comment trailing the statement's line onto the last of them, when the comment goes
// with the code the fix moves there. The fix must move one span, ending on the comment's
// line. A header's comment goes when the moved code does work and the condition or tag the
// header keeps does none: it then describes that work, as `// 0: the default TTL` after
// `if err := users.Set(ctx, k, v, 0); err != nil {` does. It stays beside work the header
// keeps, as `// echo` after `if s := c.MustStream(); !s.Send(conn, data) {` does, and beside
// a branch on a value the init only reads, as `// max across cores` after
// `if v := counters[k]; v > peak {` does. A return's comment goes unless the return keeps
// work or a sentinel the comment may be about.
func (fp *filePlanner) carryComment(s site, d *draft) ([]string, []analysis.TextEdit) {
	if len(d.spans) != 1 || len(d.lines) == 0 {
		return d.lines, nil
	}
	moved := d.spans[0]
	var lineEnd token.Pos
	var goes bool
	switch stmt := s.stmt.(type) {
	case *ast.IfStmt:
		lineEnd = stmt.Body.Lbrace + 1
		movedWork := workWithin(fp.info, stmt, moved)
		keptWork := workOutside(fp.info, stmt.Cond, moved)
		goes = movedWork && !keptWork
	case *ast.SwitchStmt:
		lineEnd = stmt.Body.Lbrace + 1
		movedWork := workWithin(fp.info, stmt, moved)
		keptWork := stmt.Tag != nil && workOutside(fp.info, stmt.Tag, moved)
		goes = movedWork && !keptWork
	case *ast.ReturnStmt:
		lineEnd = stmt.End()
		goes = !keepsOwn(fp.info, stmt.Results, moved)
	default:
		return d.lines, nil
	}
	movedLine := fp.src.tokens.Line(moved.end)
	endLine := fp.src.tokens.Line(lineEnd)
	if !goes || movedLine != endLine {
		return d.lines, nil
	}
	comment := fp.src.trailingComment(lineEnd)
	if comment == nil {
		return d.lines, nil
	}
	lines := slices.Clone(d.lines)
	last := len(lines) - 1
	lines[last] += " " + comment.Text
	removal := analysis.TextEdit{Pos: lineEnd, End: comment.End()}
	edits := []analysis.TextEdit{removal}
	return lines, edits
}

// workWithin reports whether n does work inside moved.
func workWithin(info *types.Info, n ast.Node, moved span) bool {
	found := false
	ast.Inspect(n, func(node ast.Node) bool {
		if found || node == nil {
			return false
		}
		apart := node.End() <= moved.start || moved.end <= node.Pos()
		if apart {
			return false
		}
		inside := moved.start <= node.Pos() && node.End() <= moved.end
		if inside && doesWork(info, node) {
			found = true
			return false
		}
		return true
	})
	return found
}

// workOutside reports whether e does work outside moved.
func workOutside(info *types.Info, e ast.Expr, moved span) bool {
	found := false
	ast.Inspect(e, func(node ast.Node) bool {
		if found || node == nil {
			return false
		}
		inside := moved.start <= node.Pos() && node.End() <= moved.end
		if inside {
			return false
		}
		if doesWork(info, node) {
			found = true
			return false
		}
		return true
	})
	return found
}

// doesWork reports whether n is work a comment beside it may describe: a call that runs a
// function, a receive, or a builtin such as recover or append. A conversion, a read and a
// builtin such as len only compute a value.
func doesWork(info *types.Info, n ast.Node) bool {
	switch op := n.(type) {
	case *ast.UnaryExpr:
		receive := op.Op == token.ARROW
		return receive
	case *ast.CallExpr:
		if callsFunction(info, op) {
			return true
		}
		builtin := calledBuiltin(info, op)
		works := builtin != "" && !computesValue(builtin)
		return works
	}
	return false
}

// computesValue reports whether a builtin only computes a value from its operands.
func computesValue(builtin string) bool {
	switch builtin {
	case "len", "cap", "min", "max", "complex", "real", "imag":
		return true
	}
	return false
}

// keepsOwn reports whether a return keeps, outside moved, something of its own a comment
// beside it may describe: work, or a package-level variable or constant such as a sentinel
// error, the value that gives the return its meaning. A local variable or a field only
// passes a value through.
func keepsOwn(info *types.Info, results []ast.Expr, moved span) bool {
	for _, result := range results {
		inside := moved.start <= result.Pos() && result.End() <= moved.end
		if inside {
			continue
		}
		works := workOutside(info, result, moved)
		if works {
			return true
		}
		var name *ast.Ident
		switch operand := ast.Unparen(result).(type) {
		case *ast.Ident:
			name = operand
		case *ast.SelectorExpr:
			name = operand.Sel
		default:
			continue
		}
		obj := info.Uses[name]
		if obj == nil {
			continue
		}
		// The universe's nil, true and false belong to no package.
		pkg := obj.Pkg()
		if pkg == nil {
			continue
		}
		packageLevel := obj.Parent() == pkg.Scope()
		if packageLevel {
			return true
		}
	}
	return false
}

// passedOver reports whether a name that refers to obj resolves past it: obj is a variable
// a planned fix renames, or, in a file other than a test, a package-level declaration of a
// test file. A driver analyses such a file twice, in the package and in its test variant,
// and merges the two plans' edits; only the variant sees the test file's declarations, so
// heeding them would make the plans differ, and the merge would hold both.
func (fp *filePlanner) passedOver(obj types.Object) bool {
	renamed := fp.renamed[obj]
	if renamed {
		return true
	}
	if fp.testFile {
		return false
	}
	parent := obj.Parent()
	packageScope := fp.pkg.Scope()
	if parent != packageScope {
		return false
	}
	objPos := obj.Pos()
	testOnly := isTestFile(fp.fset, objPos)
	return testOnly
}

// isTestFile reports whether pos lies in a _test.go file.
func isTestFile(fset *token.FileSet, pos token.Pos) bool {
	file := fset.File(pos)
	if file == nil {
		return false
	}
	name := file.Name()
	test := strings.HasSuffix(name, "_test.go")
	return test
}

func (fp *filePlanner) resolve(name string, scope *types.Scope, pos token.Pos) binding {
	srcScope, obj := fp.lookupParent(scope, name, pos)
	for sc := scope; sc != nil; sc = sc.Parent() {
		pv := fp.plannedAt(sc, name, pos)
		if sc != srcScope {
			if pv != nil {
				found := binding{planned: pv}
				return found
			}
			continue
		}
		// A planned variable and a declaration in one scope: the later is in effect. The
		// declaration is one a planned variable runs ahead of, and then becomes.
		objPos := obj.Pos()
		if pv != nil && pv.pos > objPos {
			found := binding{planned: pv}
			return found
		}
		found := binding{obj: obj}
		return found
	}
	var none binding
	return none
}

// deadFrom reports whether a statement at s can overwrite v, declared in an enclosing
// block, without changing what anything reads: v is a local of the same function that no
// closure holds and that isn't a named result, nothing refers to it from the statement on,
// and no loop around the statement that v outlives refers to it. Nor may assigning it draw
// a report the code doesn't get now (assignReported). For a return, returned is the operand
// whose value v takes (see bindingFor): what it reads doesn't count, and no loop does, since
// the return leaves them all.
func (fp *filePlanner) deadFrom(v *types.Var, s site, cur inspector.Cursor, returned ast.Expr) bool {
	local := s.fn.declares(v) && !s.fn.isResult(v) && !fp.index.observable(v)
	if !local || fp.assignReported(v, s) {
		return false
	}
	if returned != nil {
		usedBefore := fp.index.usedWithin(v, s.pos, returned.Pos())
		usedAfter := fp.index.usedFrom(v, returned.End())
		dead := !usedBefore && !usedAfter
		return dead
	}
	if fp.index.usedFrom(v, s.pos) {
		return false
	}
	declared := v.Pos()
	loops := cur.Enclosing((*ast.ForStmt)(nil), (*ast.RangeStmt)(nil), (*ast.FuncLit)(nil), (*ast.FuncDecl)(nil))
	for loopCur := range loops {
		loop := loopCur.Node()
		switch loop.(type) {
		case *ast.FuncLit, *ast.FuncDecl:
			return true
		}
		loopStart := loop.Pos()
		if loopStart < declared {
			return true
		}
		loopEnd := loop.End()
		if fp.index.usedWithin(v, loopStart, loopEnd) {
			return false
		}
	}
	return true
}

// usedInStatement reports whether something in the statement at s refers to v, other than
// returned, the return operand the fix names (see bindingFor).
func (fp *filePlanner) usedInStatement(v *types.Var, s site, returned ast.Expr) bool {
	stmtPos := s.stmt.Pos()
	stmtEnd := s.stmt.End()
	if returned == nil {
		used := fp.index.usedWithin(v, stmtPos, stmtEnd)
		return used
	}
	usedBefore := fp.index.usedWithin(v, stmtPos, returned.Pos())
	usedAfter := fp.index.usedWithin(v, returned.End(), stmtEnd)
	used := usedBefore || usedAfter
	return used
}

// returnedOperand is expr when the statement at s is a return, whose operands expr is one
// of, and nil otherwise.
func returnedOperand(s site, expr ast.Expr) ast.Expr {
	_, isReturn := s.stmt.(*ast.ReturnStmt)
	if !isReturn {
		return nil
	}
	return expr
}

// assignReported reports whether a statement at s that assigns v, declared before it, would
// draw a report the code doesn't get now. vet's shadow would report a declaration that hides
// v once the new mention brings it inside v's span (exposesShadow), and staticcheck's SA4009
// an argument the function overwrites before anything reads it. A read inside the statement
// counts: the value it assigns is worked out first, so `return wrap(err)` may become
// `err = wrap(err)`. An init clause declares nothing once its fix assigns or renames it:
// the statement's own clause, which the assignment replaces, or one an earlier fix moved.
func (fp *filePlanner) assignReported(v *types.Var, s site) bool {
	stmtEnd := s.anchor.Node().End()
	gone := fp.removedDecls(s)
	if fp.index.exposesShadow(v, stmtEnd, gone) {
		return true
	}
	fnStart := s.fn.node.Pos()
	unreadArgument := s.fn.isParam(v) && !fp.index.usedWithin(v, fnStart, stmtEnd)
	return unreadArgument
}

// plannedReported is assignReported for pv, a variable an earlier fix in this run
// declares: assigning it at s would stretch its span, from where the fix declares it to its
// last read, over a later declaration of its name and type nested in its block that no
// nearer declaration of the name stands between. The source resolves names to the
// variable of the init clause pv moves (inner); a fresh name it resolves to nothing.
func (fp *filePlanner) plannedReported(pv *plannedVar, s site) bool {
	stmtEnd := s.anchor.Node().End()
	gone := fp.removedDecls(s)
	spanEnd := max(pv.pos, pv.lastRead)
	if pv.inner != nil {
		innerLastUse := fp.index.lastUse(pv.inner)
		spanEnd = max(spanEnd, innerLastUse)
	}
	for _, d := range fp.index.declaredWithin(pv.name, spanEnd+1, stmtEnd) {
		if d == pv.inner || gone(d) {
			continue
		}
		sameType := types.Identical(d.Type(), pv.typ)
		declScope := d.Parent()
		nested := declScope != pv.scope && scopeWithin(declScope, pv.scope)
		if !sameType || !nested {
			continue
		}
		surrounding := declScope.Parent()
		_, hidden := surrounding.LookupParent(pv.name, d.Pos())
		if hidden == nil || hidden == pv.inner {
			return true
		}
		hiddenScope := hidden.Parent()
		nearer := hiddenScope != pv.scope && scopeWithin(hiddenScope, pv.scope)
		if !nearer {
			return true
		}
	}
	return false
}

// plannedReusable reports whether a statement at s can assign pv a value of type t instead
// of declaring a variable of its own.
func (fp *filePlanner) plannedReusable(pv *plannedVar, s site, t types.Type) bool {
	reusable := pv.reusableAt(s.fn.body, t, s.pos) && !fp.plannedReported(pv, s)
	return reusable
}

// removedDecls reports, for a fix at s, the declarations the fixes remove: the init clauses
// committed fixes assign or rename (undeclared), and the variables the statement's own
// clause declares, which a fix that assigns its variable replaces. A closure in the clause's
// value keeps its declarations.
func (fp *filePlanner) removedDecls(s site) func(*types.Var) bool {
	replaced := initDeclares(fp.info, s.stmt)
	gone := func(d *types.Var) bool {
		removed := fp.undeclared[d] || slices.Contains(replaced, d)
		return removed
	}
	return gone
}

// scopeWithin reports whether inner is outer or lies inside it.
func scopeWithin(inner, outer *types.Scope) bool {
	for sc := inner; sc != nil; sc = sc.Parent() {
		if sc == outer {
			return true
		}
	}
	return false
}

// draft collects one statement's fix; commit records it once the whole statement is
// planned.
type draft struct {
	lines    []string
	edits    []analysis.TextEdit
	spans    []span
	declares []*plannedVar
	// joins are the groups of the planned variables this fix assigns.
	joins []*stmtPlan
	reads []plannedRead
	// merges are the later declarations whose variable this fix's declaration becomes.
	merges []merge
	// taken holds the names the fix has given out.
	taken map[string]bool
	// renames are the clause variables the fix declares under fresh names.
	renames map[*types.Var]string
	// undeclares are the clause variables whose declaration the fix removes (undeclared).
	undeclares []*types.Var
}

type plannedRead struct {
	pv  *plannedVar
	pos token.Pos
}

type merge struct {
	assign *ast.AssignStmt
	id     *ast.Ident
}

func newDraft() *draft {
	d := &draft{taken: make(map[string]bool)}
	return d
}

// rename records that the fix declares v under name, which every use in the statement
// takes.
func (d *draft) rename(v *types.Var, name string) {
	if d.renames == nil {
		d.renames = make(map[*types.Var]string)
	}
	d.renames[v] = name
}

// reuse records that the fix assigns pv and reads it up to pos.
func (d *draft) reuse(pv *plannedVar, pos token.Pos) {
	d.joins = append(d.joins, pv.owner)
	read := plannedRead{pv: pv, pos: pos}
	d.reads = append(d.reads, read)
}

func (fp *filePlanner) commit(s site, d *draft, message string) (*stmtPlan, string) {
	for _, moved := range d.spans {
		if fp.renamedUses.within(moved.start, moved.end) {
			return nil, declinedMoved
		}
	}
	// A statement that doesn't begin its line has its one-line block split. Another split
	// on that line would edit the same gaps, so it waits for the next run.
	_, ownLine := fp.src.indent(s.pos)
	splits := !ownLine && !s.elseIf
	line := fp.src.tokens.Line(s.pos)
	if splits && fp.splitLines[line] {
		return nil, declinedSplit
	}
	strands := fp.strandsDirective(s, d, splits)
	if strands {
		return nil, declinedDirective
	}
	renameEdits := fp.renameEdits(s, d)
	var insert []analysis.TextEdit
	var carried []analysis.TextEdit
	var declined string
	if s.elseIf {
		elseIf := s.stmt.(*ast.IfStmt)
		insert, declined = nestElseIf(fp.src, elseIf, d.lines, d.edits)
	} else {
		lines := d.lines
		if !splits {
			lines, carried = fp.carryComment(s, d)
		}
		insert, declined = linesBefore(fp.src, s.anchor, lines)
	}
	if declined != "" {
		return nil, declined
	}
	if splits {
		fp.splitLines[line] = true
	}
	sp := &stmtPlan{message: message, pos: s.pos}
	sp.members = []*stmtPlan{sp}
	sp.edits = append(insert, d.edits...)
	sp.edits = append(sp.edits, carried...)
	sp.edits = append(sp.edits, renameEdits...)
	for _, edit := range renameEdits {
		fp.renamedUses.add(edit.Pos)
	}
	for v := range d.renames {
		fp.renamed[v] = true
	}
	for _, v := range d.undeclares {
		fp.undeclared[v] = true
	}
	for _, pv := range d.declares {
		pv.owner = sp
		fp.declare(pv)
	}
	for _, other := range d.joins {
		join(sp, other)
	}
	for _, read := range d.reads {
		read.pv.lastRead = max(read.pv.lastRead, read.pos)
	}
	for _, m := range d.merges {
		ld := fp.later[m.assign]
		if ld == nil {
			ld = &laterDecl{assign: m.assign, merged: make(map[*ast.Ident]bool), owner: sp}
			fp.later[m.assign] = ld
			// The joins above may have made sp a member of an earlier statement's group, and
			// the group fix reads only its root's later declarations.
			root := sp.root()
			root.later = append(root.later, ld)
		} else {
			join(sp, ld.owner)
		}
		ld.merged[m.id] = true
	}
	if s.elseIf {
		// The chain moves one level in, under the edits above: what it holds waits for the
		// next run.
		chain := span{start: s.pos, end: s.stmt.End()}
		fp.moved.push([]span{chain})
	}
	fp.moved.push(d.spans)
	return sp, ""
}

// stmtPlan is one statement's fix. Plans that share a planned variable form a group, kept
// as a union-find forest, and the group is fixed as one.
type stmtPlan struct {
	edits   []analysis.TextEdit
	message string
	pos     token.Pos
	parent  *stmtPlan
	// members lists the group's plans; it is kept on the group's root only.
	members []*stmtPlan
	later   []*laterDecl
}

func (sp *stmtPlan) root() *stmtPlan {
	r := sp
	for r.parent != nil {
		r = r.parent
	}
	for sp != r {
		next := sp.parent
		sp.parent = r
		sp = next
	}
	return r
}

// join merges two plans' groups. The earlier statement's plan becomes the root, so the
// group fix is described by its first statement.
func join(a, b *stmtPlan) {
	ra := a.root()
	rb := b.root()
	if ra == rb {
		return
	}
	if rb.pos < ra.pos {
		ra, rb = rb, ra
	}
	rb.parent = ra
	ra.members = append(ra.members, rb.members...)
	ra.later = append(ra.later, rb.later...)
	rb.members = nil
	rb.later = nil
}

// laterDecl is a short variable declaration later in a block whose names planned variables
// declare first. Once they declare all its new names, it becomes an assignment.
type laterDecl struct {
	assign *ast.AssignStmt
	merged map[*ast.Ident]bool
	owner  *stmtPlan
	// deleted is set when a fix in the group deletes the declaration, which then needs no
	// rewrite.
	deleted bool
}

func (ld *laterDecl) rewrite(info *types.Info) (analysis.TextEdit, bool) {
	var none analysis.TextEdit
	if ld.deleted {
		return none, false
	}
	for _, lhs := range ld.assign.Lhs {
		id, ok := lhs.(*ast.Ident)
		if !ok || id.Name == "_" {
			continue
		}
		// A name the declaration redeclares is recorded as a use, not a definition.
		declares := info.Defs[id] != nil
		if declares && !ld.merged[id] {
			return none, false
		}
	}
	tok := ld.assign.TokPos
	end := tok + token.Pos(len(":="))
	edit := analysis.TextEdit{Pos: tok, End: end, NewText: []byte("=")}
	return edit, true
}

func (fp *filePlanner) report(p *plan) {
	fixes := make(map[*stmtPlan]analysis.SuggestedFix)
	for _, f := range fp.findings {
		diag := f.diag
		if f.stmt == nil {
			reason := f.declined
			if reason == "" {
				reason = declinedUnplanned
			}
			diag.Message += " (no automatic fix: " + reason + ")"
			p.diagnostics[f.which] = append(p.diagnostics[f.which], diag)
			continue
		}
		root := f.stmt.root()
		fix, built := fixes[root]
		if !built {
			fix = fp.groupFix(root)
			fixes[root] = fix
		}
		diag.SuggestedFixes = []analysis.SuggestedFix{fix}
		p.diagnostics[f.which] = append(p.diagnostics[f.which], diag)
	}
}

func (fp *filePlanner) groupFix(root *stmtPlan) analysis.SuggestedFix {
	var edits []analysis.TextEdit
	for _, member := range root.members {
		edits = append(edits, member.edits...)
	}
	for _, ld := range root.later {
		rewrite, ok := ld.rewrite(fp.info)
		if ok {
			edits = append(edits, rewrite)
		}
	}
	byPos := func(a, b analysis.TextEdit) int {
		order := cmp.Compare(a.Pos, b.Pos)
		return order
	}
	slices.SortFunc(edits, byPos)
	message := root.message
	others := len(root.members) - 1
	if others > 0 {
		message = fmt.Sprintf("%s, with %d more statements that share its variables", root.message, others)
	}
	fix := analysis.SuggestedFix{Message: message, TextEdits: edits}
	return fix
}

// renameEdits renames, in the statement, each use of a variable the fix declares under a
// fresh name, except inside text the fix moves, whose lines carry the fresh name already.
func (fp *filePlanner) renameEdits(s site, d *draft) []analysis.TextEdit {
	var edits []analysis.TextEdit
	stmtPos := s.stmt.Pos()
	stmtEnd := s.stmt.End()
	for v, name := range d.renames {
		oldLen := token.Pos(len(v.Name()))
		for _, use := range fp.index.uses[v] {
			outside := use < stmtPos || use >= stmtEnd
			if outside || inSpans(d.spans, use) {
				continue
			}
			edit := analysis.TextEdit{Pos: use, End: use + oldLen, NewText: []byte(name)}
			edits = append(edits, edit)
		}
	}
	slices.SortFunc(edits, byPos)
	return edits
}

func byPos(a, b analysis.TextEdit) int {
	order := cmp.Compare(a.Pos, b.Pos)
	return order
}

func inSpans(spans []span, pos token.Pos) bool {
	for _, moved := range spans {
		if moved.start <= pos && pos < moved.end {
			return true
		}
	}
	return false
}

// positions is a sorted set of source positions.
type positions struct {
	sorted []token.Pos
}

func (p *positions) add(pos token.Pos) {
	i, found := slices.BinarySearch(p.sorted, pos)
	if !found {
		p.sorted = slices.Insert(p.sorted, i, pos)
	}
}

// within reports whether a position in the set lies in [start, end).
func (p *positions) within(start, end token.Pos) bool {
	i, _ := slices.BinarySearch(p.sorted, start)
	inside := i < len(p.sorted) && p.sorted[i] < end
	return inside
}

// span is source text a planned fix moves.
type span struct {
	start, end token.Pos
}

// movedSpans holds the spans of the statement planned last that are still ahead of the
// walk. Statements are planned in source order and a statement inside moved text is never
// planned, so the open spans are always one statement's, kept latest-first on a stack.
type movedSpans struct {
	stack []span
}

func (m *movedSpans) contains(pos token.Pos) bool {
	for len(m.stack) > 0 {
		top := m.stack[len(m.stack)-1]
		if top.end > pos {
			break
		}
		m.stack = m.stack[:len(m.stack)-1]
	}
	if len(m.stack) == 0 {
		return false
	}
	top := m.stack[len(m.stack)-1]
	inside := top.start <= pos && pos < top.end
	return inside
}

func (m *movedSpans) push(spans []span) {
	for i := len(spans) - 1; i >= 0; i-- {
		m.stack = append(m.stack, spans[i])
	}
}

// Why a fix was declined. The diagnostic carries the reason, so whoever makes the change by
// hand knows what the automatic one would have broken.
const (
	declinedPlacement        = "the statement has no line of its own to put code in front of"
	declinedBlockComment     = "a /* */ comment spans lines in the else-if chain the fix would indent"
	declinedMoved            = "it sits inside code another fix moves; run the fix again after that one"
	declinedSplit            = "it shares its line with a block another fix splits onto lines; run the fix again after that one"
	declinedRenamed          = "another fix declares or renames a name it reads; run the fix again after that one"
	declinedGoto             = "a goto before the statement jumps to a label at or after it, and a declaration in front of the statement would sit between them"
	declinedComment          = "a comment sits in the header and would be lost"
	declinedSharedLine       = "the statement shares its line with other code"
	declinedDirective        = "a //nolint, //lint:ignore or #nosec directive covers a line the fix would move code off, and which part it suppresses can't be told"
	declinedNoScope          = "the type information for the statement is incomplete"
	declinedShadows          = "the clause's name would hide a declaration further out that it can't assign: "
	declinedShadowed         = "a later statement declares the clause's name in a nested scope, which would hide it: "
	declinedRedeclared       = "the block declares, later or with another type, a name the clause declares: "
	declinedLive             = "the variable the clause would assign is read afterwards, held by a closure, or a named result: "
	declinedCollides         = "another fix declares this name in the block, and it has another type or is still read: "
	declinedOrder            = "another call or receive in the condition runs before it"
	declinedInitFirst        = "the header's init clause runs first and can't move"
	declinedInitStays        = "the header's init clause runs first and stays in the header"
	declinedNoName           = "every name it could take is already in use here"
	declinedNoCandidate      = "no name for it follows from its function, call, type or expression"
	declinedErrLive          = "the variable it would assign is read afterwards, held by a closure, a named result or another function's"
	declinedErrTwice         = "two error operands can't both be named err"
	declinedErrDeclaredLater = "the block declares err after the return"
	declinedErrNotVar        = "err names something other than a variable here"
	declinedErrType          = "the err in scope has a type the operand can't be assigned to"
	declinedErrNotOwned      = "the err in scope belongs to an enclosing function or a closure reads it, so assigning it is visible elsewhere"
	declinedErrReported      = "assigning the err in scope would make vet's shadow report an err declared in a nested block since its last use, or overwrite an argument nothing has read"
	declinedOperandReads     = "another operand of the return reads "
	declinedUnplanned        = "the planner left it unplanned"
	declinedAloneType        = "the value's type on a line of its own can't be worked out"
	declinedTypeName         = "the variable needs its type written out, and this file has no name for that type here"
	declinedLockedFirst      = "an operand before it holds a lock, so it stays in the return, and it runs first"
	declinedVarComment       = "a comment beside the declaration has no line to move to"
)

// initDeclares returns the variables the init clause of an if or switch statement declares
// on its left-hand side.
func initDeclares(info *types.Info, stmt ast.Node) []*types.Var {
	var init ast.Stmt
	switch header := stmt.(type) {
	case *ast.IfStmt:
		init = header.Init
	case *ast.SwitchStmt:
		init = header.Init
	case *ast.TypeSwitchStmt:
		init = header.Init
	}
	assign, isAssign := init.(*ast.AssignStmt)
	if !isAssign || assign.Tok != token.DEFINE {
		return nil
	}
	var vars []*types.Var
	for _, lhs := range assign.Lhs {
		id, isIdent := lhs.(*ast.Ident)
		if !isIdent {
			continue
		}
		v, isVar := info.Defs[id].(*types.Var)
		if isVar {
			vars = append(vars, v)
		}
	}
	return vars
}
