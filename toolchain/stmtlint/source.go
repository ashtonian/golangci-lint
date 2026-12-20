package stmtlint

import (
	"bytes"
	"cmp"
	"go/ast"
	"go/token"
	"go/types"
	"iter"
	"slices"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/ast/edge"
	"golang.org/x/tools/go/ast/inspector"
)

// source is one file's text, so a fix can copy nodes verbatim, comments and all.
type source struct {
	file    *ast.File
	tokens  *token.File
	content []byte
}

// files yields each non-generated file of the pass with its source.
func files(pass *analysis.Pass, insp *inspector.Inspector) iter.Seq2[inspector.Cursor, *source] {
	seq := func(yield func(inspector.Cursor, *source) bool) {
		for fileCur := range insp.Root().Children() {
			file := fileCur.Node().(*ast.File)
			if ast.IsGenerated(file) {
				continue
			}
			tokens := pass.Fset.File(file.Pos())
			content, err := pass.ReadFile(tokens.Name())
			if err != nil {
				// The driver read this file to parse it; a file it can't read again is
				// left unchecked rather than failing the whole package.
				continue
			}
			src := &source{file: file, tokens: tokens, content: content}
			more := yield(fileCur, src)
			if !more {
				return
			}
		}
	}
	return seq
}

// text returns n's source exactly as written.
func (s *source) text(n ast.Node) string {
	start := s.tokens.Offset(n.Pos())
	end := s.tokens.Offset(n.End())
	text := string(s.content[start:end])
	return text
}

// textRenamed is n's source text with each identifier that declares or uses a variable of
// renames spelled as its new name.
func (s *source) textRenamed(n ast.Node, info *types.Info, renames map[*types.Var]string) string {
	text := s.text(n)
	if len(renames) == 0 {
		return text
	}
	type rename struct {
		offset, length int
		name           string
	}
	var found []rename
	base := s.tokens.Offset(n.Pos())
	ast.Inspect(n, func(node ast.Node) bool {
		id, isIdent := node.(*ast.Ident)
		if !isIdent {
			return true
		}
		obj := info.ObjectOf(id)
		v, isVar := obj.(*types.Var)
		if !isVar {
			return true
		}
		name, renamed := renames[v]
		if renamed {
			offset := s.tokens.Offset(id.Pos()) - base
			found = append(found, rename{offset: offset, length: len(id.Name), name: name})
		}
		return true
	})
	var out strings.Builder
	last := 0
	for _, r := range found {
		out.WriteString(text[last:r.offset])
		out.WriteString(r.name)
		last = r.offset + r.length
	}
	out.WriteString(text[last:])
	renamedText := out.String()
	return renamedText
}

// lineIndent returns the whitespace that begins pos's line.
func (s *source) lineIndent(pos token.Pos) string {
	line := s.tokens.Line(pos)
	lineStart := s.tokens.LineStart(line)
	start := s.tokens.Offset(lineStart)
	end := s.tokens.Offset(pos)
	prefix := s.content[start:end]
	rest := bytes.TrimLeft(prefix, " \t")
	indentLen := len(prefix) - len(rest)
	indent := string(prefix[:indentLen])
	return indent
}

