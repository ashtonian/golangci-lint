package stmtlint

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/ast/inspector"
)

// draftInit moves the init clause onto its own line in front of the statement. It declines
// where the move could change what runs or what a name refers to.
func (fp *filePlanner) draftInit(d *draft, s site, cur inspector.Cursor, h header) string {
	initEnd := h.init.End()
	if fp.src.hasComment(initEnd, h.next) {
		return declinedComment
	}
	initText := fp.src.text(h.init)
	assign, isAssign := h.init.(*ast.AssignStmt)
	if isAssign && assign.Tok == token.DEFINE {
		assignOnly, reason := fp.bindInit(d, s, cur, assign)
		if reason != "" {
			return reason
		}
		initText = fp.src.textRenamed(h.init, fp.info, d.renames)
		if assignOnly {
			// A rename can change the left side's length, so the token is found in the
			// renamed text: the first := there, as the left side holds only names.
			tokOffset := strings.Index(initText, ":=")
			initText = initText[:tokOffset] + "=" + initText[tokOffset+len(":="):]
		}
	}
	d.lines = append(d.lines, initText)
	initPos := h.init.Pos()
	remove := analysis.TextEdit{Pos: initPos, End: h.next}
	d.edits = append(d.edits, remove)
	moved := span{start: initPos, end: initEnd}
	d.spans = append(d.spans, moved)
	return ""
}

// bindKind is how one name a hoisted init clause declares lands in front of the statement.
type bindKind int

const (
	// bindNew declares a variable in the block.
	bindNew bindKind = iota
	// bindReuse assigns a variable the block already has: declared earlier in the source,
	// or by an earlier fix.
	bindReuse
	// bindReuseOuter assigns an enclosing block's variable whose value is dead here. A short
	// variable declaration can't assign an outer variable, so this holds only when the
	// clause declares nothing new and becomes an assignment.
	bindReuseOuter
	// bindMerge declares a variable that a later declaration in the block then reuses.
	bindMerge
	// bindRename declares a variable under a fresh name, because the clause's own name
	// can't land in the block: the block's variable of that name is still read, or a later
	// statement refers to it. Every use in the statement takes the fresh name.
	bindRename
)

type initName struct {
	id *ast.Ident
	// lhs is the name's index in the clause's left-hand side.
	lhs     int
	inner   *types.Var
	kind    bindKind
	planned *plannedVar
	// later is the later declaration a bindMerge name runs ahead of, and laterID its name
	// there.
	later   *ast.AssignStmt
	laterID *ast.Ident
	// blocked says why the clause's own name can't land in the block, for a bindRename name
	// that finds no fresh one; rename is the name it takes instead.
	blocked string
	rename  string
	// source is the text of the clause's one value when the variable holds nothing else.
	source string
}

// removesDeclaration reports whether the fix leaves no declaration of the clause's name: it
// moves under a fresh one, or the clause assigns the existing variable. An else-if's clause
// lands in an else block of its own, where a clause that still declares a name declares
// every name it lists.
func (n initName) removesDeclaration(elseIf, declaresNew bool) bool {
	if n.rename != "" {
		return true
	}
	reuse := n.kind == bindReuse || n.kind == bindReuseOuter
	if !reuse {
		return false
	}
	assigned := !elseIf || !declaresNew
	return assigned
}

