package stmtlint

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/ast/inspector"
)

// planReturn plans a return statement: each operand that isn't already named is assigned to
// a variable on its own line in front of the return, which returns the variable.
//
// An operand whose value holds a lock is returned as it is: vet's copylocks accepts
// returning a composite literal or call result of such a type, and reports returning a
// variable holding one, so the rule has no form for it to ask for.
func (fp *filePlanner) planReturn(cur inspector.Cursor) {
	if !fp.rules.ReturnExpr {
		return
	}
	ret := cur.Node().(*ast.ReturnStmt)
	var flagged []int
	var findings []*finding
	lockedFirst := false
	lockedSeen := false
	for i, result := range ret.Results {
		if alreadyNamed(fp.info, result) {
			continue
		}
		resultType := fp.info.TypeOf(result)
		if holdsLock(resultType) {
			lockedSeen = true
			continue
		}
		if lockedSeen {
			lockedFirst = true
		}
		flagged = append(flagged, i)
		kind := operandKind(fp.info, result)
		message := fmt.Sprintf("return of a %s: assign it to a named variable on its own line, then return the variable", kind)
		f := fp.addFinding(ruleReturnExpr, result, message)
		findings = append(findings, f)
	}
	if len(flagged) == 0 {
		return
	}
	if lockedFirst {
		decline(findings, declinedLockedFirst)
		return
	}
	s, declined := fp.siteOf(cur)
	if declined != "" {
		decline(findings, declined)
		return
	}
	d := newDraft()
	message, reason := fp.draftReturn(d, s, ret, flagged)
	if reason != "" {
		decline(findings, reason)
		return
	}
	sp, declined := fp.commit(s, d, message)
	if declined != "" {
		decline(findings, declined)
		return
	}
	attach(findings, sp)
}

// alreadyNamed reports whether a returned operand needs no name of its own: a name, a
// literal, a field read, the variable a name points to, or any constant expression, since a
// constant is an existing value. *p denotes an existing variable just as p.f does.
func alreadyNamed(info *types.Info, e ast.Expr) bool {
	tv := info.Types[e]
	if tv.Value != nil {
		return true
	}
	switch operand := ast.Unparen(e).(type) {
	case *ast.Ident, *ast.BasicLit:
		return true
	case *ast.UnaryExpr:
		_, literal := operand.X.(*ast.BasicLit)
		signed := literal && (operand.Op == token.SUB || operand.Op == token.ADD)
		return signed
	case *ast.CompositeLit:
		empty := len(operand.Elts) == 0
		return empty
	case *ast.SelectorExpr:
		named := namedSelector(info, operand)
		return named
	case *ast.StarExpr:
		named := namedPointer(info, operand.X)
		return named
	}
	return false
}

// namedPointer reports whether a dereferenced pointer is reached through names and fields
// alone (*p, *x.p).
func namedPointer(info *types.Info, e ast.Expr) bool {
	switch pointer := ast.Unparen(e).(type) {
	case *ast.Ident:
		return true
	case *ast.SelectorExpr:
		named := namedSelector(info, pointer)
		return named
	}
	return false
}

// namedSelector reports whether sel names a package-level declaration (pkg.Name) or reads a
// field through names and fields alone (x.f, x.y.f).
func namedSelector(info *types.Info, sel *ast.SelectorExpr) bool {
	selection := info.Selections[sel]
	if selection == nil {
		return true
	}
	kind := selection.Kind()
	if kind != types.FieldVal {
		return false
	}
	switch x := ast.Unparen(sel.X).(type) {
	case *ast.Ident:
		return true
	case *ast.SelectorExpr:
		named := namedSelector(info, x)
		return named
	}
	return false
}

func operandKind(info *types.Info, e ast.Expr) string {
	switch operand := ast.Unparen(e).(type) {
	case *ast.CallExpr:
		fun := info.Types[operand.Fun]
		if fun.IsType() {
			return "conversion"
		}
		return "call result"
	case *ast.CompositeLit:
		return "composite literal"
	case *ast.UnaryExpr:
		_, composite := ast.Unparen(operand.X).(*ast.CompositeLit)
		if operand.Op == token.AND && composite {
			return "composite literal"
		}
	case *ast.FuncLit:
		return "function literal"
	}
	return "computed value"
}