// linesBefore returns the edits that put lines in front of cur's statement. A statement in
// a one-line block, such as `{ n := f(); return n + 1 }`, has the block split so that each
// of its statements takes a line of its own; any other statement must begin its line.
func linesBefore(src *source, cur inspector.Cursor, lines []string) ([]analysis.TextEdit, string) {
	stmt := cur.Node()
	stmtPos := stmt.Pos()
	indent, ok := src.indent(stmtPos)
	if ok {
		insert := insertBefore(stmtPos, lines, indent)
		edits := []analysis.TextEdit{insert}
		return edits, ""
	}
	block, ok := cur.Parent().Node().(*ast.BlockStmt)
	if !ok {
		return nil, declinedSharedLine
	}
	openLine := src.tokens.Line(block.Lbrace)
	closeLine := src.tokens.Line(block.Rbrace)
	commented := src.hasComment(block.Lbrace, block.Rbrace)
	if openLine != closeLine || commented {
		return nil, declinedSharedLine
	}
	base := src.lineIndent(block.Lbrace)
	inner := base + "\t"
	var edits []analysis.TextEdit
	// Each edit replaces what lies between two statements, the brace or the ; and its
	// spaces, with a line break; in front of cur's statement it puts the lines too.
	gapStart := block.Lbrace + 1
	for _, each := range block.List {
		var gap strings.Builder
		gap.WriteString("\n")
		if each == stmt {
			for _, line := range lines {
				gap.WriteString(inner)
				gap.WriteString(line)
				gap.WriteString("\n")
			}
		}
		gap.WriteString(inner)
		split := analysis.TextEdit{Pos: gapStart, End: each.Pos(), NewText: []byte(gap.String())}
		edits = append(edits, split)
		gapStart = each.End()
	}
	closing := analysis.TextEdit{Pos: gapStart, End: block.Rbrace, NewText: []byte("\n" + base)}
	edits = append(edits, closing)
	return edits, ""
}

// nestElseIf returns the edits that open an else block around an else-if and put lines at
// its top: `} else if n := f(); n > 0 {` becomes `} else {`, the lines, then the if, with the
// rest of the chain one level further in and the block closed after it. A line start inside
// text the fix's own edits replace, inside a raw string, or on a blank line keeps its
// indentation.
func nestElseIf(src *source, elseIf *ast.IfStmt, lines []string, own []analysis.TextEdit) ([]analysis.TextEdit, string) {
	start := elseIf.Pos()
	end := elseIf.End()
	if src.hasMultilineBlockComment(start, end) {
		return nil, declinedBlockComment
	}
	base := src.lineIndent(start)
	inner := base + "\t"
	var opening strings.Builder
	opening.WriteString("{\n")
	for _, line := range lines {
		opening.WriteString(inner)
		opening.WriteString(line)
		opening.WriteString("\n")
	}
	opening.WriteString(inner)
	open := analysis.TextEdit{Pos: start, End: start, NewText: []byte(opening.String())}
	edits := []analysis.TextEdit{open}
	inRaw := rawStringLines(src, elseIf)
	firstLine := src.tokens.Line(start) + 1
	lastLine := src.tokens.Line(end)
	for line := firstLine; line <= lastLine; line++ {
		lineStart := src.tokens.LineStart(line)
		offset := src.tokens.Offset(lineStart)
		blank := src.content[offset] == '\n'
		if blank || inRaw[line] || replacedBy(own, lineStart) {
			continue
		}
		indent := analysis.TextEdit{Pos: lineStart, End: lineStart, NewText: []byte("\t")}
		edits = append(edits, indent)
	}
	closing := analysis.TextEdit{Pos: end, End: end, NewText: []byte("\n" + base + "}")}
	edits = append(edits, closing)
	return edits, ""
}

// replacedBy reports whether pos lies in text one of edits replaces.
func replacedBy(edits []analysis.TextEdit, pos token.Pos) bool {
	for _, edit := range edits {
		if edit.Pos <= pos && pos < edit.End {
			return true
		}
	}
	return false
}

// rawStringLines returns the lines that begin inside a raw string literal of n, whose
// text an indent would change.
func rawStringLines(src *source, n ast.Node) map[int]bool {
	lines := make(map[int]bool)
	ast.Inspect(n, func(node ast.Node) bool {
		lit, isLit := node.(*ast.BasicLit)
		if !isLit || lit.Kind != token.STRING || !strings.HasPrefix(lit.Value, "`") {
			return true
		}
		first := src.tokens.Line(lit.Pos())
		last := src.tokens.Line(lit.End())
		for line := first + 1; line <= last; line++ {
			lines[line] = true
		}
		return true
	})
	return lines
}