// bindInit decides, for each name the clause declares, how the name lands in the block, and
// records it in the draft. assignOnly is true when every name assigns an existing
// variable, so the clause becomes an assignment.
func (fp *filePlanner) bindInit(d *draft, s site, cur inspector.Cursor, assign *ast.AssignStmt) (assignOnly bool, declined string) {
	var names []initName
	for i, lhs := range assign.Lhs {
		id, ok := lhs.(*ast.Ident)
		if !ok || id.Name == "_" {
			continue
		}
		name, reason := fp.classifyInitName(s, cur, id)
		if reason != "" {
			return false, reason
		}
		name.lhs = i
		single := len(assign.Lhs) == 1 && len(assign.Rhs) == 1
		if single {
			valueText := fp.src.text(assign.Rhs[0])
			if fp.index.holdsOnly(name.inner, valueText, fp.src.text) {
				name.source = valueText
			}
		}
		if name.kind == bindRename {
			reason := fp.renameInit(d, s, cur, assign, name.lhs, &name)
			if reason != "" {
				return false, reason
			}
		}
		names = append(names, name)
	}
	declaresNew := false
	for _, name := range names {
		if name.kind == bindNew || name.kind == bindMerge || name.kind == bindRename {
			declaresNew = true
		}
	}
	for i := range names {
		name := &names[i]
		if name.kind == bindReuseOuter && declaresNew {
			// The clause stays a declaration, so keeping this name would declare it in the
			// block too and hide the outer variable: it takes a fresh name instead.
			blocked := declinedShadows + name.id.Name
			*name = name.renamed(blocked)
			reason := fp.renameInit(d, s, cur, assign, name.lhs, name)
			if reason != "" {
				return false, reason
			}
		}
		fp.applyInitName(d, s, *name)
		removed := name.removesDeclaration(s.elseIf, declaresNew)
		if removed {
			d.undeclares = append(d.undeclares, name.inner)
		}
	}
	assignOnly = !declaresNew && len(names) > 0
	return assignOnly, ""
}

// renameInit gives the i-th name of a clause whose own name can't land in the block another
// name: a free one, or for a clause of one name and one value, a variable already holding a
// reading of the same thing whose value is dead (pickReread), which the clause then
// assigns.
func (fp *filePlanner) renameInit(d *draft, s site, cur inspector.Cursor, assign *ast.AssignStmt, i int, name *initName) string {
	candidates := initNameCandidates(fp.info, fp.pkg, assign, i, name.inner)
	single := len(assign.Lhs) == 1 && len(assign.Rhs) == 1
	innerObservable := fp.index.observable(name.inner)
	if !single || innerObservable {
		namer := fp.newNamer(s, d)
		fresh, found := namer.pick(candidates...)
		if !found {
			return name.blocked
		}
		name.rename = fresh
		d.rename(name.inner, fresh)
		return ""
	}
	innerType := name.inner.Type()
	valueText := fp.src.text(assign.Rhs[0])
	picked, found := fp.pickReread(d, s, cur, innerType, assign.Rhs[0], valueText, candidates)
	if !found {
		return name.blocked
	}
	name.rename = picked.name
	d.rename(name.inner, picked.name)
	if picked.existing != nil || picked.planned != nil {
		name.kind = bindReuse
		name.planned = picked.planned
	}
	return ""
}

func (fp *filePlanner) applyInitName(d *draft, s site, name initName) {
	declaredName := name.id.Name
	if name.rename != "" {
		declaredName = name.rename
	}
	d.taken[declaredName] = true
	lastUse := fp.index.lastUse(name.inner)
	switch name.kind {
	case bindNew, bindMerge, bindRename:
		pv := &plannedVar{
			name:       declaredName,
			typ:        name.inner.Type(),
			scope:      s.scope,
			pos:        s.pos,
			fn:         s.fn.body,
			lastRead:   lastUse,
			observable: fp.index.observable(name.inner),
			source:     name.source,
			inner:      name.inner,
		}
		d.declares = append(d.declares, pv)
		if name.kind == bindMerge {
			m := merge{assign: name.later, id: name.laterID}
			d.merges = append(d.merges, m)
		}
	case bindReuse, bindReuseOuter:
		if name.planned != nil {
			d.reuse(name.planned, lastUse)
		}
	}
}

