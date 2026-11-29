package stmtlint

import (
	"cmp"
	"go/ast"
	"go/token"
	"go/types"
	"math"
	"slices"
)

// index holds what the planner asks about every object of a package, computed once so each
// question is a lookup or a binary search rather than a walk of the function.
type index struct {
	// uses holds, for each object, the positions of the identifiers that refer to it, sorted.
	uses map[types.Object][]token.Pos
	// captured holds the variables a function literal refers to from outside it.
	captured map[types.Object]bool
	// defs holds, by name, the positions where the package declares a local name, sorted.
	defs map[string][]token.Pos
	// staying holds the positions in defs that no fix moves: all but the names an if or
	// switch header's init clause declares, which headerinit moves out of the header and
	// binds there without shadowing. Sorted.
	staying map[string][]token.Pos
	// sources holds, for each variable, the expressions its declaration and its plain
	// assignments give it. mixed holds the variables something else sets as well: an
	// increment, a range clause, an operator assignment or a multi-value assignment.
	sources map[*types.Var][]ast.Expr
	mixed   map[*types.Var]bool
	// addressed holds the variables whose address is taken, with & or by calling a pointer
	// method, so a read through a pointer may see what a later assignment stores.
	addressed map[*types.Var]bool
	// declared holds, by name, the variables a short variable declaration or a var
	// declaration declares, the declarations vet's shadow checks, init clauses included:
	// headerinit moves an else-if's clause into a block of its own and leaves a clause it
	// declines in place, and either way the declaration stays nested. Sorted by position.
	declared map[string][]*types.Var
}

func newIndex(info *types.Info, files []*ast.File) *index {
	uses := make(map[types.Object][]token.Pos)
	for id, obj := range info.Uses {
		uses[obj] = append(uses[obj], id.Pos())
	}
	for _, positions := range uses {
		slices.Sort(positions)
	}
	captured := make(map[types.Object]bool)
	values := &valueSources{
		info:      info,
		sources:   make(map[*types.Var][]ast.Expr),
		mixed:     make(map[*types.Var]bool),
		addressed: make(map[*types.Var]bool),
	}
	headerNames := make(map[*ast.Ident]bool)
	declared := make(map[string][]*types.Var)
	for _, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.FuncLit)
			if ok {
				markCaptured(info, lit, captured)
			}
			values.record(n)
			markHeaderNames(n, headerNames)
			recordDeclared(info, n, declared)
			return true
		})
	}
	for _, vars := range declared {
		slices.SortFunc(vars, byDeclaration)
	}
	defs := make(map[string][]token.Pos)
	staying := make(map[string][]token.Pos)
	for id, obj := range info.Defs {
		if obj == nil {
			continue
		}
		// Fields and methods have no scope, and package-level names are no local's to
		// shadow.
		parent := obj.Parent()
		if parent == nil {
			continue
		}
		outer := parent.Parent()
		if outer == types.Universe {
			continue
		}
		defs[id.Name] = append(defs[id.Name], id.Pos())
		if !headerNames[id] {
			staying[id.Name] = append(staying[id.Name], id.Pos())
		}
	}
	for _, positions := range defs {
		slices.Sort(positions)
	}
	for _, positions := range staying {
		slices.Sort(positions)
	}
	idx := &index{
		uses:      uses,
		captured:  captured,
		defs:      defs,
		staying:   staying,
		sources:   values.sources,
		mixed:     values.mixed,
		addressed: values.addressed,
		declared:  declared,
	}
	return idx
}

// recordDeclared adds the variables n declares, when n is a short variable declaration or a
// var declaration, to declared by name.
func recordDeclared(info *types.Info, n ast.Node, declared map[string][]*types.Var) {
	var ids []*ast.Ident
	switch decl := n.(type) {
	case *ast.AssignStmt:
		if decl.Tok != token.DEFINE {
			return
		}
		for _, lhs := range decl.Lhs {
			id, isIdent := lhs.(*ast.Ident)
			if isIdent {
				ids = append(ids, id)
			}
		}
	case *ast.ValueSpec:
		ids = decl.Names
	}
	for _, id := range ids {
		v, isVar := info.Defs[id].(*types.Var)
		if isVar {
			declared[id.Name] = append(declared[id.Name], v)
		}
	}
}

func byDeclaration(a, b *types.Var) int {
	order := cmp.Compare(a.Pos(), b.Pos())
	return order
}