// target is the variable one returned operand is assigned to.
type target struct {
	name string
	// existing is the source variable assigned to: a named result, the function's own err,
	// or a variable holding a reading of the same thing. planned is the planned variable
	// assigned to. Both are nil when the fix declares a new variable.
	existing *types.Var
	planned  *plannedVar
}

func (t target) assigns() bool {
	assigned := t.existing != nil || t.planned != nil
	return assigned
}

// draftReturn assigns each flagged operand to a variable on its own line in front of the
// return and returns the variables instead.
func (fp *filePlanner) draftReturn(d *draft, s site, ret *ast.ReturnStmt, flagged []int) (message, declined string) {
	resultCount := s.fn.sig.Results().Len()
	if len(ret.Results) == 1 && resultCount > 1 {
		tupleReason := fp.draftTuple(d, s, ret)
		return "assign the call's results to named variables", tupleReason
	}
	targets := make([]target, len(flagged))
	declTypes := make([]string, len(flagged))
	for k, i := range flagged {
		result := ret.Results[i]
		exprType := fp.info.TypeOf(result)
		chosen, reason := fp.chooseTarget(d, s, i, exprType, result)
		if reason != "" {
			return "", reason
		}
		targets[k] = chosen
		if chosen.assigns() {
			continue
		}
		declType, typeReason := fp.declaredType(s, result)
		if typeReason != "" {
			return "", typeReason
		}
		declTypes[k] = declType
	}
	// An assignment to an existing variable runs before the return reads its other
	// operands, so none of them may refer to that variable.
	for k, t := range targets {
		if t.existing == nil {
			continue
		}
		for j, other := range ret.Results {
			if j != flagged[k] && refersTo(fp.info, other, t.existing) {
				reason := declinedOperandReads + t.name
				return "", reason
			}
		}
	}
	retEnd := ret.End()
	for k, i := range flagged {
		result := ret.Results[i]
		t := targets[k]
		resultText := fp.src.text(result)
		line := t.name + " := " + resultText
		switch {
		case t.assigns():
			line = t.name + " = " + resultText
		case declTypes[k] != "":
			line = "var " + t.name + " " + declTypes[k] + " = " + resultText
		}
		d.lines = append(d.lines, line)
		resultPos := result.Pos()
		resultEnd := result.End()
		replace := analysis.TextEdit{Pos: resultPos, End: resultEnd, NewText: []byte(t.name)}
		d.edits = append(d.edits, replace)
		moved := span{start: resultPos, end: resultEnd}
		d.spans = append(d.spans, moved)
		resultType := fp.info.TypeOf(result)
		fp.recordTarget(d, s, t, resultType, retEnd)
	}
	return "assign the returned values to named variables", ""
}

// declaredType returns the type a new variable holding e must be declared with, spelled
// for s, or "" when := gives it the type e has in the return. An untyped expression takes
// its type from where it is used: `return a == b` in a function returning a named bool type,
// or `return 1 << n` in one returning uint64, has the result type in the return but its
// default type on a line of its own.
func (fp *filePlanner) declaredType(s site, e ast.Expr) (spelled, declined string) {
	if !mayBeUntyped(fp.info, e) {
		return "", ""
	}
	alone := &types.Info{Types: make(map[ast.Expr]types.TypeAndValue)}
	exprPos := e.Pos()
	err := types.CheckExpr(fp.fset, fp.pkg, exprPos, e, alone)
	if err != nil {
		return "", declinedAloneType
	}
	aloneType := alone.Types[e].Type
	defaulted := types.Default(aloneType)
	inPlace := fp.info.TypeOf(e)
	if types.Identical(defaulted, inPlace) {
		return "", ""
	}
	name, ok := fp.spell(s, inPlace)
	if !ok {
		return "", declinedTypeName
	}
	return name, ""
}

