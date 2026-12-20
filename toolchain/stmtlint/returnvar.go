package stmtlint

import (
	"bytes"
	"go/ast"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/ast/edge"
	"golang.org/x/tools/go/ast/inspector"
)

// planReturnVar plans the converse of returnexpr: a variable declared from a value that is
// already named (alreadyNamed) and read only by the return after it names nothing new, so
// the return takes the value and the declaration goes: `err := ErrNotFound`, then
// `return nil, err`, becomes `return nil, ErrNotFound`.
//
// The variable does more than rename a value, and isn't reported, when returning the value
// could return something else:
//   - The value can change before the return reads it. A constant, nil, a literal, T{} or a
//     function declared by name can't, so statements may sit between the two. A value read
//     from a variable needs the return right after the declaration, and the return's other
//     operands must do no work (a call or a receive), which could change it.
//   - Reading the value can panic (it goes through a pointer) and another operand of the
//     return computes a value, which could panic first.
//   - A name the value reads means something else at the return, in the source. When only
//     another fix's declaration or rename changes it, the finding waits for the next run.
//   - The return converts the value to an interface or type parameter result, which then
//     holds the value's own type rather than the variable's: `var n int64 = 5`.
//   - The value holds a lock, which vet's copylocks reports however it is returned.
//   - The return is labeled, so a goto may run it again with the value changed.
func (fp *filePlanner) planReturnVar(cur inspector.Cursor) {
	if !fp.rules.ReturnVar {
		return
	}
	ret := cur.Node().(*ast.ReturnStmt)
	list, at, inList := statementList(cur)
	if !inList {
		return
	}
	for i, result := range ret.Results {
		fp.planReturnedVar(cur, list, at, i, result)
	}
}

// planReturnedVar plans the i-th operand of the return at list[at] when it is a variable
// declared earlier in list only to be returned.
func (fp *filePlanner) planReturnedVar(cur inspector.Cursor, list []ast.Stmt, at int, i int, result ast.Expr) {
	ret := cur.Node().(*ast.ReturnStmt)
	id, isIdent := ast.Unparen(result).(*ast.Ident)
	if !isIdent {
		return
	}
	v, isVar := fp.info.Uses[id].(*types.Var)
	if !isVar {
		return
	}
	uses := fp.index.uses[v]
	if len(uses) != 1 {
		return
	}
	declAt := declaringStatement(list[:at], v)
	if declAt < 0 {
		return
	}
	decl := list[declAt]
	value := declaredValue(fp.info, decl, v)
	if value == nil || !alreadyNamed(fp.info, value) {
		return
	}
	vType := v.Type()
	if holdsLock(vType) {
		return
	}
	adjacent := declAt == at-1
	if !fp.valueHolds(ret, i, value, adjacent) {
		return
	}
	fn, ok := enclosingFunction(fp.info, cur)
	if !ok {
		return
	}
	resultType := fn.sig.Results().At(i).Type()
	if !fp.keepsType(v, decl, value, resultType) {
		return
	}
	scope := v.Parent()
	retPos := ret.Pos()
	meaning := fp.meaningAt(value, v, scope, retPos)
	if meaning == meaningShadowed {
		return
	}
	f := fp.addFinding(ruleReturnVar, decl, returnVarMessage)
	if meaning == meaningReplanned {
		decline([]*finding{f}, declinedRenamed)
		return
	}
	next := list[declAt+1]
	followed := at+1 < len(list)
	edits, declined := fp.returnVarEdits(decl, next, ret, result, value, followed)
	if declined != "" {
		decline([]*finding{f}, declined)
		return
	}
	sp := &stmtPlan{message: returnVarFix, pos: decl.Pos(), edits: edits}
	sp.members = []*stmtPlan{sp}
	declAssign, isAssign := decl.(*ast.AssignStmt)
	if isAssign {
		fp.deleteLaterDecl(sp, declAssign)
	}
	attach([]*finding{f}, sp)
}

// deleteLaterDecl tells the fix that turns assign into an assignment, because a variable it
// moves out of a header takes assign's name, that sp deletes assign instead. Each fix then
// needs the other: without the deletion assign redeclares the name, and without the move
// assign's `=` assigns nothing. The two become one group fix.
func (fp *filePlanner) deleteLaterDecl(sp *stmtPlan, assign *ast.AssignStmt) {
	ld := fp.later[assign]
	if ld == nil {
		return
	}
	ld.deleted = true
	join(sp, ld.owner)
}

// valueHolds reports whether value, read at the return instead of at its declaration, is
// what the declaration read.
func (fp *filePlanner) valueHolds(ret *ast.ReturnStmt, i int, value ast.Expr, adjacent bool) bool {
	if immutable(fp.info, value) {
		return true
	}
	if !adjacent {
		return false
	}
	mayPanic := readsThroughPointer(fp.info, value)
	for j, other := range ret.Results {
		if j == i {
			continue
		}
		working := workOutside(fp.info, other, span{})
		if working {
			return false
		}
		computes := !alreadyNamed(fp.info, other)
		if mayPanic && computes {
			return false
		}
	}
	return true
}

