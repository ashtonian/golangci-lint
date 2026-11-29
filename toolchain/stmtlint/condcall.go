package stmtlint

import (
	"go/ast"
	"go/token"
	"go/types"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/ast/inspector"
)

// work is a call or receive in a condition that belongs on its own line.
type work struct {
	expr ast.Expr
	kind string
	// conditional is true under the right operand of && or ||: the work runs only when the
	// left operand doesn't settle the condition, so it can't run in front of the statement.
	conditional bool
	// before counts the function calls and receives the condition evaluates before this one.
	// Running it in front of the statement keeps the order only when every one of them moves
	// too.
	before int
}

// outOfOrder reports whether a function call or receive that stays in the condition runs
// before some of its work, so moving that work in front of the statement would run it first.
func outOfOrder(works []work) bool {
	for i, w := range works {
		if w.before != i {
			return true
		}
	}
	return false
}

// findWork walks a condition in evaluation order and collects its work. A receive of a value
// that holds a lock isn't work: it can't move.
func findWork(info *types.Info, cond ast.Expr) []work {
	finder := &workFinder{info: info}
	finder.visit(cond, false)
	return finder.found
}

type workFinder struct {
	info  *types.Info
	found []work
	// evaluated counts the function calls and receives the walk has passed in evaluation
	// order.
	evaluated int
}

// visit walks e. conditional is true under the right operand of && or ||, which runs only
// when the left one doesn't settle the result.
func (f *workFinder) visit(expr ast.Expr, conditional bool) {
	switch e := expr.(type) {
	case *ast.ParenExpr:
		f.visit(e.X, conditional)
	case *ast.BinaryExpr:
		f.visit(e.X, conditional)
		shortCircuit := e.Op == token.LAND || e.Op == token.LOR
		f.visit(e.Y, conditional || shortCircuit)
	case *ast.UnaryExpr:
		received := f.info.TypeOf(e)
		switch {
		case e.Op == token.ARROW && holdsLock(received):
			// Receiving it into a variable copies the lock, which vet's copylocks reports,
			// so the receive stays where it is.
			f.visit(e.X, conditional)
			f.evaluated++
		case e.Op == token.ARROW:
			f.record(e, "channel receive", conditional)
		default:
			f.visit(e.X, conditional)
		}
	case *ast.CallExpr:
		if !allowedInCondition(f.info, e) {
			f.record(e, "call", conditional)
			return
		}
		f.visit(e.Fun, conditional)
		for _, arg := range e.Args {
			f.visit(arg, conditional)
		}
		if callsFunction(f.info, e) {
			f.evaluated++
		}
	case *ast.SelectorExpr:
		f.visit(e.X, conditional)
	case *ast.IndexExpr:
		f.visit(e.X, conditional)
		f.visit(e.Index, conditional)
	case *ast.IndexListExpr:
		f.visit(e.X, conditional)
		for _, index := range e.Indices {
			f.visit(index, conditional)
		}
	case *ast.SliceExpr:
		f.visit(e.X, conditional)
		f.visit(e.Low, conditional)
		f.visit(e.High, conditional)
		f.visit(e.Max, conditional)
	case *ast.StarExpr:
		f.visit(e.X, conditional)
	case *ast.TypeAssertExpr:
		f.visit(e.X, conditional)
	case *ast.CompositeLit:
		for _, elt := range e.Elts {
			f.visit(elt, conditional)
		}
	case *ast.KeyValueExpr:
		f.visit(e.Key, conditional)
		f.visit(e.Value, conditional)
	}
	// Names, literals, types and function literals hold no work to move.
}

func (f *workFinder) record(e ast.Expr, kind string, conditional bool) {
	found := work{expr: e, kind: kind, conditional: conditional, before: f.evaluated}
	f.found = append(f.found, found)
	f.evaluated++
}