// hasMultilineBlockComment reports whether a /* */ comment spanning lines starts in
// [start, end).
func (s *source) hasMultilineBlockComment(start, end token.Pos) bool {
	groups := s.file.Comments
	i, _ := slices.BinarySearchFunc(groups, start, groupAfter)
	for ; i < len(groups) && groups[i].Pos() < end; i++ {
		for _, comment := range groups[i].List {
			block := strings.HasPrefix(comment.Text, "/*")
			spans := s.tokens.Line(comment.Pos()) != s.tokens.Line(comment.End())
			if block && spans {
				return true
			}
		}
	}
	return false
}

// indent returns the whitespace that begins pos's line, and false when anything else
// precedes pos on that line.
func (s *source) indent(pos token.Pos) (string, bool) {
	line := s.tokens.Line(pos)
	lineStart := s.tokens.LineStart(line)
	start := s.tokens.Offset(lineStart)
	end := s.tokens.Offset(pos)
	prefix := s.content[start:end]
	rest := bytes.TrimLeft(prefix, " \t")
	if len(rest) > 0 {
		return "", false
	}
	indent := string(prefix)
	return indent, true
}

// lineRest returns the text from pos to the end of its line, without the line break, and
// the position after the line break, or the end of the file on its last line.
func (s *source) lineRest(pos token.Pos) ([]byte, token.Pos) {
	start := s.tokens.Offset(pos)
	length := bytes.IndexByte(s.content[start:], '\n')
	if length < 0 {
		rest := s.content[start:]
		end := s.tokens.Pos(len(s.content))
		return rest, end
	}
	rest := s.content[start : start+length]
	after := s.tokens.Pos(start + length + 1)
	return rest, after
}

// hasComment reports whether a comment starts in [start, end).
func (s *source) hasComment(start, end token.Pos) bool {
	// The parser keeps a file's comment groups in source order.
	groups := s.file.Comments
	i, _ := slices.BinarySearchFunc(groups, start, groupAfter)
	inside := i < len(groups) && groups[i].Pos() < end
	return inside
}

// trailingComment returns the line comment that ends pos's line when only blanks lie
// between pos and it, or nil.
func (s *source) trailingComment(pos token.Pos) *ast.Comment {
	groups := s.file.Comments
	i, _ := slices.BinarySearchFunc(groups, pos, groupAfter)
	if i == len(groups) {
		return nil
	}
	comment := groups[i].List[0]
	sameLine := s.tokens.Line(comment.Pos()) == s.tokens.Line(pos)
	lineComment := strings.HasPrefix(comment.Text, "//")
	if !sameLine || !lineComment {
		return nil
	}
	start := s.tokens.Offset(pos)
	end := s.tokens.Offset(comment.Pos())
	gap := bytes.Trim(s.content[start:end], " \t")
	if len(gap) > 0 {
		return nil
	}
	return comment
}

// directiveFrom reports whether a lint directive starts on pos's line at or after pos.
func (s *source) directiveFrom(pos token.Pos) bool {
	line := s.tokens.Line(pos)
	groups := s.file.Comments
	i, _ := slices.BinarySearchFunc(groups, pos, groupAfter)
	for ; i < len(groups); i++ {
		for _, comment := range groups[i].List {
			commentLine := s.tokens.Line(comment.Pos())
			if commentLine != line {
				return false
			}
			if isLintDirective(comment.Text) {
				return true
			}
		}
	}
	return false
}

// directiveAbove reports whether a lint directive sits on its own line right above pos's
// line, where it covers the statement at pos.
func (s *source) directiveAbove(pos token.Pos) bool {
	line := s.tokens.Line(pos)
	groups := s.file.Comments
	i, _ := slices.BinarySearchFunc(groups, pos, groupAfter)
	if i == 0 {
		return false
	}
	// The group right before pos may start lines earlier; only its comments on the line
	// above count.
	before := groups[i-1]
	for _, comment := range before.List {
		commentLine := s.tokens.Line(comment.Pos())
		if commentLine != line-1 {
			continue
		}
		_, ownLine := s.indent(comment.Pos())
		if ownLine && isLintDirective(comment.Text) {
			return true
		}
	}
	return false
}