// mayBeUntyped reports whether e can be a non-constant untyped expression: a comparison,
// a logical or shift operation and the operators over them, or a call to min or max.
// Names, calls, conversions, selectors and indexes of non-constant values are typed.
func mayBeUntyped(info *types.Info, e ast.Expr) bool {
	switch operand := ast.Unparen(e).(type) {
	case *ast.BinaryExpr:
		return true
	case *ast.UnaryExpr:
		untyped := operand.Op != token.AND && operand.Op != token.ARROW
		return untyped
	case *ast.CallExpr:
		builtin := calledBuiltin(info, operand)
		minMax := builtin == "min" || builtin == "max"
		return minMax
	}
	return false
}

// spell writes t the way this file refers to it at s: a named type by its name where that
// name refers to it there, or by its package's import name and its name, with its type
// arguments; a pointer, slice, array, map or channel by its element types. ok is false when
// a name doesn't refer to its type at s, or for a struct, interface or func type, whose
// literal spelling the fix leaves to the author.
func (fp *filePlanner) spell(s site, t types.Type) (spelled string, ok bool) {
	var obj *types.TypeName
	var args string
	switch typ := t.(type) {
	case *types.Basic:
		basicName := typ.Name()
		predeclared := types.Universe.Lookup(basicName)
		obj, ok = predeclared.(*types.TypeName)
		if !ok {
			return "", false
		}
	case *types.Named:
		obj = typ.Obj()
		typeArgs := typ.TypeArgs()
		argCount := typeArgs.Len()
		if argCount > 0 {
			spelledArgs := make([]string, 0, argCount)
			for arg := range typeArgs.Types() {
				argText, argOK := fp.spell(s, arg)
				if !argOK {
					return "", false
				}
				spelledArgs = append(spelledArgs, argText)
			}
			args = "[" + strings.Join(spelledArgs, ", ") + "]"
		}
	case *types.Alias:
		obj = typ.Obj()
	case *types.TypeParam:
		obj = typ.Obj()
	case *types.Pointer:
		elem, elemOK := fp.spell(s, typ.Elem())
		spelled = "*" + elem
		return spelled, elemOK
	case *types.Slice:
		elem, elemOK := fp.spell(s, typ.Elem())
		spelled = "[]" + elem
		return spelled, elemOK
	case *types.Array:
		elem, elemOK := fp.spell(s, typ.Elem())
		spelled = fmt.Sprintf("[%d]%s", typ.Len(), elem)
		return spelled, elemOK
	case *types.Map:
		key, keyOK := fp.spell(s, typ.Key())
		elem, elemOK := fp.spell(s, typ.Elem())
		spelled = "map[" + key + "]" + elem
		ok = keyOK && elemOK
		return spelled, ok
	case *types.Chan:
		chanText, chanOK := fp.spellChan(s, typ)
		return chanText, chanOK
	default:
		return "", false
	}
	name := obj.Name()
	visible := fp.resolve(name, s.scope, s.pos)
	if visible.planned == nil && visible.obj == obj {
		spelled = name + args
		return spelled, true
	}
	typePkg := obj.Pkg()
	imported := typePkg != nil && typePkg != fp.pkg && fp.fileScope != nil
	if !imported {
		return "", false
	}
	qualifier, found := fp.importName(s, typePkg)
	if !found {
		return "", false
	}
	spelled = qualifier + "." + name + args
	return spelled, true
}

// spellChan writes a channel type. A bidirectional channel of receive-only channels needs
// parentheses: chan <-chan int reads as chan<- chan int.
func (fp *filePlanner) spellChan(s site, typ *types.Chan) (string, bool) {
	elemType := typ.Elem()
	elem, ok := fp.spell(s, elemType)
	if !ok {
		return "", false
	}
	inner, elemIsChan := elemType.(*types.Chan)
	var spelled string
	dir := typ.Dir()
	switch dir {
	case types.SendOnly:
		spelled = "chan<- " + elem
	case types.RecvOnly:
		spelled = "<-chan " + elem
	default:
		spelled = "chan " + elem
		receiveOnlyElem := elemIsChan && inner.Dir() == types.RecvOnly
		if receiveOnlyElem {
			spelled = "chan (" + elem + ")"
		}
	}
	return spelled, true
}