// classifyInitName decides how one name of the clause lands in the block once the clause
// moves out of the header, whose scope held it until now.
func (fp *filePlanner) classifyInitName(s site, cur inspector.Cursor, id *ast.Ident) (initName, string) {
	var none initName
	inner, isVar := fp.info.Defs[id].(*types.Var)
	if !isVar {
		return none, declinedNoScope
	}
	name := id.Name
	innerType := inner.Type()
	innerObservable := fp.index.observable(inner)
	found := initName{id: id, inner: inner}
	declared := fp.lookupIn(s.scope, name)
	if declared != nil {
		declaredPos := declared.Pos()
		if declaredPos < s.pos {
			// The block declared the name earlier: assign that variable, while its value is
			// dead from here on.
			reusable := !innerObservable && fp.reusableInBlock(declared, innerType, s)
			if !reusable {
				reason := declinedLive + name
				renamed := found.renamed(reason)
				return renamed, ""
			}
			found.kind = bindReuse
			return found, ""
		}
		// The block declares the name later. An earlier fix may already run a variable
		// ahead of that declaration; otherwise this one does.
		pv := fp.plannedAt(s.scope, name, s.pos)
		if pv != nil {
			reusable := !innerObservable && fp.plannedReusable(pv, s, innerType)
			if !reusable {
				reason := declinedCollides + name
				renamed := found.renamed(reason)
				return renamed, ""
			}
			found.kind = bindReuse
			found.planned = pv
			return found, ""
		}
		later, laterID := laterDeclaration(fp.info, s, declared)
		laterVar, isVar := declared.(*types.Var)
		mergeable := later != nil && isVar && !innerObservable && !fp.index.observable(laterVar) && types.Identical(laterVar.Type(), innerType)
		if !mergeable {
			reason := declinedRedeclared + name
			renamed := found.renamed(reason)
			return renamed, ""
		}
		reason := fp.shadowReason(s, name, later, laterID)
		if reason != "" {
			renamed := found.renamed(reason)
			return renamed, ""
		}
		found.kind = bindMerge
		found.later = later
		found.laterID = laterID
		return found, ""
	}
	pv := fp.plannedAt(s.scope, name, s.pos)
	if pv != nil {
		reusable := !innerObservable && fp.plannedReusable(pv, s, innerType)
		if !reusable {
			reason := declinedCollides + name
			renamed := found.renamed(reason)
			return renamed, ""
		}
		found.kind = bindReuse
		found.planned = pv
		return found, ""
	}
	outer := fp.resolve(name, s.scope, s.pos)
	switch {
	case outer.planned != nil:
		reusable := !innerObservable && fp.plannedReusable(outer.planned, s, innerType)
		if reusable {
			found.kind = bindReuseOuter
			found.planned = outer.planned
			return found, ""
		}
	case outer.obj != nil:
		v, isOuterVar := outer.obj.(*types.Var)
		if !isOuterVar || innerObservable {
			break
		}
		outerType := v.Type()
		reusable := types.Identical(outerType, innerType) && fp.deadFrom(v, s, cur, nil)
		if reusable {
			found.kind = bindReuseOuter
			return found, ""
		}
	}
	reason := fp.shadowReason(s, name, nil, nil)
	if reason != "" {
		renamed := found.renamed(reason)
		return renamed, ""
	}
	found.kind = bindNew
	return found, ""
}

// renamed is n declared under a fresh name, with blocked as the reason its own name can't
// land in the block when no fresh name is free.
func (n initName) renamed(blocked string) initName {
	n.kind = bindRename
	n.blocked = blocked
	n.planned = nil
	return n
}