// isLintDirective reports whether a comment suppresses findings where it stands:
// golangci-lint's //nolint, staticcheck's //lint:ignore or gosec's #nosec.
func isLintDirective(text string) bool {
	body, isLine := strings.CutPrefix(text, "//")
	if !isLine {
		return false
	}
	body = strings.TrimLeft(body, " \t")
	if strings.HasPrefix(body, "nolint") || strings.HasPrefix(body, "lint:ignore") {
		return true
	}
	nosec := strings.Contains(body, "#nosec")
	return nosec
}

func groupAfter(group *ast.CommentGroup, pos token.Pos) int {
	order := cmp.Compare(group.Pos(), pos)
	return order
}

// inList reports whether cur's statement is an element of a statement list: a block, or a
// case or select clause body. A statement anywhere else, such as an else-if or a labeled
// statement, has no line of its own to put code in front of.
func inList(cur inspector.Cursor) bool {
	kind := cur.ParentEdgeKind()
	switch kind {
	case edge.BlockStmt_List, edge.CaseClause_Body, edge.CommClause_Body:
		return true
	}
	return false
}

// listScope returns the scope of the statement list that holds cur's statement, or nil.
func listScope(info *types.Info, cur inspector.Cursor) *types.Scope {
	parent := cur.Parent()
	scope := info.Scopes[parent.Node()]
	if scope != nil {
		return scope
	}
	// A function body has no scope of its own: its top-level declarations share the
	// signature's scope with the parameters and results.
	grand := parent.Parent().Node()
	switch fn := grand.(type) {
	case *ast.FuncDecl:
		scope = info.Scopes[fn.Type]
	case *ast.FuncLit:
		scope = info.Scopes[fn.Type]
	}
	return scope
}

// function is the innermost function around a statement.
type function struct {
	node ast.Node // *ast.FuncDecl or *ast.FuncLit
	body *ast.BlockStmt
	sig  *types.Signature
	// name is what the function is called: its declared name, or for a function literal
	// the variable, field or parameter it is assigned or passed to. Empty when unknown.
	name string
}

func enclosingFunction(info *types.Info, cur inspector.Cursor) (function, bool) {
	var none function
	for fnCur := range cur.Enclosing((*ast.FuncDecl)(nil), (*ast.FuncLit)(nil)) {
		switch fn := fnCur.Node().(type) {
		case *ast.FuncDecl:
			obj := info.Defs[fn.Name]
			if obj == nil || fn.Body == nil {
				return none, false
			}
			sig, ok := obj.Type().(*types.Signature)
			if !ok {
				return none, false
			}
			found := function{node: fn, body: fn.Body, sig: sig, name: fn.Name.Name}
			return found, true
		case *ast.FuncLit:
			sig, ok := info.TypeOf(fn).(*types.Signature)
			if !ok {
				return none, false
			}
			name := literalName(info, fnCur)
			if namesCallable(name) {
				name = ""
			}
			found := function{node: fn, body: fn.Body, sig: sig, name: name}
			return found, true
		}
	}
	return none, false
}