// allowedInCondition reports whether a condition may make this call directly: a
// conversion, len, cap, a predicate, or a call the compiler evaluates (min(3, 4),
// unsafe.Sizeof(x)).
func allowedInCondition(info *types.Info, call *ast.CallExpr) bool {
	tv := info.Types[call]
	if tv.Value != nil {
		return true
	}
	fun := info.Types[call.Fun]
	if fun.IsType() {
		return true
	}
	builtin := calledBuiltin(info, call)
	if builtin == "len" || builtin == "cap" {
		return true
	}
	result := info.TypeOf(call)
	predicate := isBoolean(result)
	return predicate
}

// callsFunction reports whether a call a condition may make runs a function, whose effects
// order the condition's work around it. A conversion, a builtin such as len and a call the
// compiler evaluates only compute a value from their operands. Work moved in front of the
// statement already runs before the condition reads its plain operands, and gc evaluates
// these the same way, after the calls in the expression.
func callsFunction(info *types.Info, call *ast.CallExpr) bool {
	tv := info.Types[call]
	if tv.Value != nil {
		return false
	}
	fun := info.Types[call.Fun]
	if fun.IsType() {
		return false
	}
	builtin := calledBuiltin(info, call)
	runs := builtin == ""
	return runs
}

// calledBuiltin returns the name of the builtin function call calls, or "".
func calledBuiltin(info *types.Info, call *ast.CallExpr) string {
	id, ok := ast.Unparen(call.Fun).(*ast.Ident)
	if !ok {
		return ""
	}
	builtin, ok := info.Uses[id].(*types.Builtin)
	if !ok {
		return ""
	}
	name := builtin.Name()
	return name
}

// anyConditional reports whether any of a condition's work runs only sometimes.
func anyConditional(works []work) bool {
	for _, w := range works {
		if w.conditional {
			return true
		}
	}
	return false
}

// draftCondition assigns the whole condition to a variable on its own line in front of the
// statement, which then branches on the variable. The assignment keeps every && and ||, so
// each call runs exactly when it ran in the condition.
func (fp *filePlanner) draftCondition(d *draft, s site, cur inspector.Cursor, cond ast.Expr) string {
	condType := fp.info.TypeOf(cond)
	declaredType := types.Default(condType)
	condEnd := cond.End()
	name, assigned, reason := fp.conditionTarget(d, s, cur, cond, declaredType, condEnd)
	if reason != "" {
		return reason
	}
	op := " := "
	if assigned {
		op = " = "
	}
	condText := fp.src.textRenamed(cond, fp.info, d.renames)
	d.lines = append(d.lines, name+op+condText)
	condPos := cond.Pos()
	replace := analysis.TextEdit{Pos: condPos, End: condEnd, NewText: []byte(name)}
	d.edits = append(d.edits, replace)
	moved := span{start: condPos, end: condEnd}
	d.spans = append(d.spans, moved)
	return ""
}

// conditionTarget names a whole condition of type t: for a bool, the first of
// boolConditionNames that is free here, or that an earlier fix declared and whose value is
// dead, assigned; for any other type, a name from its call or type. It never reuses a
// variable the source declares, which would give that variable a second meaning.
func (fp *filePlanner) conditionTarget(d *draft, s site, cur inspector.Cursor, cond ast.Expr, t types.Type, readEnd token.Pos) (name string, assigned bool, declined string) {
	var candidates []string
	boolean := isBoolean(t)
	if boolean {
		stmt := cur.Node()
		candidates = boolConditionNames(fp.info, stmt, cond)
	} else {
		candidates = conditionCandidates(fp.info, cond)
	}
	names := fp.newNamer(s, d)
	for _, candidate := range candidates {
		if candidate == "" || d.taken[candidate] {
			continue
		}
		bound := fp.bindingFor(s, cur, candidate, t, nil)
		switch {
		case bound.kind == targetAssign && bound.planned != nil:
			d.taken[candidate] = true
			d.reuse(bound.planned, readEnd)
			return candidate, true, ""
		case bound.kind == targetFresh && names.free(candidate):
			d.taken[candidate] = true
			fresh := &plannedVar{name: candidate, typ: t, scope: s.scope, pos: s.pos, fn: s.fn.body, lastRead: readEnd}
			d.declares = append(d.declares, fresh)
			return candidate, false, ""
		}
	}
	return "", false, declinedNoName
}