// initNameCandidates are the names to try for the i-th name an init clause declares when
// its own can't move with it: for an error, its call's (readFileErr); otherwise what its
// value reads, the function it calls and its receiver, its own name qualified by what the
// clause reads (ownNames), and its type. pkg is the package being analysed.
func initNameCandidates(info *types.Info, pkg *types.Package, assign *ast.AssignStmt, i int, v *types.Var) []string {
	t := v.Type()
	paired := len(assign.Rhs) == len(assign.Lhs)
	value := assign.Rhs[0]
	if paired {
		value = assign.Rhs[i]
	}
	var candidates []string
	if isError(t) {
		fromCall := errorNames(info, pkg, value)
		candidates = append(candidates, fromCall...)
	}
	if paired || i == 0 {
		fromExpr := namesFromExpr(info, value)
		candidates = append(candidates, fromExpr...)
		call, isCall := ast.Unparen(value).(*ast.CallExpr)
		if isCall && !isError(t) {
			fromCallee := namesFromCallee(info, call, t)
			fromReceiver := receiverNames(info, call, t)
			candidates = append(candidates, fromCallee...)
			candidates = append(candidates, fromReceiver...)
		}
	}
	if !isError(t) {
		own := ownNames(info, assign, i, v.Name())
		candidates = append(candidates, own...)
	}
	fromType := namesFromType(t)
	candidates = append(candidates, fromType...)
	fallback := fallbackNames(t)
	candidates = append(candidates, fallback...)
	first := initial(t)
	candidates = append(candidates, first)
	return candidates
}

// ownNames qualify a clause variable's own name with what the clause reads, for when the name
// can't move with it: got and want for iouring.FeatFlagMinTimeout give gotMinTimeout and
// wantMinTimeout, ok for m[KeyData] dataOK, and count for calls.Load() callsCount. A value
// that reads nothing nameable takes the subject of the clause's other values. A one-letter
// name says nothing worth keeping, so it gives none.
func ownNames(info *types.Info, assign *ast.AssignStmt, i int, own string) []string {
	if len(own) < 2 {
		return nil
	}
	subject := clauseSubject(info, assign, i)
	var names []string
	for _, tail := range subjectTails(subject) {
		var parts []string
		switch {
		case own == "ok":
			parts = slices.Concat(tail, []string{"OK"})
		case isRoleName(own):
			parts = slices.Concat([]string{own}, tail)
		default:
			parts = slices.Concat(tail, []string{own})
		}
		name := camel(parts)
		if name != own {
			names = append(names, name)
		}
	}
	return names
}

// clauseSubject are the words naming what the clause's i-th value reads, or, when it reads
// nothing nameable (uint32(1<<15)), what its first other value does.
func clauseSubject(info *types.Info, assign *ast.AssignStmt, i int) []string {
	paired := len(assign.Rhs) == len(assign.Lhs)
	if paired {
		subject := subjectWords(info, assign.Rhs[i])
		if len(subject) > 0 {
			return subject
		}
	}
	for _, value := range assign.Rhs {
		subject := subjectWords(info, value)
		if len(subject) > 0 {
			return subject
		}
	}
	return nil
}

// subjectTails are the endings of a subject to qualify a name with: the two-word ending
// first, then the last word, then the longer ones. FeatFlagMinTimeout gives MinTimeout,
// Timeout, FlagMinTimeout and FeatFlagMinTimeout. Vague endings are left out.
func subjectTails(parts []string) [][]string {
	n := len(parts)
	var starts []int
	if n >= 2 {
		starts = append(starts, n-2)
	}
	if n >= 1 {
		starts = append(starts, n-1)
	}
	for start := n - 3; start >= 0; start-- {
		starts = append(starts, start)
	}
	var endings [][]string
	for _, start := range starts {
		ending := parts[start:]
		name := lowerCamel(ending)
		if isVague(name) {
			continue
		}
		endings = append(endings, ending)
	}
	return endings
}

// isRoleName reports whether a variable's name says what role its value plays in a check or
// an update, so a qualifier follows it: gotMinTimeout, prevState.
func isRoleName(name string) bool {
	switch name {
	case "got", "want", "have", "expected", "actual", "old", "new", "prev", "next", "cur",
		"orig", "last", "first":
		return true
	}
	return false
}