// literalName names a function literal after what it is bound to: `less := func...`,
// `OnClose: func...`, or the parameter of the call it is passed to.
func literalName(info *types.Info, lit inspector.Cursor) string {
	kind, index := lit.ParentEdge()
	parent := lit.Parent().Node()
	switch kind {
	case edge.AssignStmt_Rhs:
		assign := parent.(*ast.AssignStmt)
		if len(assign.Lhs) != len(assign.Rhs) {
			return ""
		}
		id, ok := assign.Lhs[index].(*ast.Ident)
		if !ok {
			return ""
		}
		return id.Name
	case edge.ValueSpec_Values:
		spec := parent.(*ast.ValueSpec)
		if len(spec.Names) != len(spec.Values) {
			return ""
		}
		id := spec.Names[index]
		return id.Name
	case edge.KeyValueExpr_Value:
		kv := parent.(*ast.KeyValueExpr)
		id, ok := kv.Key.(*ast.Ident)
		if !ok {
			return ""
		}
		return id.Name
	case edge.CallExpr_Args:
		call := parent.(*ast.CallExpr)
		name := parameterName(info, call, index)
		return name
	}
	return ""
}

// namesCallable reports whether a function literal's name says only that it is a function,
// not what it returns: f, fn, cb or callback, as sync.OnceValue's f and strings.IndexFunc's
// f do. Its result is then named after the value alone.
func namesCallable(name string) bool {
	if len(name) == 1 {
		return true
	}
	switch name {
	case "fn", "cb", "op", "do", "fun", "fnc", "func", "function", "callback", "handler", "hook",
		"action", "thunk", "closure", "lambda", "proc":
		return true
	}
	return false
}

// parameterName returns the name of the parameter that call's argument at index binds to.
func parameterName(info *types.Info, call *ast.CallExpr, index int) string {
	sig, ok := info.TypeOf(call.Fun).(*types.Signature)
	if !ok {
		return ""
	}
	params := sig.Params()
	last := params.Len() - 1
	if index > last {
		if !sig.Variadic() || last < 0 {
			return ""
		}
		index = last
	}
	param := params.At(index)
	name := param.Name()
	return name
}

// hasGoto reports whether the function body uses goto. Moving a declaration in front of a
// statement could put it between a goto and its label, which doesn't compile.
// gotoJump is a goto, the position of its label, and the statement list holding the label.
type gotoJump struct {
	from  token.Pos
	label token.Pos
	list  ast.Node
}

// gotoJumps lists fn's gotos, leaving out those of function literals inside it, which jump
// within their own body.
func gotoJumps(info *types.Info, fn function) []gotoJump {
	type labelSite struct {
		pos  token.Pos
		list ast.Node
	}
	labels := make(map[types.Object]labelSite)
	var gotos []*ast.BranchStmt
	recordLabels := func(list ast.Node, stmts []ast.Stmt) {
		for _, stmt := range stmts {
			labeled, isLabeled := stmt.(*ast.LabeledStmt)
			if !isLabeled {
				continue
			}
			obj := info.Defs[labeled.Label]
			labels[obj] = labelSite{pos: labeled.Pos(), list: list}
		}
	}
	ast.Inspect(fn.body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.BlockStmt:
			recordLabels(n, n.List)
		case *ast.CaseClause:
			recordLabels(n, n.Body)
		case *ast.CommClause:
			recordLabels(n, n.Body)
		case *ast.BranchStmt:
			isGoto := n.Tok == token.GOTO && n.Label != nil
			if isGoto {
				gotos = append(gotos, n)
			}
		}
		return true
	})
	var jumps []gotoJump
	for _, branch := range gotos {
		obj := info.Uses[branch.Label]
		target, found := labels[obj]
		if !found {
			continue
		}
		jump := gotoJump{from: branch.Pos(), label: target.pos, list: target.list}
		jumps = append(jumps, jump)
	}
	return jumps
}

// isResult reports whether v is one of the function's named results.
func (fn function) isResult(v *types.Var) bool {
	results := fn.sig.Results()
	for result := range results.Variables() {
		if result == v {
			return true
		}
	}
	return false
}

// isParam reports whether v is one of the function's parameters or its receiver.
func (fn function) isParam(v *types.Var) bool {
	recv := fn.sig.Recv()
	if recv == v {
		return true
	}
	params := fn.sig.Params()
	for param := range params.Variables() {
		if param == v {
			return true
		}
	}
	return false
}