// valueSources collects what sets each variable and whose address is taken, for the
// index's sources, mixed and addressed.
type valueSources struct {
	info      *types.Info
	sources   map[*types.Var][]ast.Expr
	mixed     map[*types.Var]bool
	addressed map[*types.Var]bool
}

func (vs *valueSources) record(n ast.Node) {
	switch x := n.(type) {
	case *ast.AssignStmt:
		plain := x.Tok == token.DEFINE || x.Tok == token.ASSIGN
		paired := plain && len(x.Lhs) == len(x.Rhs)
		for i, lhs := range x.Lhs {
			if !paired {
				vs.markMixed(lhs)
				continue
			}
			vs.add(lhs, x.Rhs[i])
		}
	case *ast.ValueSpec:
		paired := len(x.Names) == len(x.Values)
		for i, id := range x.Names {
			if !paired {
				vs.markMixed(id)
				continue
			}
			vs.add(id, x.Values[i])
		}
	case *ast.IncDecStmt:
		vs.markMixed(x.X)
	case *ast.RangeStmt:
		vs.markMixed(x.Key)
		vs.markMixed(x.Value)
	case *ast.UnaryExpr:
		if x.Op == token.AND {
			vs.markAddressed(x.X)
		}
	case *ast.SliceExpr:
		// Slicing an array retains a reference to the variable's inline storage.
		vs.markIndexedStorage(x.X)
	case *ast.SelectorExpr:
		if vs.takesAddress(x) {
			vs.markAddressed(x.X)
		}
	}
}

// takesAddress reports whether x is a pointer method of a variable that isn't a pointer,
// which Go calls on the variable's address.
func (vs *valueSources) takesAddress(x *ast.SelectorExpr) bool {
	selection := vs.info.Selections[x]
	notMethod := selection == nil || selection.Kind() != types.MethodVal
	if notMethod {
		return false
	}
	method, isFunc := selection.Obj().(*types.Func)
	if !isFunc {
		return false
	}
	recv := method.Signature().Recv()
	recvType := recv.Type()
	_, pointerRecv := recvType.(*types.Pointer)
	operandType := vs.info.TypeOf(x.X)
	_, pointerOperand := operandType.Underlying().(*types.Pointer)
	takes := pointerRecv && !pointerOperand
	return takes
}

func (vs *valueSources) variable(e ast.Expr) *types.Var {
	id, ok := ast.Unparen(e).(*ast.Ident)
	if !ok {
		return nil
	}
	obj := vs.info.ObjectOf(id)
	v, isVar := obj.(*types.Var)
	if !isVar {
		return nil
	}
	return v
}

func (vs *valueSources) add(lhs, rhs ast.Expr) {
	v := vs.variable(lhs)
	if v == nil {
		return
	}
	vs.sources[v] = append(vs.sources[v], rhs)
}

func (vs *valueSources) markMixed(e ast.Expr) {
	if e == nil {
		return
	}
	v := vs.variable(e)
	if v == nil {
		return
	}
	vs.mixed[v] = true
}

// markAddressed follows inline fields and array elements to the variable that owns them.
// Reassigning a pointer or slice descriptor does not overwrite its pointee or backing array.
func (vs *valueSources) markAddressed(e ast.Expr) {
	switch x := ast.Unparen(e).(type) {
	case *ast.Ident:
		v := vs.variable(x)
		if v != nil {
			vs.addressed[v] = true
		}
	case *ast.SelectorExpr:
		receiver := vs.info.TypeOf(x.X)
		if receiver == nil {
			return
		}
		_, throughPointer := receiver.Underlying().(*types.Pointer)
		if !throughPointer {
			vs.markAddressed(x.X)
		}
	case *ast.IndexExpr:
		vs.markIndexedStorage(x.X)
	}
}

func (vs *valueSources) markIndexedStorage(e ast.Expr) {
	t := vs.info.TypeOf(e)
	if t == nil {
		return
	}
	switch types.Unalias(t).(type) {
	case *types.TypeParam:
		vs.markAddressed(e)
	default:
		_, array := t.Underlying().(*types.Array)
		if array {
			vs.markAddressed(e)
		}
	}
}

// observable reports whether another expression can still observe the variable's storage
// after its last direct read.
func (x *index) observable(v *types.Var) bool {
	observable := x.captured[v] || x.addressed[v]
	return observable
}