// returnVarEdits returns the edits that delete decl, which next follows, and put value's
// text in place of the returned operand, or why there are none. A comment trailing the
// declaration moves to the end of the return's line.
func (fp *filePlanner) returnVarEdits(decl, next ast.Stmt, ret *ast.ReturnStmt, operand, value ast.Expr, followed bool) ([]analysis.TextEdit, string) {
	declPos := decl.Pos()
	declEnd := decl.End()
	retPos := ret.Pos()
	tokens := fp.src.tokens
	retLine := tokens.Line(retPos)
	retLineStart := tokens.LineStart(retLine)
	if fp.moved.contains(retPos) {
		return nil, declinedMoved
	}
	if fp.splitLines[retLine] {
		return nil, declinedSplit
	}
	// A directive above the declaration, or on its line, would cover the return once the
	// declaration goes; one on the return's line may be about the operand the fix replaces.
	directive := fp.src.directiveAbove(declPos) || fp.src.directiveFrom(declPos) || fp.src.directiveFrom(retLineStart)
	if directive {
		return nil, declinedDirective
	}
	valueText := fp.src.text(value)
	replace := analysis.TextEdit{Pos: operand.Pos(), End: operand.End(), NewText: []byte(valueText)}
	nextPos := next.Pos()
	declEndLine := tokens.Line(declEnd)
	nextLine := tokens.Line(nextPos)
	if declEndLine == nextLine {
		// The next statement shares the line, as in `{ err := ErrClosed; return err }`:
		// the declaration goes with what separates the two. Code after the return on its
		// line may have the block split by a fix planned later, whose edits take the same
		// gaps.
		if followed {
			return nil, declinedSharedLine
		}
		between := fp.src.hasComment(declEnd, nextPos)
		if between {
			return nil, declinedVarComment
		}
		remove := analysis.TextEdit{Pos: declPos, End: nextPos}
		edits := []analysis.TextEdit{remove, replace}
		return edits, ""
	}
	_, ownLine := fp.src.indent(declPos)
	if !ownLine {
		return nil, declinedSharedLine
	}
	rest, afterLine := fp.src.lineRest(declEnd)
	comment := fp.src.trailingComment(declEnd)
	trimmed := bytes.TrimSpace(rest)
	if comment == nil && len(trimmed) > 0 {
		return nil, declinedSharedLine
	}
	declLine := tokens.Line(declPos)
	declLineStart := tokens.LineStart(declLine)
	remove := analysis.TextEdit{Pos: declLineStart, End: afterLine}
	edits := []analysis.TextEdit{remove, replace}
	if comment == nil {
		return edits, ""
	}
	carried, declined := fp.carryDeclComment(comment, ret)
	if declined != "" {
		return nil, declined
	}
	edits = append(edits, carried)
	return edits, ""
}

// carryDeclComment returns the edit that puts the line comment trailing a deleted
// declaration at the end of the return's line, or why it can't go there: the return's line
// goes on past the return, as with a comment of its own.
func (fp *filePlanner) carryDeclComment(comment *ast.Comment, ret *ast.ReturnStmt) (analysis.TextEdit, string) {
	var none analysis.TextEdit
	retEnd := ret.End()
	after, _ := fp.src.lineRest(retEnd)
	trimmed := bytes.TrimSpace(after)
	if len(trimmed) > 0 {
		return none, declinedVarComment
	}
	carried := analysis.TextEdit{Pos: retEnd, End: retEnd, NewText: []byte(" " + comment.Text)}
	return carried, ""
}

// statementList returns the statement list that holds cur's statement and its index there.
// A labeled statement has none: a goto may run it again.
func statementList(cur inspector.Cursor) ([]ast.Stmt, int, bool) {
	kind, index := cur.ParentEdge()
	parent := cur.Parent().Node()
	switch kind {
	case edge.BlockStmt_List:
		block := parent.(*ast.BlockStmt)
		return block.List, index, true
	case edge.CaseClause_Body:
		clause := parent.(*ast.CaseClause)
		return clause.Body, index, true
	case edge.CommClause_Body:
		clause := parent.(*ast.CommClause)
		return clause.Body, index, true
	}
	return nil, 0, false
}

// declaringStatement returns the index of the statement in list that declares v, or -1.
func declaringStatement(list []ast.Stmt, v *types.Var) int {
	pos := v.Pos()
	for i, stmt := range list {
		inside := stmt.Pos() <= pos && pos < stmt.End()
		if inside {
			return i
		}
	}
	return -1
}