// reusableInBlock reports whether a statement at s can assign declared, a variable its own
// block declared earlier, instead of declaring one of type t: the types match, no closure
// holds it, it isn't a named result, the statements after this one assign it before they
// read it, and assigning it draws no report the code doesn't get now (assignReported).
func (fp *filePlanner) reusableInBlock(declared types.Object, t types.Type, s site) bool {
	block, isVar := declared.(*types.Var)
	if !isVar {
		return false
	}
	blockType := block.Type()
	reusable := types.Identical(blockType, t) && !s.fn.isResult(block) && !fp.index.observable(block) &&
		overwrittenBeforeRead(fp.info, s.anchor, block) && !fp.assignReported(block, s)
	return reusable
}

// shadowReason says why declaring the clause's own name in front of the statement would
// shadow another declaration, or returns "". In the header the name's scope ended
// with the statement; in the block it runs on, so the declaration would hide any
// declaration of the name visible there, other than the language's own, and a declaration
// of the name nested in a later statement would hide it. Only a later statement up to
// where the name was already bound counts: the end of later, the declaration the hoisted
// one merges with, or else of the block. Past that point a nested declaration hid the
// block's own variable already. A nested header's init clause doesn't count either: its
// own fix moves it and assigns or renames it rather than hide this one.
func (fp *filePlanner) shadowReason(s site, name string, later *ast.AssignStmt, laterID *ast.Ident) string {
	outer := fp.resolve(name, s.scope, s.pos)
	hides := outer.planned != nil
	if outer.obj != nil {
		hides = outer.obj.Parent() != types.Universe
	}
	if hides {
		reason := declinedShadows + name
		return reason
	}
	stmtEnd := s.anchor.Node().End()
	if later == nil {
		hidden := fp.index.stayingWithin(name, stmtEnd, s.listEnd)
		if hidden {
			reason := declinedShadowed + name
			return reason
		}
		return ""
	}
	laterPos := laterID.Pos()
	laterEnd := later.End()
	hiddenBefore := fp.index.stayingWithin(name, stmtEnd, laterPos)
	hiddenInLater := fp.index.stayingWithin(name, laterPos+1, laterEnd)
	if hiddenBefore || hiddenInLater {
		reason := declinedShadowed + name
		return reason
	}
	return ""
}

// laterDeclaration finds the short variable declaration, after the statement in its block,
// that declares obj.
func laterDeclaration(info *types.Info, s site, obj types.Object) (*ast.AssignStmt, *ast.Ident) {
	for next, ok := s.anchor.NextSibling(); ok; next, ok = next.NextSibling() {
		assign, isAssign := next.Node().(*ast.AssignStmt)
		if !isAssign || assign.Tok != token.DEFINE {
			continue
		}
		for _, lhs := range assign.Lhs {
			id, isIdent := lhs.(*ast.Ident)
			if isIdent && info.Defs[id] == obj {
				return assign, id
			}
		}
	}
	return nil, nil
}

// overwrittenBeforeRead reports whether v's current value is dead after cur's statement:
// the statements after it, in order, assign v unconditionally before anything reads it, or
// the block ends first. v is declared in this block, so its life ends with the block.
func overwrittenBeforeRead(info *types.Info, cur inspector.Cursor, v *types.Var) bool {
	for next, ok := cur.NextSibling(); ok; next, ok = next.NextSibling() {
		node := next.Node()
		if assigns(info, node, v) {
			return true
		}
		if refersTo(info, node, v) {
			return false
		}
	}
	return true
}

// assigns reports whether n is an assignment to v whose right-hand side doesn't read v.
func assigns(info *types.Info, n ast.Node, v *types.Var) bool {
	assign, ok := n.(*ast.AssignStmt)
	if !ok {
		return false
	}
	for _, rhs := range assign.Rhs {
		if refersTo(info, rhs, v) {
			return false
		}
	}
	for _, lhs := range assign.Lhs {
		id, isIdent := lhs.(*ast.Ident)
		if isIdent && info.Uses[id] == v {
			return true
		}
	}
	return false
}