// draftWork moves the condition's work, in evaluation order, for as long as each piece can
// move: everything evaluated before it moves too, and it gets a name. It returns how many
// pieces move. None of the work is conditional or out of order: such a condition moves
// whole.
func (fp *filePlanner) draftWork(d *draft, s site, cur inspector.Cursor, cond ast.Expr, works []work, findings []*finding) int {
	moved := 0
	for i, w := range works {
		f := findings[i]
		if w.before != moved {
			f.declined = declinedOrder
			continue
		}
		reason := fp.draftOneWork(d, s, cur, cond, w)
		if reason != "" {
			f.declined = reason
			continue
		}
		moved++
	}
	return moved
}

func (fp *filePlanner) draftOneWork(d *draft, s site, cur inspector.Cursor, cond ast.Expr, w work) string {
	t := fp.info.TypeOf(w.expr)
	exprEnd := w.expr.End()
	name := ""
	op := " := "
	if isError(t) {
		target, assigned, reason := fp.errWork(d, s, cur, t, exprEnd)
		if reason != "" {
			named, ok := fp.callErrName(d, s, cur, w.expr)
			if !ok {
				return reason
			}
			target, assigned = named.name, named.assigns()
			switch {
			case named.planned != nil:
				d.reuse(named.planned, exprEnd)
			case named.existing == nil:
				pv := &plannedVar{name: target, typ: t, scope: s.scope, pos: s.pos, fn: s.fn.body, lastRead: exprEnd}
				d.declares = append(d.declares, pv)
			}
		}
		name = target
		if assigned {
			op = " = "
		}
	} else {
		var candidates []string
		partner := testPartner(cond, w.expr)
		if partner != "" {
			candidates = append(candidates, partner)
		}
		fromExpr := conditionCandidates(fp.info, w.expr)
		candidates = append(candidates, fromExpr...)
		exprText := fp.src.text(w.expr)
		picked, ok := fp.pickReread(d, s, cur, t, w.expr, exprText, candidates)
		switch {
		case !ok && noCandidate(candidates):
			return declinedNoCandidate
		case !ok:
			return declinedNoName
		}
		name = picked.name
		switch {
		case picked.planned != nil:
			op = " = "
			d.reuse(picked.planned, exprEnd)
		case picked.existing != nil:
			op = " = "
		default:
			pv := &plannedVar{name: name, typ: t, scope: s.scope, pos: s.pos, fn: s.fn.body, lastRead: exprEnd, source: exprText}
			d.declares = append(d.declares, pv)
		}
	}
	exprText := fp.src.textRenamed(w.expr, fp.info, d.renames)
	d.lines = append(d.lines, name+op+exprText)
	exprPos := w.expr.Pos()
	replace := analysis.TextEdit{Pos: exprPos, End: exprEnd, NewText: []byte(name)}
	d.edits = append(d.edits, replace)
	moved := span{start: exprPos, end: exprEnd}
	d.spans = append(d.spans, moved)
	return ""
}

// testPartner names work the condition compares with got want, and work it compares with want
// got: the names a Go test gives the two sides of a check. It covers comparison operators and
// a method of the other side, as got.Equal(work). Any other work gives "".
func testPartner(cond, e ast.Expr) string {
	partner := ""
	ast.Inspect(cond, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.BinaryExpr:
			if !isComparison(x.Op) {
				break
			}
			left := ast.Unparen(x.X)
			if left == e {
				partner = partnerOf(x.Y)
			}
			right := ast.Unparen(x.Y)
			if right == e {
				partner = partnerOf(x.X)
			}
		case *ast.CallExpr:
			sel, isSel := ast.Unparen(x.Fun).(*ast.SelectorExpr)
			isArg := isSel && len(x.Args) == 1 && ast.Unparen(x.Args[0]) == e
			if isArg {
				partner = partnerOf(sel.X)
			}
		}
		descend := partner == ""
		return descend
	})
	return partner
}