// importName returns the name this file imports pkg under, where that name refers to the
// import at s.
func (fp *filePlanner) importName(s site, pkg *types.Package) (string, bool) {
	for _, name := range fp.fileScope.Names() {
		declared := fp.fileScope.Lookup(name)
		pkgName, isPkg := declared.(*types.PkgName)
		if !isPkg || name == "." || name == "_" {
			continue
		}
		importedPkg := pkgName.Imported()
		if importedPkg != pkg {
			continue
		}
		visible := fp.resolve(name, s.scope, s.pos)
		if visible.planned == nil && visible.obj == pkgName {
			return name, true
		}
	}
	return "", false
}

// recordTarget records what assigning t means for the plan: a new variable is declared, a
// planned one is reused and read by the return.
func (fp *filePlanner) recordTarget(d *draft, s site, t target, typ types.Type, readEnd token.Pos) {
	switch {
	case t.planned != nil:
		d.reuse(t.planned, readEnd)
	case t.existing == nil:
		pv := &plannedVar{name: t.name, typ: typ, scope: s.scope, pos: s.pos, fn: s.fn.body, lastRead: readEnd}
		d.declares = append(d.declares, pv)
	}
}

// draftTuple handles `return f()` where f returns every result: one assignment names them
// all.
func (fp *filePlanner) draftTuple(d *draft, s site, ret *ast.ReturnStmt) string {
	call := ret.Results[0]
	tuple, ok := fp.info.TypeOf(call).(*types.Tuple)
	if !ok {
		return declinedNoScope
	}
	count := tuple.Len()
	targets := make([]target, count)
	assigned := 0
	for i := range count {
		elemType := tuple.At(i).Type()
		chosen, reason := fp.chooseTarget(d, s, i, elemType, call)
		if reason != "" {
			return reason
		}
		targets[i] = chosen
		if chosen.assigns() {
			assigned++
		}
	}
	op := " := "
	switch {
	case assigned == count:
		op = " = "
	case assigned > 0 && !fp.allInBlock(targets, s):
		// := would declare a new variable hiding the one further out, so the new names
		// are declared on lines of their own and the call assigns them all.
		for i, t := range targets {
			if t.assigns() {
				continue
			}
			elemType := tuple.At(i).Type()
			spelled, ok := fp.spell(s, elemType)
			if !ok {
				return declinedTypeName
			}
			d.lines = append(d.lines, "var "+t.name+" "+spelled)
		}
		op = " = "
	}
	targetNames := make([]string, count)
	for i, t := range targets {
		targetNames[i] = t.name
	}
	joined := strings.Join(targetNames, ", ")
	callText := fp.src.text(call)
	d.lines = append(d.lines, joined+op+callText)
	callPos := call.Pos()
	callEnd := call.End()
	replace := analysis.TextEdit{Pos: callPos, End: callEnd, NewText: []byte(joined)}
	d.edits = append(d.edits, replace)
	moved := span{start: callPos, end: callEnd}
	d.spans = append(d.spans, moved)
	retEnd := ret.End()
	for i, t := range targets {
		elemType := tuple.At(i).Type()
		fp.recordTarget(d, s, t, elemType, retEnd)
	}
	return ""
}

// allInBlock reports whether every existing variable the targets assign is declared in the
// statement's own block, where := assigns it instead of declaring another.
func (fp *filePlanner) allInBlock(targets []target, s site) bool {
	for _, t := range targets {
		if !t.assigns() {
			continue
		}
		sameBlock := t.planned != nil && t.planned.scope == s.scope
		if t.existing != nil {
			declared := fp.lookupIn(s.scope, t.name)
			sameBlock = declared == t.existing
		}
		if !sameBlock {
			return false
		}
	}
	return true
}