// markHeaderNames records the names the init clause of an if or switch header n declares.
func markHeaderNames(n ast.Node, names map[*ast.Ident]bool) {
	var init ast.Stmt
	switch header := n.(type) {
	case *ast.IfStmt:
		init = header.Init
	case *ast.SwitchStmt:
		init = header.Init
	case *ast.TypeSwitchStmt:
		init = header.Init
	}
	assign, isAssign := init.(*ast.AssignStmt)
	if !isAssign || assign.Tok != token.DEFINE {
		return
	}
	for _, lhs := range assign.Lhs {
		id, isIdent := lhs.(*ast.Ident)
		if isIdent {
			names[id] = true
		}
	}
}

// markCaptured records the variables lit's body refers to that are declared outside lit.
func markCaptured(info *types.Info, lit *ast.FuncLit, captured map[types.Object]bool) {
	litStart := lit.Pos()
	litEnd := lit.End()
	ast.Inspect(lit.Body, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		v, isVar := info.Uses[id].(*types.Var)
		if !isVar {
			return true
		}
		declared := v.Pos()
		if declared < litStart || declared >= litEnd {
			captured[v] = true
		}
		return true
	})
}

// usedWithin reports whether an identifier in [start, end) refers to obj.
func (x *index) usedWithin(obj types.Object, start, end token.Pos) bool {
	positions := x.uses[obj]
	within := anyWithin(positions, start, end)
	return within
}

// usedFrom reports whether an identifier at or after start refers to obj.
func (x *index) usedFrom(obj types.Object, start token.Pos) bool {
	used := x.usedWithin(obj, start, token.Pos(math.MaxInt))
	return used
}

// holdsOnly reports whether every value v has held comes from an expression whose text is
// want: its declaration and each plain assignment, with nothing else setting it and no
// pointer to it.
func (x *index) holdsOnly(v *types.Var, want string, text func(ast.Node) string) bool {
	sources := x.sources[v]
	if x.mixed[v] || x.addressed[v] || len(sources) == 0 {
		return false
	}
	for _, source := range sources {
		got := text(source)
		if got != want {
			return false
		}
	}
	return true
}

// lastUse returns the position of the last identifier that refers to obj, or NoPos.
func (x *index) lastUse(obj types.Object) token.Pos {
	positions := x.uses[obj]
	if len(positions) == 0 {
		return token.NoPos
	}
	last := positions[len(positions)-1]
	return last
}

// definedWithin reports whether a local declaration of name lies in [start, end).
func (x *index) definedWithin(name string, start, end token.Pos) bool {
	positions := x.defs[name]
	within := anyWithin(positions, start, end)
	return within
}

// exposesShadow reports whether mentioning v up to end would make vet's shadow report a
// declaration it doesn't report now. vet reports a declaration that hides v only inside v's
// span, from v's declaration to its last mention, and only when the two have the same type.
// A declaration of v's name and type after v's last mention, in a block nested in v's with
// no nearer declaration of the name between, lies outside that span until a later mention
// of v stretches it. A declaration gone reports doesn't count: the fixes remove it.
func (x *index) exposesShadow(v *types.Var, end token.Pos, gone func(*types.Var) bool) bool {
	name := v.Name()
	vType := v.Type()
	spanEnd := max(v.Pos(), x.lastUse(v))
	for _, d := range x.declaredWithin(name, spanEnd+1, end) {
		sameType := types.Identical(d.Type(), vType)
		if !sameType || gone(d) {
			continue
		}
		surrounding := d.Parent().Parent()
		_, hidden := surrounding.LookupParent(name, d.Pos())
		if hidden == v {
			return true
		}
	}
	return false
}

// declaredWithin returns the variables of the given name declared in [start, end), in
// position order (declared).
func (x *index) declaredWithin(name string, start, end token.Pos) []*types.Var {
	vars := x.declared[name]
	from, _ := slices.BinarySearchFunc(vars, start, byPosition)
	to, _ := slices.BinarySearchFunc(vars, end, byPosition)
	if to < from {
		return nil
	}
	found := vars[from:to]
	return found
}

func byPosition(d *types.Var, pos token.Pos) int {
	order := cmp.Compare(d.Pos(), pos)
	return order
}

// stayingWithin reports whether a local declaration of name that no fix moves lies in
// [start, end).
func (x *index) stayingWithin(name string, start, end token.Pos) bool {
	positions := x.staying[name]
	within := anyWithin(positions, start, end)
	return within
}

func anyWithin(sorted []token.Pos, start, end token.Pos) bool {
	i, _ := slices.BinarySearch(sorted, start)
	within := i < len(sorted) && sorted[i] < end
	return within
}