// partnerOf is the name for the other side of a check with e: want for got, got for want.
func partnerOf(e ast.Expr) string {
	id, ok := ast.Unparen(e).(*ast.Ident)
	if !ok {
		return ""
	}
	switch id.Name {
	case "got":
		return "want"
	case "want":
		return "got"
	}
	return ""
}

func isComparison(op token.Token) bool {
	switch op {
	case token.EQL, token.NEQ, token.LSS, token.LEQ, token.GTR, token.GEQ:
		return true
	}
	return false
}

// errWork names an error-valued work err: a new variable when no err is in scope, or an
// err whose value is dead here, assigned. assigned is true for the second.
func (fp *filePlanner) errWork(d *draft, s site, cur inspector.Cursor, t types.Type, readEnd token.Pos) (name string, assigned bool, declined string) {
	const errName = "err"
	if d.taken[errName] {
		return "", false, declinedNoName
	}
	d.taken[errName] = true
	bound := fp.bindingFor(s, cur, errName, t, nil)
	switch bound.kind {
	case targetAssign:
		if bound.planned != nil {
			d.reuse(bound.planned, readEnd)
		}
		return errName, true, ""
	case targetFresh:
		fresh := &plannedVar{name: errName, typ: t, scope: s.scope, pos: s.pos, fn: s.fn.body, lastRead: readEnd}
		d.declares = append(d.declares, fresh)
		return errName, false, ""
	}
	return "", false, bound.declined
}

// targetKind is what a name means for a statement that would put a value of some type in
// it: nothing yet, a variable it can assign, or something it must leave alone.
type targetKind int

const (
	// targetBlocked: the name binds something the statement can't assign.
	targetBlocked targetKind = iota
	// targetFresh: nothing binds the name here, so the statement can declare it.
	targetFresh
	// targetAssign: the name binds a variable of the type whose value is dead here.
	targetAssign
)

type targetBinding struct {
	kind targetKind
	// planned is the planned variable a targetAssign assigns; nil for a source variable.
	planned *plannedVar
	// declined says why a targetBlocked name can't be assigned.
	declined string
}

// bindingFor decides whether a statement at s can put a value of type t in name. It can
// assign a variable its block declared earlier, when the statement doesn't read it and the
// block overwrites it before reading it again; a variable an earlier fix declared, of this
// function, once its last read is behind; or an enclosing block's variable that nothing
// reads from here on. It can declare name when nothing binds it.
//
// returned is the return operand the value comes from, when the statement is a return, and
// nil otherwise. The assignment works it out before it stores, so the variable it reads may
// take its value: `return fmt.Errorf("...: %w", createErr)` becomes `createErr =
// fmt.Errorf("...: %w", createErr)`, as err does.
func (fp *filePlanner) bindingFor(s site, cur inspector.Cursor, name string, t types.Type, returned ast.Expr) targetBinding {
	blocked := targetBinding{kind: targetBlocked, declined: declinedErrLive}
	declared := fp.lookupIn(s.scope, name)
	if declared != nil {
		declaredPos := declared.Pos()
		if declaredPos < s.pos {
			v, isVar := declared.(*types.Var)
			if !isVar {
				return blocked
			}
			usedHere := fp.usedInStatement(v, s, returned)
			reusable := !usedHere && fp.reusableInBlock(v, t, s)
			if !reusable {
				return blocked
			}
			sourceVar := targetBinding{kind: targetAssign}
			return sourceVar
		}
	}
	pv := fp.plannedAt(s.scope, name, s.pos)
	if pv == nil && declared == nil {
		outer := fp.resolve(name, s.scope, s.pos)
		switch {
		case outer.planned != nil:
			pv = outer.planned
		case outer.obj != nil:
			v, isVar := outer.obj.(*types.Var)
			if !isVar {
				notVar := targetBinding{kind: targetBlocked, declined: declinedErrNotVar}
				return notVar
			}
			vType := v.Type()
			reusable := types.Identical(vType, t) && fp.deadFrom(v, s, cur, returned)
			if !reusable {
				return blocked
			}
			sourceVar := targetBinding{kind: targetAssign}
			return sourceVar
		default:
			fresh := targetBinding{kind: targetFresh}
			return fresh
		}
	}
	if pv == nil || !fp.plannedReusable(pv, s, t) {
		return blocked
	}
	planned := targetBinding{kind: targetAssign, planned: pv}
	return planned
}