// chooseTarget picks the variable for the function's i-th result, whose operand (or, for a
// tuple, the call producing it) is expr with type exprType. In order: the variable an
// append appends to; the named result itself; for an error result, err; otherwise a fresh
// name. A named result is a variable like any other to vet's shadow, so it is passed over
// where assigning it would bring a shadow into view (assignReported).
func (fp *filePlanner) chooseTarget(d *draft, s site, i int, exprType types.Type, expr ast.Expr) (target, string) {
	var none target
	appended, isAppend := fp.appendTarget(d, s, i, exprType, expr)
	if isAppend {
		return appended, ""
	}
	results := s.fn.sig.Results()
	resultVar := results.At(i)
	resultName := resultVar.Name()
	if resultName != "" && resultName != "_" && !d.taken[resultName] {
		visible := fp.resolve(resultName, s.scope, s.pos)
		if visible.obj == resultVar && !fp.assignReported(resultVar, s) {
			d.taken[resultName] = true
			found := target{name: resultName, existing: resultVar}
			return found, ""
		}
	}
	resultType := resultVar.Type()
	if isError(resultType) {
		found, reason := fp.errTarget(d, s, exprType)
		if reason == "" {
			return found, ""
		}
		named, ok := fp.callErrName(d, s, s.anchor, expr)
		if !ok {
			return none, reason
		}
		return named, ""
	}
	candidates := returnCandidates(fp.info, s.fn, i, exprType, expr)
	exprText := fp.src.text(expr)
	picked, ok := fp.pickReread(d, s, s.anchor, exprType, expr, exprText, candidates)
	switch {
	case !ok && noCandidate(candidates):
		return none, declinedNoCandidate
	case !ok:
		return none, declinedNoName
	}
	found := target{name: picked.name, existing: picked.existing, planned: picked.planned}
	return found, ""
}

// appendTarget is v for the i-th operand `append(v, ...)` or `append(v[i:j], ...)` of the
// return: assigning the result back to v is the idiom, and gocritic's appendAssign reports
// an append assigned to any other name. v must be a variable of this function that nothing
// observes once it is assigned: no closure holds it, nothing takes its address, and no other
// operand of the return reads it. The return runs next, so nothing else reads it either.
func (fp *filePlanner) appendTarget(d *draft, s site, i int, exprType types.Type, expr ast.Expr) (target, bool) {
	var none target
	ret, isReturn := s.stmt.(*ast.ReturnStmt)
	if !isReturn {
		return none, false
	}
	v := appendBase(fp.info, expr)
	if v == nil {
		return none, false
	}
	name := v.Name()
	baseType := v.Type()
	observable := fp.index.captured[v] || fp.index.addressed[v]
	usable := s.fn.declares(v) && !observable && types.Identical(baseType, exprType) && !d.taken[name]
	if !usable {
		return none, false
	}
	visible := fp.resolve(name, s.scope, s.pos)
	if visible.obj != v {
		return none, false
	}
	for j, other := range ret.Results {
		if j != i && refersTo(fp.info, other, v) {
			return none, false
		}
	}
	d.taken[name] = true
	found := target{name: name, existing: v}
	return found, true
}

// appendBase returns the variable expr appends to when expr is a call of the builtin append
// whose slice operand is a variable or a slice of one, or nil.
func appendBase(info *types.Info, expr ast.Expr) *types.Var {
	call, isCall := ast.Unparen(expr).(*ast.CallExpr)
	if !isCall || len(call.Args) == 0 {
		return nil
	}
	fun, isIdent := ast.Unparen(call.Fun).(*ast.Ident)
	if !isIdent {
		return nil
	}
	builtin, isBuiltin := info.Uses[fun].(*types.Builtin)
	if !isBuiltin {
		return nil
	}
	builtinName := builtin.Name()
	if builtinName != "append" {
		return nil
	}
	operand := ast.Unparen(call.Args[0])
	sliced, isSlice := operand.(*ast.SliceExpr)
	if isSlice {
		operand = ast.Unparen(sliced.X)
	}
	id, isBaseIdent := operand.(*ast.Ident)
	if !isBaseIdent {
		return nil
	}
	v, isVar := info.Uses[id].(*types.Var)
	if !isVar {
		return nil
	}
	return v
}