// declares reports whether v is declared inside the function, parameters included.
func (fn function) declares(v *types.Var) bool {
	pos := v.Pos()
	start := fn.node.Pos()
	end := fn.node.End()
	inside := pos >= start && pos < end
	return inside
}

// refersTo reports whether an identifier under n refers to obj.
func refersTo(info *types.Info, n ast.Node, obj types.Object) bool {
	found := false
	ast.Inspect(n, func(node ast.Node) bool {
		id, ok := node.(*ast.Ident)
		if ok && info.Uses[id] == obj {
			found = true
		}
		descend := !found
		return descend
	})
	return found
}

// isBoolean reports whether t is a boolean type.
func isBoolean(t types.Type) bool {
	if t == nil {
		return false
	}
	basic, ok := t.Underlying().(*types.Basic)
	boolean := ok && basic.Info()&types.IsBoolean != 0
	return boolean
}

// isError reports whether t is the error interface itself.
// implementsError reports whether a value of type t is an error: the error type itself, or
// a type with its Error method, such as a coded sentinel's *CodedError.
func implementsError(t types.Type) bool {
	errorType := types.Universe.Lookup("error").Type()
	errorInterface, isInterface := errorType.Underlying().(*types.Interface)
	if !isInterface {
		return false
	}
	implements := types.Implements(t, errorInterface)
	return implements
}

func isError(t types.Type) bool {
	errorType := types.Universe.Lookup("error").Type()
	identical := types.Identical(t, errorType)
	return identical
}

// holdsLock reports whether a value of type t holds a lock by value, as vet's copylocks
// decides: a struct, or an array of one, that is a lock itself (its pointer is a
// sync.Locker and its value isn't, as with sync.Mutex and the noCopy markers of sync and
// sync/atomic) or holds one in a field. Copying such a value through a variable is a vet
// error where the composite literal or call it came from was not. A tuple holds a lock when
// any of its elements does.
func holdsLock(t types.Type) bool {
	seen := make(map[types.Type]bool)
	locked := lockIn(t, seen)
	return locked
}

func lockIn(t types.Type, seen map[types.Type]bool) bool {
	if seen[t] {
		return false
	}
	seen[t] = true
	tuple, isTuple := t.(*types.Tuple)
	if isTuple {
		for element := range tuple.Variables() {
			elementType := element.Type()
			if lockIn(elementType, seen) {
				return true
			}
		}
		return false
	}
	for {
		array, isArray := t.Underlying().(*types.Array)
		if !isArray {
			break
		}
		t = array.Elem()
	}
	structType, isStruct := t.Underlying().(*types.Struct)
	if !isStruct {
		return false
	}
	locker := lockerInterface()
	pointer := types.NewPointer(t)
	if types.Implements(pointer, locker) && !types.Implements(t, locker) {
		return true
	}
	for field := range structType.Fields() {
		fieldType := field.Type()
		if lockIn(fieldType, seen) {
			return true
		}
	}
	return false
}

// lockerInterface is sync.Locker's method set: Lock() and Unlock().
func lockerInterface() *types.Interface {
	noArgs := types.NewSignatureType(nil, nil, nil, nil, nil, false)
	lock := types.NewFunc(token.NoPos, nil, "Lock", noArgs)
	unlock := types.NewFunc(token.NoPos, nil, "Unlock", noArgs)
	locker := types.NewInterfaceType([]*types.Func{lock, unlock}, nil)
	locker.Complete()
	return locker
}

// insertBefore is the edit that puts lines in front of the statement at pos, at its indent.
func insertBefore(pos token.Pos, lines []string, indent string) analysis.TextEdit {
	var text strings.Builder
	for _, line := range lines {
		text.WriteString(line)
		text.WriteString("\n")
		text.WriteString(indent)
	}
	newText := []byte(text.String())
	insert := analysis.TextEdit{Pos: pos, End: pos, NewText: newText}
	return insert
}