// reread is a variable a fix can assign a value instead of declaring a variable of its own.
// existing is the source variable, nil for a planned one.
type reread struct {
	name     string
	existing *types.Var
	planned  *plannedVar
}

// pickReread returns the name a fix gives a value of type t that exprText computes: the
// first candidate that is free, or that names a variable already holding a reading of the
// same thing whose value is dead here, which the fix then assigns. A second check of a
// counter reads `putCount = m.PutCount.Load()` rather than taking a lesser name for the same
// value. The same thing is the same expression; for got and want, the side of a test's
// check; and for an error named after an operation (unmarshalErr), that operation's error.
func (fp *filePlanner) pickReread(d *draft, s site, cur inspector.Cursor, t types.Type, expr ast.Expr, exprText string, candidates []string) (reread, bool) {
	var none reread
	names := fp.newNamer(s, d)
	returned := returnedOperand(s, expr)
	for _, name := range candidates {
		if name == "" || d.taken[name] {
			continue
		}
		if names.free(name) {
			d.taken[name] = true
			fresh := reread{name: name}
			return fresh, true
		}
		found, ok := fp.rereadOf(s, cur, name, t, returned, exprText)
		if ok {
			d.taken[name] = true
			return found, true
		}
	}
	return none, false
}

// rereadOf returns the variable name refers to at s when a statement there can assign it a
// value of type t and every value it holds reads what exprText reads. returned is as for
// bindingFor.
func (fp *filePlanner) rereadOf(s site, cur inspector.Cursor, name string, t types.Type, returned ast.Expr, exprText string) (reread, bool) {
	var none reread
	bound := fp.bindingFor(s, cur, name, t, returned)
	if bound.kind != targetAssign {
		return none, false
	}
	partner := name == "got" || name == "want"
	operation := isError(t) && strings.HasSuffix(name, "Err")
	if bound.planned != nil {
		pv := bound.planned
		same := operation || pv.source != "" && (partner || pv.source == exprText)
		if !same {
			return none, false
		}
		found := reread{name: name, planned: pv}
		return found, true
	}
	visible := fp.resolve(name, s.scope, s.pos)
	v, isVar := visible.obj.(*types.Var)
	if !isVar || fp.index.addressed[v] {
		return none, false
	}
	same := partner || operation || fp.index.holdsOnly(v, exprText, fp.src.text)
	if !same {
		return none, false
	}
	found := reread{name: name, existing: v}
	return found, true
}

// conditionCandidates are the names to try for work moved out of a condition, best first.
func conditionCandidates(info *types.Info, e ast.Expr) []string {
	t := info.TypeOf(e)
	var candidates []string
	call, isCall := e.(*ast.CallExpr)
	if isCall {
		callee := namesFromCallee(info, call, t)
		candidates = append(candidates, callee...)
	}
	exprNames := namesFromExpr(info, e)
	candidates = append(candidates, exprNames...)
	if isCall {
		receiver := receiverNames(info, call, t)
		candidates = append(candidates, receiver...)
	}
	typeNames := namesFromType(t)
	candidates = append(candidates, typeNames...)
	fallback := fallbackNames(t)
	candidates = append(candidates, fallback...)
	first := initial(t)
	candidates = append(candidates, first)
	return candidates
}