// errTarget names an error result err: a new variable when no err is in scope, or the
// function's own err when assigning it just before the return changes nothing anything
// else sees: a named result, a local no closure refers to, or a planned variable of this
// function. A local whose assignment would draw a report the code doesn't get now
// (assignReported) is left alone, and the caller names the error after its call.
func (fp *filePlanner) errTarget(d *draft, s site, exprType types.Type) (target, string) {
	const errName = "err"
	var none target
	if d.taken[errName] {
		return none, declinedErrTwice
	}
	declared := fp.lookupIn(s.scope, errName)
	if declared != nil {
		declaredPos := declared.Pos()
		if declaredPos > s.pos {
			return none, declinedErrDeclaredLater
		}
	}
	d.taken[errName] = true
	visible := fp.resolve(errName, s.scope, s.pos)
	switch {
	case visible.planned != nil:
		pv := visible.planned
		owned := pv.fn == s.fn.body && !pv.captured
		if !owned {
			return none, declinedErrNotOwned
		}
		if !types.AssignableTo(exprType, pv.typ) {
			return none, declinedErrType
		}
		if fp.plannedReported(pv, s) {
			return none, declinedErrReported
		}
		found := target{name: errName, planned: pv}
		return found, ""
	case visible.obj != nil:
		v, ok := visible.obj.(*types.Var)
		if !ok {
			return none, declinedErrNotVar
		}
		varType := v.Type()
		if !types.AssignableTo(exprType, varType) {
			return none, declinedErrType
		}
		owned := s.fn.isResult(v) || (s.fn.declares(v) && !fp.index.captured[v])
		if !owned {
			return none, declinedErrNotOwned
		}
		reported := fp.assignReported(v, s)
		if reported {
			return none, declinedErrReported
		}
		found := target{name: errName, existing: v}
		return found, ""
	}
	found := target{name: errName}
	return found, ""
}

// callErrName names an error after the call that returns it, for a statement where err
// can't take it: deleteErr for api.Delete(ctx, id) in a closure inside a function with an
// err of its own. Declaring err there would hide that one, which vet's shadow reports. A
// deleteErr an earlier call declared is assigned again once its value is dead.
func (fp *filePlanner) callErrName(d *draft, s site, cur inspector.Cursor, expr ast.Expr) (target, bool) {
	var none target
	candidates := errorNames(fp.info, expr)
	if len(candidates) == 0 {
		return none, false
	}
	t := fp.info.TypeOf(expr)
	exprText := fp.src.text(expr)
	picked, ok := fp.pickReread(d, s, cur, t, expr, exprText, candidates)
	if !ok {
		return none, false
	}
	found := target{name: picked.name, existing: picked.existing, planned: picked.planned}
	return found, true
}

// returnCandidates are the names to try for the function's i-th result, best first. The
// operand's own type and the declared result type can differ: a function literal returned
// as an iter.Seq has an unnamed signature type until the return converts it.
func returnCandidates(info *types.Info, fn function, i int, exprType types.Type, expr ast.Expr) []string {
	results := fn.sig.Results()
	declared := results.At(i)
	declaredType := declared.Type()
	var candidates []string
	predicate := isBoolean(exprType)
	if soleValueResult(fn.sig, i) {
		fromFunc := namesFromFunc(fn.name, predicate)
		candidates = append(candidates, fromFunc...)
	}
	fromExpr := namesFromExpr(info, expr)
	candidates = append(candidates, fromExpr...)
	call, isCall := ast.Unparen(expr).(*ast.CallExpr)
	if isCall {
		fromCallee := namesFromCallee(info, call, exprType)
		fromReceiver := receiverNames(info, call, exprType)
		candidates = append(candidates, fromCallee...)
		candidates = append(candidates, fromReceiver...)
	}
	fromType := namesFromType(exprType)
	fromDeclared := namesFromType(declaredType)
	candidates = append(candidates, fromType...)
	candidates = append(candidates, fromDeclared...)
	fallback := fallbackNames(exprType)
	declaredFallback := fallbackNames(declaredType)
	candidates = append(candidates, fallback...)
	candidates = append(candidates, declaredFallback...)
	candidates = append(candidates, initial(exprType), initial(declaredType))
	return candidates
}

// soleValueResult reports whether the i-th result is the function's only result that is
// not an error, so the function's name describes it.
func soleValueResult(sig *types.Signature, i int) bool {
	results := sig.Results()
	values := 0
	for result := range results.Variables() {
		resultType := result.Type()
		if !isError(resultType) {
			values++
		}
	}
	ith := results.At(i)
	ithType := ith.Type()
	sole := values == 1 && !isError(ithType)
	return sole
}