// declaredValue returns the value stmt gives v when stmt declares v alone, as `v := x`,
// `var v = x` or `var v T = x`, or nil.
func declaredValue(info *types.Info, stmt ast.Stmt, v *types.Var) ast.Expr {
	switch decl := stmt.(type) {
	case *ast.AssignStmt:
		single := decl.Tok == token.DEFINE && len(decl.Lhs) == 1 && len(decl.Rhs) == 1
		if !single {
			return nil
		}
		id, isIdent := decl.Lhs[0].(*ast.Ident)
		if !isIdent || info.Defs[id] != v {
			return nil
		}
		value := decl.Rhs[0]
		return value
	case *ast.DeclStmt:
		gen, isGen := decl.Decl.(*ast.GenDecl)
		if !isGen || gen.Tok != token.VAR || len(gen.Specs) != 1 {
			return nil
		}
		spec := gen.Specs[0].(*ast.ValueSpec)
		single := len(spec.Names) == 1 && len(spec.Values) == 1
		if !single {
			return nil
		}
		name := spec.Names[0]
		if info.Defs[name] != v {
			return nil
		}
		value := spec.Values[0]
		return value
	}
	return nil
}

// immutable reports whether value is the same wherever it is read: a constant, nil, a
// literal, an empty composite literal or a function declared by name.
func immutable(info *types.Info, value ast.Expr) bool {
	tv := info.Types[value]
	if tv.Value != nil || tv.IsNil() {
		return true
	}
	switch operand := ast.Unparen(value).(type) {
	case *ast.CompositeLit:
		return true
	case *ast.Ident:
		_, isFunc := info.Uses[operand].(*types.Func)
		return isFunc
	case *ast.SelectorExpr:
		qualified := info.Selections[operand] == nil
		_, isFunc := info.Uses[operand.Sel].(*types.Func)
		declared := qualified && isFunc
		return declared
	}
	return false
}

// readsThroughPointer reports whether reading value dereferences a pointer, as *p does and
// as p.f does when p is a pointer, so the read can panic.
func readsThroughPointer(info *types.Info, value ast.Expr) bool {
	switch operand := ast.Unparen(value).(type) {
	case *ast.StarExpr:
		return true
	case *ast.SelectorExpr:
		selection := info.Selections[operand]
		if selection == nil {
			return false
		}
		if selection.Indirect() {
			return true
		}
		inner := readsThroughPointer(info, operand.X)
		return inner
	}
	return false
}

// keepsType reports whether returning value, which decl gives v, as a result of type result
// gives the result what returning v does. A concrete result takes the same value either
// way. An interface or type parameter result holds the dynamic type of what it is given:
// v's own, when that is an interface, and otherwise the type value has standing alone,
// which must be v's. The type checker records a constant with the type its declaration
// converts it to (5 in `var n int64 = 5` as int64), so the value is checked again on its
// own, where an untyped constant keeps its default type (int) and nil has none.
func (fp *filePlanner) keepsType(v *types.Var, decl ast.Stmt, value ast.Expr, result types.Type) bool {
	if !types.IsInterface(result) {
		return true
	}
	vType := v.Type()
	if types.IsInterface(vType) {
		return true
	}
	alone := &types.Info{Types: make(map[ast.Expr]types.TypeAndValue)}
	err := types.CheckExpr(fp.fset, fp.pkg, decl.Pos(), value, alone)
	if err != nil {
		return false
	}
	own := types.Default(alone.Types[value].Type)
	same := types.Identical(own, vType)
	return same
}

// meaning says whether the names a value reads refer at the return to what they refer to
// at its declaration.
type meaning int

const (
	meaningSame meaning = iota
	// A declaration between the two hides a name in the source: the variable keeps what
	// the hidden one held, which returning the value would not.
	meaningShadowed
	// Only a declaration or rename another fix plans changes a name; once that fix is in,
	// the next run sees the names as they then are.
	meaningReplanned
)

// meaningAt reports whether every name value reads refers at pos, in scope, to what it
// refers to where value stands once v's declaration is gone. A name v shares is looked up
// past v.
func (fp *filePlanner) meaningAt(value ast.Expr, v *types.Var, scope *types.Scope, pos token.Pos) meaning {
	result := meaningSame
	vName := v.Name()
	var visit func(n ast.Node) bool
	visit = func(n ast.Node) bool {
		if result != meaningSame {
			return false
		}
		switch e := n.(type) {
		case *ast.SelectorExpr:
			// The selected name follows from its operand; only the operand is looked up.
			ast.Inspect(e.X, visit)
			return false
		case *ast.Ident:
			obj := fp.info.Uses[e]
			if obj == nil {
				return false
			}
			lookIn := scope
			if e.Name == vName {
				lookIn = scope.Parent()
			}
			_, inSource := lookIn.LookupParent(e.Name, pos)
			if inSource != obj {
				result = meaningShadowed
				return false
			}
			planned := fp.resolve(e.Name, lookIn, pos)
			kept := planned.planned == nil && planned.obj == obj
			if !kept {
				result = meaningReplanned
			}
			return false
		}
		return true
	}
	ast.Inspect(value, visit)
	return result
}

const (
	returnVarMessage = "variable declared only to return an existing value: return the value directly"
	returnVarFix     = "return the value directly"
)
