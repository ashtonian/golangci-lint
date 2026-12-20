package stmtlint

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"path"
	"strings"
	"unicode"
)

// namer picks fresh names for values moved onto their own line in front of a statement. A
// name is free when nothing resolves it at the statement, the source or an earlier fix, and
// nothing in the rest of the block declares it: declaring it can then neither hide an outer
// declaration, collide with a later one, nor be hidden by one inside a later statement.
type namer struct {
	fp    *filePlanner
	s     site
	taken map[string]bool
}

func (fp *filePlanner) newNamer(s site, d *draft) *namer {
	n := &namer{fp: fp, s: s, taken: d.taken}
	return n
}

func (n *namer) free(name string) bool {
	valid := token.IsIdentifier(name) && name != "_"
	if !valid || n.taken[name] {
		return false
	}
	visible := n.fp.resolve(name, n.s.scope, n.s.pos)
	if !visible.none() {
		return false
	}
	declared := n.fp.lookupIn(n.s.scope, name)
	if declared != nil {
		return false
	}
	if n.fp.plannedIn(n.s.scope, name) {
		return false
	}
	declaredInside := n.fp.index.definedWithin(name, n.s.pos, n.s.listEnd)
	free := !declaredInside
	return free
}

// pick returns the first free candidate and reserves it. Empty candidates are skipped.
// noCandidate reports whether candidates holds no name at all, as opposed to names that are
// all in use.
func noCandidate(candidates []string) bool {
	for _, name := range candidates {
		if name != "" {
			return false
		}
	}
	return true
}

func (n *namer) pick(candidates ...string) (string, bool) {
	for _, name := range candidates {
		if name == "" || !n.free(name) {
			continue
		}
		n.taken[name] = true
		return name, true
	}
	return "", false
}

// isLeadingVerb reports whether a function name's first word is a verb to drop when naming
// what it returns: NewServer gives server, LoadConfig gives config.
func isLeadingVerb(word string) bool {
	switch word {
	case "as", "build", "calc", "clone", "coerce", "collect", "compute", "convert", "copy",
		"create", "decode", "encode", "extract", "fetch", "find", "format", "gen", "generate",
		"get", "list", "load", "lookup", "make", "marshal", "merge", "must", "new", "normalize", "open",
		"parse", "query", "read", "render", "resolve", "sanitize", "to", "wrap":
		return true
	}
	return false
}

// nounWords returns the words of a function's name that say what it returns: those past a
// leading verb, and none for a name that then starts with a preposition, which says how
// (WithTimeout, WrapWithCode, ByName).
func nounWords(parts []string) []string {
	parts = dropLeadingVerb(parts)
	if len(parts) < 2 {
		return parts
	}
	first := strings.ToLower(parts[0])
	if isPreposition(first) {
		return nil
	}
	return parts
}

// dropLeadingVerb drops a function name's leading verb, which names the call rather than
// what it returns, and the to, as or into of a conversion after it: LoadConfig gives Config
// and CoerceToBool Bool. A name of one word keeps it.
func dropLeadingVerb(parts []string) []string {
	if len(parts) < 2 {
		return parts
	}
	first := strings.ToLower(parts[0])
	if !isLeadingVerb(first) {
		return parts
	}
	rest := parts[1:]
	next := strings.ToLower(rest[0])
	conversion := next == "to" || next == "as" || next == "into"
	if conversion && len(rest) > 1 {
		rest = rest[1:]
	}
	return rest
}

// isVague reports whether a candidate name says nothing about the value: a verb left on
// its own, or a placeholder.
func isVague(name string) bool {
	switch name {
	case "add", "all", "apply", "as", "build", "call", "check", "clone", "close", "compile",
		"compute", "convert", "copy", "create", "decode", "delete", "dispatch", "do", "encode",
		"errorf", "eval", "evaluate", "exec", "execute", "filter", "find", "format", "get",
		"handle", "init", "insert", "invoke", "it", "join", "list", "load", "lookup", "main",
		"make", "marshal", "match", "must", "new", "next", "of", "one", "open", "out", "parse",
		"process", "put", "read", "remove", "render", "replace", "res", "resolve", "result",
		"ret", "run", "save", "send", "serve", "set", "since", "split", "sprint", "sprintf",
		"sprintln", "start", "stop", "store", "tmp", "to", "transform", "trim", "unmarshal",
		"until", "unwrap", "update", "upsert", "val", "validate", "value", "wait", "with",
		"wrap", "write", "on", "in", "at", "by", "for", "from", "into", "or", "and", "if",
		"is", "has", "not", "no":
		return true
	}
	return false
}

// wellKnownCall names the result of a standard-library call whose function name says
// little about the value. Empty for any other function.
func wellKnownCall(fullName string) string {
	switch fullName {
	case "time.Now":
		return "now"
	case "time.Since":
		return "elapsed"
	case "time.Until":
		return "remaining"
	case "strings.TrimSpace", "strings.TrimPrefix", "strings.TrimSuffix", "strings.Trim",
		"bytes.TrimSpace", "bytes.TrimPrefix", "bytes.TrimSuffix", "bytes.Trim":
		return "trimmed"
	case "strings.ToLower", "bytes.ToLower":
		return "lower"
	case "strings.ToUpper", "bytes.ToUpper":
		return "upper"
	case "strings.Join", "bytes.Join":
		return "joined"
	case "reflect.ValueOf":
		return "rv"
	}
	return ""
}

// isPreposition reports whether a function name's first word makes the name describe an
// argument rather than the result: WithLogger returns an option, FromConfig a value built
// from one. Such a name is no name for the result.
func isPreposition(word string) bool {
	switch word {
	case "with", "without", "from", "for", "by", "of", "on", "in", "into", "via":
		return true
	}
	return false
}

// words splits an identifier at its camel-case humps and keeps initialisms whole:
// newHTTPServer gives new, HTTP, Server. An identifier with an underscore gives nothing.
func words(name string) []string {
	if name == "" || strings.Contains(name, "_") {
		return nil
	}
	runes := []rune(name)
	var parts []string
	start := 0
	for i := 0; i < len(runes); i++ {
		hump := i > 0 && !unicode.IsUpper(runes[i-1]) && unicode.IsUpper(runes[i])
		if i == start || hump {
			compound := compoundAt(runes, i)
			if compound > 0 {
				if i > start {
					parts = append(parts, string(runes[start:i]))
				}
				end := i + compound
				parts = append(parts, string(runes[i:end]))
				start = end
				i = end - 1
				continue
			}
		}
		if i == start {
			continue
		}
		initialismEnd := unicode.IsUpper(runes[i-1]) && unicode.IsUpper(runes[i]) && i+1 < len(runes) && unicode.IsLower(runes[i+1])
		if hump || initialismEnd {
			parts = append(parts, string(runes[start:i]))
			start = i
		}
	}
	if start < len(runes) {
		parts = append(parts, string(runes[start:]))
	}
	return parts
}

// compoundAt returns the length of the word at runes[i] whose capitals the camel-case split
// would break apart, SQLite into SQ and Lite, with any digits after it (OAuth2), or 0. The
// word must end where a new one starts: at the end or a capital.
func compoundAt(runes []rune, i int) int {
	for _, word := range [...]string{"GraphQL", "IPv4", "IPv6", "MySQL", "NoSQL", "OAuth", "PostgreSQL", "SQLite"} {
		wordRunes := []rune(word)
		end := i + len(wordRunes)
		if end > len(runes) {
			continue
		}
		candidate := string(runes[i:end])
		if candidate != word {
			continue
		}
		for end < len(runes) && unicode.IsDigit(runes[end]) {
			end++
		}
		if end < len(runes) && unicode.IsLower(runes[end]) {
			continue
		}
		length := end - i
		return length
	}
	return 0
}

// lowerCamel joins words into an unexported identifier: HTTP, Server gives httpServer.
func lowerCamel(parts []string) string {
	if len(parts) == 0 {
		return ""
	}
	first := strings.ToLower(parts[0])
	joined := first + strings.Join(parts[1:], "")
	return joined
}

// plural makes a collection's name from its element's.
func plural(name string) string {
	switch {
	case name == "":
		return ""
	case strings.HasSuffix(name, "s"), strings.HasSuffix(name, "x"), strings.HasSuffix(name, "sh"), strings.HasSuffix(name, "ch"):
		withEs := name + "es"
		return withEs
	case strings.HasSuffix(name, "y") && len(name) > 1 && !strings.ContainsRune("aeiou", rune(name[len(name)-2])):
		withIes := name[:len(name)-1] + "ies"
		return withIes
	}
	withS := name + "s"
	return withS
}

// tails names a value after a multi-word identifier and then after each shorter ending of
// it: dialCell gives dialCell, cell; notApplicable gives notApplicable, applicable. A name
// taken in scope often has a free ending. Vague endings are left out.
func tails(parts []string) []string {
	var names []string
	for i := range parts {
		name := lowerCamel(parts[i:])
		if isVague(name) {
			continue
		}
		names = append(names, name)
	}
	return names
}

// namesFromFunc names the value a function returns after the function: Timeout gives
// timeout, NewServer gives server, then each shorter ending. A predicate keeps its whole
// name, so IsNotFound gives isNotFound.
func namesFromFunc(name string, predicate bool) []string {
	if name == "Error" {
		msg := []string{"msg"}
		return msg
	}
	parts := words(name)
	if len(parts) == 0 {
		return nil
	}
	parts = nounWords(parts)
	if len(parts) == 0 {
		return nil
	}
	if predicate {
		whole := lowerCamel(parts)
		if isVague(whole) {
			return nil
		}
		wholeName := []string{whole}
		return wholeName
	}
	names := tails(parts)
	return names
}

// namesFromType names a value after its type: *Server gives server, []Tenant gives
// tenants, []byte gives data and context.Context gives ctx, then each shorter ending of a
// multi-word type name. Basic, unnamed and type-parameter types give nothing.
func namesFromType(t types.Type) []string {
	alias, isAlias := t.(*types.Alias)
	if isAlias {
		// An alias names what its target leaves unnamed: fiber.Handler for func(Ctx) error.
		var names []string
		obj := alias.Obj()
		declaredInPackage := obj.Pkg() != nil
		if declaredInPackage {
			parts := words(obj.Name())
			names = tails(parts)
		}
		rhs := alias.Rhs()
		target := namesFromType(rhs)
		names = append(names, target...)
		return names
	}
	switch typ := t.(type) {
	case *types.Pointer:
		elem := namesFromType(typ.Elem())
		return elem
	case *types.Named:
		obj := typ.Obj()
		pkg := obj.Pkg()
		if pkg == nil {
			return nil
		}
		path := pkg.Path()
		typeName := obj.Name()
		switch {
		case path == "context" && typeName == "Context":
			ctx := []string{"ctx"}
			return ctx
		case path == "iter" && (typeName == "Seq" || typeName == "Seq2"):
			seq := []string{"seq"}
			return seq
		}
		parts := words(typeName)
		names := tails(parts)
		return names
	case *types.Slice:
		elemType := typ.Elem()
		if isByte(elemType) {
			data := []string{"data"}
			return data
		}
		elems := pluralNames(typ.Elem())
		return elems
	case *types.Array:
		elems := pluralNames(typ.Elem())
		return elems
	case *types.Map:
		elems := pluralNames(typ.Elem())
		return elems
	}
	return nil
}

// pluralNames names a collection after its element type.
func pluralNames(elem types.Type) []string {
	singular := namesFromType(elem)
	names := make([]string, 0, len(singular))
	for _, name := range singular {
		names = append(names, plural(name))
	}
	return names
}

// initial is the last resort for a value of a named type: its first letter, the Go
// convention for a name read on the very next line, as with a receiver.
func initial(t types.Type) string {
	param, isParam := types.Unalias(t).(*types.TypeParam)
	if isParam {
		paramName := param.Obj().Name()
		first := strings.ToLower(paramName[:1])
		return first
	}
	named, ok := types.Unalias(t).(*types.Named)
	if !ok {
		pointer, isPointer := types.Unalias(t).(*types.Pointer)
		if !isPointer {
			return ""
		}
		elem := initial(pointer.Elem())
		return elem
	}
	typeName := named.Obj().Name()
	first := strings.ToLower(typeName[:1])
	return first
}

// errorNames names an error after what makes it, plus Err. A call gives its function's
// name: Delete gives deleteErr, HardDelete hardDeleteErr. A method whose name says nothing
// of its own, Err or a name under three letters, takes its receiver's name too: ctx.Err()
// gives ctxErr, s.traceCtx.Err() traceCtxErr, c.Redirect().To(path) redirectToErr. A
// generic function names it as itself: Cardinality[R](ctx) gives cardinalityErr. An error
// fmt.Errorf, errors.New or errors.Join makes is named after its message
// (constructedErrorNames), and a value of an error type after the type: &ViewError{} gives
// viewErr. It gives none for a callee it can't name. pkg is the package the error is made
// in, whose name a message may start with.
func errorNames(info *types.Info, pkg *types.Package, expr ast.Expr) []string {
	made := ast.Unparen(expr)
	address, isAddress := made.(*ast.UnaryExpr)
	if isAddress && address.Op == token.AND {
		made = ast.Unparen(address.X)
	}
	lit, isLit := made.(*ast.CompositeLit)
	if isLit {
		litType := info.TypeOf(lit)
		names := typeErrorNames(litType)
		return names
	}
	call, isCall := made.(*ast.CallExpr)
	if !isCall {
		return nil
	}
	fun := uninstantiated(info, ast.Unparen(call.Fun))
	var calleeIdent *ast.Ident
	switch callee := fun.(type) {
	case *ast.Ident:
		calleeIdent = callee
	case *ast.SelectorExpr:
		calleeIdent = callee.Sel
	default:
		return nil
	}
	fn, isFunc := info.Uses[calleeIdent].(*types.Func)
	inPackage := isFunc && fn.Pkg() != nil
	if inPackage {
		path := fn.Pkg().Path()
		if path == "fmt" || path == "errors" {
			names := constructedErrorNames(info, pkg, fn, call)
			return names
		}
	}
	parts := words(calleeIdent.Name)
	stem := lowerCamel(parts)
	saysError := stem == "err" || stem == "error"
	vague := saysError || len(calleeIdent.Name) < 3
	if !vague {
		name := stem + "Err"
		names := []string{name}
		return names
	}
	sel, isSel := fun.(*ast.SelectorExpr)
	if !isSel {
		return nil
	}
	receiver := receiverName(info, sel.X)
	if receiver == "" {
		return nil
	}
	qualified := words(receiver)
	if !saysError {
		qualified = append(qualified, parts...)
	}
	name := lowerCamel(qualified) + "Err"
	names := []string{name}
	return names
}

// uninstantiated is the generic function an instantiation f[T] or f[K, V] calls, or fun
// itself. Indexing a slice or map of functions is no instantiation.
func uninstantiated(info *types.Info, fun ast.Expr) ast.Expr {
	var generic ast.Expr
	switch index := fun.(type) {
	case *ast.IndexExpr:
		generic = ast.Unparen(index.X)
	case *ast.IndexListExpr:
		generic = ast.Unparen(index.X)
	default:
		return fun
	}
	genericType := info.TypeOf(generic)
	_, isFunc := genericType.(*types.Signature)
	if !isFunc {
		return fun
	}
	return generic
}

// constructedErrorNames names the error fmt.Errorf, errors.New or errors.Join makes. The
// operations its message names come first (operationNames): "slot arena: %w" gives
// slotArenaErr, "db down" dbDownErr. A sentinel the message wraps follows:
// fmt.Errorf("%w: %v", ErrDeliveryFailed, err) gives deliveryFailedErr, then what it wraps.
// A part of the message that only names pkg comes last of all, since any of those says more
// about the failure: in package duckdb, "duckdb: append row: %w" gives appendRowErr before
// duckdbErr. errors.Join gives joinedErr.
func constructedErrorNames(info *types.Info, pkg *types.Package, fn *types.Func, call *ast.CallExpr) []string {
	name := fn.Name()
	isJoin := name == "Join" && fn.Pkg().Path() == "errors"
	if isJoin {
		joined := []string{"joinedErr"}
		return joined
	}
	if (name != "Errorf" && name != "New") || len(call.Args) == 0 {
		return nil
	}
	var names []string
	var packageNamed []string
	format := info.Types[call.Args[0]].Value
	isString := format != nil && format.Kind() == constant.String
	if isString {
		message := constant.StringVal(format)
		operations, packagePart := operationNames(message, pkg)
		for _, operation := range operations {
			names = append(names, operation+"Err")
		}
		if packagePart != "" {
			packageNamed = append(packageNamed, packagePart+"Err")
		}
	}
	for _, arg := range call.Args[1:] {
		sentinel := sentinelName(info, arg)
		if sentinel != "" {
			names = append(names, sentinel+"Err")
		}
	}
	for _, arg := range call.Args[1:] {
		wrapped := wrappedErrorNames(info, pkg, arg)
		names = append(names, wrapped...)
	}
	names = append(names, packageNamed...)
	return names
}

// wrappedErrorNames names an error after one its message formats: a local variable named
// for an operation's error (createErr), which the fix can then assign in place, as
// `err = fmt.Errorf("...: %w", err)` does, or the call that makes one (ctx.Err() gives
// ctxErr).
func wrappedErrorNames(info *types.Info, pkg *types.Package, arg ast.Expr) []string {
	argType := info.TypeOf(arg)
	if argType == nil || !implementsError(argType) {
		return nil
	}
	operand := ast.Unparen(arg)
	id, isIdent := operand.(*ast.Ident)
	if isIdent {
		v, isVar := info.Uses[id].(*types.Var)
		local := isVar && v.Pkg() != nil && v.Parent() != v.Pkg().Scope()
		named := local && len(id.Name) > len("Err") && strings.HasSuffix(id.Name, "Err")
		if !named {
			return nil
		}
		names := []string{id.Name}
		return names
	}
	_, isCall := operand.(*ast.CallExpr)
	if !isCall {
		return nil
	}
	names := errorNames(info, pkg, operand)
	return names
}

// operationNames are the operations an error message names, as identifiers, best first. Go
// error strings start with the operation that failed, before the first colon, and each later
// part before a colon names a narrower one: "duckdb: append row: %w" gives duckdb, appendRow.
// The text after the last colon is the detail or the wrapped error. A message with no colon
// describes the failure whole: "db down" gives dbDown. A message that starts with a format
// verb, as "%w: expected %s", names nothing: what it wraps names the error. A part that is
// only pkg's name (isPackagePart), as Go error strings often begin, is returned apart as
// packagePart, for the caller to try last.
func operationNames(message string, pkg *types.Package) (operations []string, packagePart string) {
	parts := strings.Split(message, ":")
	if len(parts) > 1 {
		parts = parts[:len(parts)-1]
	}
	for i, part := range parts {
		name := phraseName(part)
		if name == "" && i == 0 {
			return nil, ""
		}
		if name == "" {
			continue
		}
		fromPackage := packagePart == "" && isPackagePart(part, pkg)
		if fromPackage {
			packagePart = name
			continue
		}
		operations = append(operations, name)
	}
	return operations, packagePart
}

// isPackagePart reports whether a part of an error message says only which package it comes
// from: pkg's name, the name of the package an external test package tests, or for a
// command, the last element of its import path less a major version suffix (archiver for
// package main at example.com/cmd/archiver).
func isPackagePart(part string, pkg *types.Package) bool {
	if pkg == nil {
		return false
	}
	text := strings.TrimSpace(part)
	name := strings.TrimSuffix(pkg.Name(), "_test")
	if text == name {
		return true
	}
	importPath := strings.TrimSuffix(pkg.Path(), "_test")
	last := path.Base(importPath)
	isMajor := len(last) > 1 && last[0] == 'v' && strings.Trim(last[1:], "0123456789") == ""
	if isMajor {
		importPath = path.Dir(importPath)
		last = path.Base(importPath)
	}
	isCommandName := pkg.Name() == "main" && text == last
	return isCommandName
}

// phraseName names what a phrase of an error message describes, as an identifier: its words
// less format verbs, numbers, fillers (articles, prepositions, conjunctions) and the words
// that only say something failed (auxiliaries, negations, failed, error). "a %d-byte receive
// buffer" gives receiveBuffer, "replay child failed to stop" replayChildStop, and a dotted
// name keeps its last part. A parenthetical is detail and is left out. A phrase left with
// more than three words names its subject, the words before its first verb, when those are
// three or fewer: "capacity lease released before outer settlement" gives capacityLease.
// Otherwise it names nothing.
func phraseName(phrase string) string {
	const maxWords = 3
	phrase, _, _ = strings.Cut(phrase, "(")
	var content []string
	// subject counts the content words before the phrase's first verb; -1 until one is seen.
	subject := -1
	for _, field := range strings.Fields(phrase) {
		if strings.Contains(field, "%") {
			continue
		}
		dot := strings.LastIndexByte(field, '.')
		field = field[dot+1:]
		pieces := strings.FieldsFunc(field, isSeparator)
		for _, piece := range pieces {
			lower := strings.ToLower(piece)
			leading := []rune(piece)[0]
			switch {
			case len(piece) == 1, unicode.IsDigit(leading), isFiller(lower):
				continue
			case isFailureWord(lower):
				if subject < 0 {
					subject = len(content)
				}
				continue
			case subject < 0 && len(content) > 0 && isPastParticiple(lower):
				subject = len(content)
			}
			parts := messageWords(piece)
			content = append(content, parts...)
		}
	}
	if len(content) == 0 {
		return ""
	}
	if len(content) > maxWords {
		if subject <= 0 || subject > maxWords {
			return ""
		}
		content = content[:subject]
	}
	name := camel(content)
	if !token.IsIdentifier(name) {
		return ""
	}
	return name
}

func isSeparator(r rune) bool {
	alphanumeric := unicode.IsLetter(r) || unicode.IsDigit(r)
	separator := !alphanumeric
	return separator
}

// messageWords splits a word of a message or a key at its camel-case humps and writes an
// initialism the way Go identifiers do: db gives DB, id ID.
func messageWords(piece string) []string {
	parts := words(piece)
	for i, part := range parts {
		upper := strings.ToUpper(part)
		if isInitialism(upper) {
			parts[i] = upper
		}
	}
	return parts
}

// isInitialism reports whether word is one of the initialisms Go identifiers keep in one
// case: staticcheck's ST1003 list and JWT.
func isInitialism(word string) bool {
	switch word {
	case "ACL", "AMQP", "API", "ASCII", "CPU", "CSS", "DB", "DNS", "EOF", "GID", "GUID", "HTML",
		"HTTP", "HTTPS", "ID", "IP", "JSON", "JWT", "QPS", "RAM", "RPC", "RTP", "SIP", "SLA",
		"SMTP", "SQL", "SSH", "TCP", "TLS", "TS", "TTL", "UDP", "UI", "UID", "URI", "URL",
		"UTF8", "UUID", "VM", "XML", "XMPP", "XSRF", "XSS":
		return true
	}
	return false
}

// isFiller reports whether a word of an error message names nothing: an article, a
// preposition or a conjunction.
func isFiller(word string) bool {
	switch word {
	case "a", "an", "the", "of", "to", "in", "on", "for", "with", "by", "from", "at", "and", "or",
		"as", "into", "onto", "over", "under", "via", "than", "before", "after", "during", "while",
		"when", "about", "within", "without", "between", "through", "per":
		return true
	}
	return false
}

// isFailureWord reports whether a word of an error message says only that, or how,
// something went wrong: an auxiliary, a negation, or failed and error. It ends the phrase's
// subject.
func isFailureWord(word string) bool {
	switch word {
	case "is", "are", "was", "were", "be", "been", "being", "am", "do", "does", "did", "has",
		"have", "had", "will", "would", "shall", "should", "can", "could", "may", "might", "must",
		"cannot", "not", "no", "never", "don", "doesn", "didn", "isn", "aren", "wasn", "weren",
		"hasn", "haven", "hadn", "wouldn", "shouldn", "couldn", "fail", "fails", "failed",
		"failing", "failure", "unable", "error", "errors", "err":
		return true
	}
	return false
}

// isPastParticiple reports whether a word reads as a verb's past form, ending a phrase's
// subject: released, moved. Words ending in eed (speed, need) aren't.
func isPastParticiple(word string) bool {
	participle := len(word) >= 5 && strings.HasSuffix(word, "ed") && !strings.HasSuffix(word, "eed")
	return participle
}

// sentinelName is the name of a package-level variable named ErrX or errX whose type is an
// error, as x: ErrClosed gives closed, errMsgPackFormat msgPackFormat. Any other expression
// gives "".
func sentinelName(info *types.Info, e ast.Expr) string {
	id, ok := ast.Unparen(e).(*ast.Ident)
	if !ok {
		sel, isSel := ast.Unparen(e).(*ast.SelectorExpr)
		if !isSel {
			return ""
		}
		id = sel.Sel
	}
	v, isVar := info.Uses[id].(*types.Var)
	sentinel := isVar && v.Parent() == v.Pkg().Scope() && implementsError(v.Type())
	if !sentinel {
		return ""
	}
	parts := words(id.Name)
	prefixed := len(parts) >= 2 && (parts[0] == "Err" || parts[0] == "err")
	if !prefixed {
		return ""
	}
	name := camel(parts[1:])
	return name
}

// typeErrorNames names a value of an error type after the type, its Error word shortened to
// Err, then after each shorter ending: *AssignmentViewError gives assignmentViewErr, viewErr.
func typeErrorNames(t types.Type) []string {
	pointer, isPointer := types.Unalias(t).(*types.Pointer)
	if isPointer {
		t = pointer.Elem()
	}
	named, ok := types.Unalias(t).(*types.Named)
	if !ok {
		return nil
	}
	parts := words(named.Obj().Name())
	last := len(parts) - 1
	if last >= 0 && parts[last] == "Error" {
		parts = parts[:last]
	}
	var names []string
	for i := range parts {
		name := camel(parts[i:]) + "Err"
		names = append(names, name)
	}
	return names
}

// camel joins words into an unexported identifier whatever their case: slot, arena gives
// slotArena; HTTP, server gives httpServer.
func camel(parts []string) string {
	if len(parts) == 0 {
		return ""
	}
	var joined strings.Builder
	first := lowerLead(parts[0])
	joined.WriteString(first)
	for _, part := range parts[1:] {
		runes := []rune(part)
		runes[0] = unicode.ToUpper(runes[0])
		joined.WriteString(string(runes))
	}
	name := joined.String()
	return name
}

// lowerLead lowers a name's leading capitals, the way Go starts an unexported name: Server
// gives server, HTTPServer httpServer, ID and IDs id and ids, and inUseByte stays as it is.
func lowerLead(word string) string {
	runes := []rune(word)
	compound := compoundAt(runes, 0)
	if compound == len(runes) {
		lowered := strings.ToLower(word)
		return lowered
	}
	upper := 0
	for upper < len(runes) && unicode.IsUpper(runes[upper]) {
		upper++
	}
	rest := string(runes[upper:])
	switch {
	case upper == 0:
		return word
	case upper == len(runes), rest == "s":
		lowered := strings.ToLower(word)
		return lowered
	case upper > 1:
		// The last capital starts the next word: the S of HTTPServer.
		upper--
	}
	for i := range upper {
		runes[i] = unicode.ToLower(runes[i])
	}
	lowered := string(runes)
	return lowered
}

// receiverNames names a method's result after its receiver, for a method whose own name
// gives no free name: the receiver's own name when it is a field or a call, which no local
// declares (drv.closes.Load() gives closes, l.Addr().String() addr), then the receiver
// qualified by the method's noun (second.Addr() gives secondAddr, zero.Len() zeroLen). An
// integer, of type t, read from a local with a plural name counts one of them:
// calls.Load() gives callCount. A verb names no noun, so s.Load() on a local s gives none. A
// predicate keeps its own name.
func receiverNames(info *types.Info, call *ast.CallExpr, t types.Type) []string {
	sel, isSel := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	if !isSel {
		return nil
	}
	selection := info.Selections[sel]
	isMethod := selection != nil && selection.Kind() == types.MethodVal
	if !isMethod {
		return nil
	}
	receiver := receiverName(info, sel.X)
	if receiver == "" {
		return nil
	}
	var names []string
	_, isLocal := ast.Unparen(sel.X).(*ast.Ident)
	if isLocal {
		counted := countName(receiver, t)
		if counted != "" {
			names = append(names, counted)
		}
	} else {
		own := tails(words(receiver))
		names = append(names, own...)
	}
	result := info.TypeOf(call)
	if isBoolean(result) {
		return names
	}
	nouns := namesFromFunc(sel.Sel.Name, false)
	if len(nouns) == 0 {
		return names
	}
	parts := append(words(receiver), words(nouns[0])...)
	qualified := camel(parts)
	names = append(names, qualified)
	return names
}

// receiverName is the name a method's receiver goes by: a variable or field's name, or the
// callee's for a call result. A package qualifier is no receiver, so it has none.
func receiverName(info *types.Info, x ast.Expr) string {
	switch recv := ast.Unparen(x).(type) {
	case *ast.Ident:
		_, isPackage := info.Uses[recv].(*types.PkgName)
		if isPackage {
			return ""
		}
		return recv.Name
	case *ast.SelectorExpr:
		return recv.Sel.Name
	case *ast.CallExpr:
		calleeName := lastName(recv.Fun)
		return calleeName
	}
	return ""
}

// compositeFallback names a collection, function or channel whose element and type give no
// name: values for a slice, entries for a map, fn for a func, ch for a channel, and
// otherwise the one-letter names Go uses for such a value read on the next line.
func compositeFallback(t types.Type) []string {
	var names []string
	switch u := t.Underlying().(type) {
	case *types.Slice:
		names = sequenceFallback(u.Elem())
	case *types.Array:
		names = sequenceFallback(u.Elem())
	case *types.Map:
		names = []string{"entries", "m"}
	case *types.Signature:
		names = []string{"fn", "f"}
	case *types.Chan:
		names = []string{"ch"}
	case *types.Pointer:
		names = []string{"p", "ptr"}
	case *types.Interface:
		if !isError(t) {
			names = []string{"v", "value"}
		}
	}
	return names
}

func sequenceFallback(elem types.Type) []string {
	if isError(elem) {
		errs := []string{"errs"}
		return errs
	}
	values := []string{"values", "items"}
	return values
}

// namesFromExpr names a value after what its expression reads: a field after the field
// (matches[0].id gives id), an element of a plural collection or channel after its singular
// (matches[i] gives match, <-results gives result), a map's element under a constant key
// after the key (m["data"] gives data, through a type assertion too), and a slice, array or
// map literal of named values after the first word their names share, plural
// ([]error{ErrClosed, e.Err} gives errs).
func namesFromExpr(info *types.Info, e ast.Expr) []string {
	switch x := ast.Unparen(e).(type) {
	case *ast.UnaryExpr:
		switch x.Op {
		case token.AND:
			inner := namesFromExpr(info, x.X)
			return inner
		case token.ARROW:
			channel := lastName(x.X)
			element := singular(channel)
			return element
		}
	case *ast.SelectorExpr:
		selection := info.Selections[x]
		notField := selection == nil || selection.Kind() != types.FieldVal
		if notField {
			return nil
		}
		parts := words(x.Sel.Name)
		fields := tails(parts)
		return fields
	case *ast.IndexExpr:
		indexed := info.TypeOf(x.X)
		var names []string
		if isMap(indexed) {
			names = keyNames(info, x.Index)
		}
		if !isCollection(indexed) {
			return names
		}
		collection := lastName(x.X)
		element := singular(collection)
		names = append(names, element...)
		return names
	case *ast.TypeAssertExpr:
		asserted := namesFromExpr(info, x.X)
		return asserted
	case *ast.CompositeLit:
		elements := namesFromElements(info, x)
		return elements
	}
	return nil
}

// isCollection reports whether indexing a value of type t reads an element: a slice, an
// array or a pointer to one, a map or a string. A generic function or type is indexed with
// type arguments instead.
func isCollection(t types.Type) bool {
	if t == nil {
		return false
	}
	u := t.Underlying()
	pointer, isPointer := u.(*types.Pointer)
	if isPointer {
		u = pointer.Elem().Underlying()
	}
	switch u.(type) {
	case *types.Slice, *types.Array, *types.Map:
		return true
	}
	info, ok := basicInfo(u)
	isString := ok && info&types.IsString != 0
	return isString
}

// isMap reports whether t is a map type.
func isMap(t types.Type) bool {
	if t == nil {
		return false
	}
	_, ok := t.Underlying().(*types.Map)
	return ok
}

// namesFromElements names a slice, array or map literal after the first word every
// element's name starts with, plural. Each element (a map's value) must be a named
// constant or variable; a struct literal's fields name nothing.
func namesFromElements(info *types.Info, lit *ast.CompositeLit) []string {
	litType := info.TypeOf(lit)
	if litType == nil || len(lit.Elts) == 0 {
		return nil
	}
	switch litType.Underlying().(type) {
	case *types.Slice, *types.Array, *types.Map:
	default:
		return nil
	}
	shared := ""
	for _, elt := range lit.Elts {
		value := elt
		pair, isPair := elt.(*ast.KeyValueExpr)
		if isPair {
			value = pair.Value
		}
		first := firstWordOfValue(info, value)
		if first == "" || (shared != "" && first != shared) {
			return nil
		}
		shared = first
	}
	if isVague(shared) {
		return nil
	}
	collection := plural(shared)
	names := []string{collection}
	return names
}

// firstWordOfValue is the first word, lower-cased, of the constant or variable value names,
// or "".
func firstWordOfValue(info *types.Info, value ast.Expr) string {
	var id *ast.Ident
	switch v := ast.Unparen(value).(type) {
	case *ast.Ident:
		id = v
	case *ast.SelectorExpr:
		id = v.Sel
	default:
		return ""
	}
	obj := info.Uses[id]
	switch obj.(type) {
	case *types.Const, *types.Var:
	default:
		return ""
	}
	parts := words(id.Name)
	if len(parts) == 0 {
		return ""
	}
	first := strings.ToLower(parts[0])
	return first
}

// lastName is the identifier an expression ends in: x for x, f for x.y.f, or "".
func lastName(e ast.Expr) string {
	switch x := ast.Unparen(e).(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return x.Sel.Name
	}
	return ""
}

// singular names one element of a collection named name, when the name is plural:
// matches gives match, entries gives entry, deviceIDs gives deviceID. It gives none for a
// name that isn't plural.
func singular(name string) []string {
	one := singularOf(name)
	if one == "" || isVague(one) {
		return nil
	}
	names := []string{one}
	return names
}

// singularOf is the singular of a plural name, lower-cased: reads gives read, entries entry.
// A name that isn't plural gives "".
func singularOf(name string) string {
	var one string
	switch {
	case len(name) < 3:
		return ""
	case strings.HasSuffix(name, "ies"):
		one = name[:len(name)-3] + "y"
	case strings.HasSuffix(name, "sses"), strings.HasSuffix(name, "xes"), strings.HasSuffix(name, "ches"), strings.HasSuffix(name, "shes"):
		one = name[:len(name)-2]
	case strings.HasSuffix(name, "ss"), strings.HasSuffix(name, "us"), strings.HasSuffix(name, "is"):
		return ""
	case strings.HasSuffix(name, "s"):
		one = name[:len(name)-1]
	default:
		return ""
	}
	first := []rune(one)[0]
	lowered := string(unicode.ToLower(first)) + string([]rune(one)[1:])
	if !token.IsIdentifier(lowered) {
		return ""
	}
	return lowered
}

func isByte(t types.Type) bool {
	basic, ok := types.Unalias(t).(*types.Basic)
	byteKind := ok && basic.Kind() == types.Byte
	return byteKind
}

// derivedContextNames names a context that a With function derives, of type t: ctx, then
// the derivation's noun, so that tenant.WithTenant gives tenantCtx where ctx is taken.
func derivedContextNames(name string, t types.Type) []string {
	if !isNamed(t, "context", "Context") {
		return nil
	}
	parts := words(name)
	if len(parts) < 2 || parts[0] != "With" {
		return nil
	}
	noun := lowerCamel(parts[1:])
	names := []string{"ctx", noun + "Ctx"}
	return names
}

// namesFromCallee names a call's result, of type t, after the function called: GetNode
// gives node, time.Since elapsed. A getter for a state keeps its name: sp.inUse() gives
// inUse. A lookup whose function names nothing is named after its constant key:
// q.Get("code_challenge") gives codeChallenge. A formatting call is named after what it
// formats: fmt.Sprint(want) gives wantText. An integer from a plural name counts one of
// them: refusals() gives refusalCount after refusals.
func namesFromCallee(info *types.Info, call *ast.CallExpr, t types.Type) []string {
	fun := uninstantiated(info, ast.Unparen(call.Fun))
	var id *ast.Ident
	switch callee := fun.(type) {
	case *ast.Ident:
		id = callee
	case *ast.SelectorExpr:
		id = callee.Sel
	default:
		return nil
	}
	builtin, isBuiltin := info.Uses[id].(*types.Builtin)
	isRecover := isBuiltin && builtin.Name() == "recover"
	if isRecover {
		recovered := []string{"r", "recovered"}
		return recovered
	}
	fn, ok := info.Uses[id].(*types.Func)
	if ok {
		fullName := fn.FullName()
		known := wellKnownCall(fullName)
		if known != "" {
			knownName := []string{known}
			return knownName
		}
		formatted := formattedNames(info, fullName, call)
		if len(formatted) > 0 {
			return formatted
		}
	}
	result := info.TypeOf(call)
	predicate := isBoolean(result)
	names := namesFromFunc(id.Name, predicate)
	derived := derivedContextNames(id.Name, t)
	names = append(names, derived...)
	if len(call.Args) == 0 {
		state := stateName(id.Name)
		if state != "" {
			names = append(names, state)
		}
	}
	if isLookup(id.Name) && len(call.Args) == 1 {
		key := keyNames(info, call.Args[0])
		names = append(names, key...)
	}
	counted := countName(id.Name, t)
	if counted != "" {
		names = append(names, counted)
	}
	return names
}

// formattedNames name the text a formatting call makes of one value after the value:
// fmt.Sprint(want) gives wantText, strconv.Itoa(port) portText. A one-letter name gives
// none.
func formattedNames(info *types.Info, fullName string, call *ast.CallExpr) []string {
	switch fullName {
	case "fmt.Sprint", "strconv.Itoa", "strconv.FormatInt", "strconv.FormatUint",
		"strconv.FormatFloat", "strconv.FormatBool", "strconv.Quote":
	default:
		return nil
	}
	single := len(call.Args) == 1 || (fullName != "fmt.Sprint" && len(call.Args) > 0)
	if !single {
		return nil
	}
	subject := subjectWords(info, call.Args[0])
	subjectName := camel(subject)
	if len(subjectName) < 2 {
		return nil
	}
	text := camel([]string{subjectName, "Text"})
	names := []string{text}
	return names
}

// isLookup reports whether a function's name says only that it looks up the value its
// argument keys: Get, Lookup, Value, Load, Peek. Its key then names the result. Any other
// function's argument is an input, not a key: sched.Add(time.Second) is no second.
func isLookup(name string) bool {
	switch name {
	case "Get", "get", "Lookup", "lookup", "Value", "value", "Load", "load", "Peek", "peek":
		return true
	}
	return false
}

// stateName names what a getter for a state of its receiver returns after the getter: a
// name that starts with in, on or at, called with no argument, as inUse() or InFlight(),
// gives inUse or inFlight. Called with an argument, such a name describes the argument.
func stateName(name string) string {
	parts := words(name)
	if len(parts) < 2 {
		return ""
	}
	first := strings.ToLower(parts[0])
	if first != "in" && first != "on" && first != "at" {
		return ""
	}
	state := lowerCamel(parts)
	return state
}

// countName names an integer read from a plural name after one of what it counts: calls
// gives callCount, refusals refusalCount. Any other name or type gives "".
func countName(name string, t types.Type) string {
	if t == nil {
		return ""
	}
	info, ok := basicInfo(t)
	if !ok || info&types.IsInteger == 0 {
		return ""
	}
	one := singularOf(name)
	if one == "" {
		return ""
	}
	counted := camel([]string{one, "Count"})
	return counted
}

// keyNames name the value a lookup holds under a constant key after the key: a string key by
// its words, "Content-Type" or "content_type" giving contentType, and a named constant by its
// name and each shorter ending, less a Key word: StatWaiting gives statWaiting, waiting.
func keyNames(info *types.Info, key ast.Expr) []string {
	parts := keyWords(info, key)
	if len(parts) == 0 {
		return nil
	}
	ident := constIdent(info, key)
	if ident != nil {
		names := tails(parts)
		return names
	}
	name := camel(parts)
	valid := token.IsIdentifier(name) && !isVague(name)
	if !valid {
		return nil
	}
	names := []string{name}
	return names
}

// keyWords are the words of a constant key: a named constant's name less a leading or
// trailing Key, or the words of a string that reads as a name, "dlq_reason" or "db.host".
// Any other key gives none.
func keyWords(info *types.Info, key ast.Expr) []string {
	tv := info.Types[key]
	if tv.Value == nil {
		return nil
	}
	id := constIdent(info, key)
	if id != nil {
		parts := keyless(words(id.Name))
		return parts
	}
	kind := tv.Value.Kind()
	if kind != constant.String {
		return nil
	}
	text := constant.StringVal(tv.Value)
	parts := textWords(text)
	return parts
}

// constIdent is the identifier of the named constant e refers to, or nil.
func constIdent(info *types.Info, e ast.Expr) *ast.Ident {
	var id *ast.Ident
	switch x := ast.Unparen(e).(type) {
	case *ast.Ident:
		id = x
	case *ast.SelectorExpr:
		id = x.Sel
	default:
		return nil
	}
	_, isConst := info.Uses[id].(*types.Const)
	if !isConst {
		return nil
	}
	return id
}

// keyless drops the Key word a constant used as a key is named with: userKey and KeyUser
// give user.
func keyless(parts []string) []string {
	if len(parts) > 1 && strings.EqualFold(parts[0], "key") {
		parts = parts[1:]
	}
	last := len(parts) - 1
	if last > 0 && strings.EqualFold(parts[last], "key") {
		parts = parts[:last]
	}
	return parts
}

// textWords are the words of a string that reads as a name: letters and digits, starting
// with a letter, in at most four words parted by -, _, ., / or a space. Anything else, a
// pattern or a sentence, gives none.
func textWords(text string) []string {
	const maxWords = 4
	if text == "" {
		return nil
	}
	leading := []rune(text)[0]
	if !unicode.IsLetter(leading) {
		return nil
	}
	for _, r := range text {
		alphanumeric := unicode.IsLetter(r) || unicode.IsDigit(r)
		if !alphanumeric && !strings.ContainsRune("-_./ ", r) {
			return nil
		}
	}
	var parts []string
	for _, piece := range strings.FieldsFunc(text, isSeparator) {
		pieceWords := messageWords(piece)
		parts = append(parts, pieceWords...)
	}
	if len(parts) > maxWords {
		return nil
	}
	return parts
}

// subjectWords are the words naming what an expression reads: a variable, constant or
// field's name, a lookup's constant key, a conversion's operand, the noun a call's function
// names, or, for a method whose name has none, its receiver's name. Anything else gives
// none.
func subjectWords(info *types.Info, e ast.Expr) []string {
	switch x := ast.Unparen(e).(type) {
	case *ast.Ident:
		if x.Name == "_" {
			return nil
		}
		parts := words(x.Name)
		return parts
	case *ast.SelectorExpr:
		parts := words(x.Sel.Name)
		return parts
	case *ast.StarExpr:
		inner := subjectWords(info, x.X)
		return inner
	case *ast.UnaryExpr:
		inner := subjectWords(info, x.X)
		return inner
	case *ast.TypeAssertExpr:
		inner := subjectWords(info, x.X)
		return inner
	case *ast.IndexExpr:
		key := keyWords(info, x.Index)
		return key
	case *ast.CallExpr:
		called := calledSubject(info, x)
		return called
	}
	return nil
}

// calledSubject are the words naming what a call reads: a conversion's operand, the noun its
// function names (resolveSendCap gives Send, Cap), or the receiver of a method that names
// none (released.Load() gives released).
func calledSubject(info *types.Info, call *ast.CallExpr) []string {
	funType := info.Types[call.Fun]
	if funType.IsType() {
		if len(call.Args) != 1 {
			return nil
		}
		operand := subjectWords(info, call.Args[0])
		return operand
	}
	fun := uninstantiated(info, ast.Unparen(call.Fun))
	name := lastName(fun)
	parts := words(name)
	parts = nounWords(parts)
	noun := lowerCamel(parts)
	if noun != "" && !isVague(noun) {
		return parts
	}
	sel, isSel := fun.(*ast.SelectorExpr)
	if !isSel {
		return nil
	}
	receiver := receiverName(info, sel.X)
	receiverWords := words(receiver)
	return receiverWords
}

// fallbackNames are the idiomatic short names for a basic value declared on one line and
// read on the next.
func fallbackNames(t types.Type) []string {
	if t == nil {
		return nil
	}
	if isByteSlice(t) {
		bytes := []string{"data", "buf"}
		return bytes
	}
	if isNamed(t, "time", "Time") {
		instant := []string{"t", "ts"}
		return instant
	}
	info, ok := basicInfo(t)
	if !ok {
		_, isTypeParam := t.(*types.TypeParam)
		if isTypeParam {
			values := []string{"v", "value"}
			return values
		}
		composite := compositeFallback(t)
		return composite
	}
	var names []string
	switch {
	case info&types.IsBoolean != 0:
		names = []string{"ok", "matched"}
	case info&types.IsString != 0:
		names = []string{"s", "text"}
	case info&types.IsInteger != 0:
		names = []string{"n", "count"}
	case info&types.IsFloat != 0:
		names = []string{"x", "f"}
	}
	return names
}

func isByteSlice(t types.Type) bool {
	slice, ok := t.Underlying().(*types.Slice)
	if !ok {
		return false
	}
	byteSlice := isByte(slice.Elem())
	return byteSlice
}

// basicInfo returns what kind of basic type t is: its underlying type's, or, for a type
// parameter, what every type in its constraint's type set has in common (~uint32 | ~uint64
// is an integer). ok is false when t is not basic and its type set holds a non-basic type or
// no type terms at all.
func basicInfo(t types.Type) (types.BasicInfo, bool) {
	param, isParam := t.(*types.TypeParam)
	if !isParam {
		basic, ok := t.Underlying().(*types.Basic)
		if !ok {
			return 0, false
		}
		info := basic.Info()
		return info, true
	}
	constraint := param.Constraint()
	iface, ok := constraint.Underlying().(*types.Interface)
	if !ok {
		return 0, false
	}
	info, terms := termInfo(iface)
	known := terms > 0 && info != 0
	return info, known
}

// termInfo combines the basic kinds of the type terms an interface embeds, directly or
// through embedded interfaces, and counts the terms. A non-basic term clears the result.
func termInfo(iface *types.Interface) (types.BasicInfo, int) {
	all := types.IsBoolean | types.IsInteger | types.IsUnsigned | types.IsFloat | types.IsComplex | types.IsString
	info := all
	terms := 0
	for embedded := range iface.EmbeddedTypes() {
		switch e := embedded.Underlying().(type) {
		case *types.Union:
			for term := range e.Terms() {
				terms++
				termType := term.Type()
				basic, isBasic := termType.Underlying().(*types.Basic)
				if !isBasic {
					return 0, terms
				}
				info &= basic.Info()
			}
		case *types.Interface:
			inner, innerTerms := termInfo(e)
			if innerTerms == 0 {
				continue
			}
			terms += innerTerms
			info &= inner
		case *types.Basic:
			terms++
			info &= e.Info()
		default:
			terms++
			return 0, terms
		}
	}
	return info, terms
}

// isNamed reports whether t is the named type pkgPath.name.
func isNamed(t types.Type, pkgPath, name string) bool {
	named, ok := types.Unalias(t).(*types.Named)
	if !ok {
		return false
	}
	obj := named.Obj()
	matches := obj.Pkg() != nil && obj.Pkg().Path() == pkgPath && obj.Name() == name
	return matches
}

// boolConditionNames names a whole boolean condition after what it decides: unexpected
// when the branch reports a test failure, skip when it skips the test, failed for
// err != nil || ..., and ok when it checks errors are nil and nothing else. Then come
// matched, ok and cond, which name any condition.
func boolConditionNames(info *types.Info, stmt ast.Node, cond ast.Expr) []string {
	fallback := []string{"matched", "ok", "cond"}
	ifStmt, isIf := stmt.(*ast.IfStmt)
	if isIf {
		outcome := testOutcome(info, ifStmt.Body)
		switch outcome {
		case testFails:
			names := append([]string{"unexpected"}, fallback...)
			return names
		case testSkips:
			names := append([]string{"skip"}, fallback...)
			return names
		}
	}
	either := operands(cond, token.LOR)
	if isErrorCompare(info, either[0], token.NEQ) {
		names := append([]string{"failed"}, fallback...)
		return names
	}
	both := operands(cond, token.LAND)
	allNil := len(both) > 1
	for _, operand := range both {
		if !isErrorCompare(info, operand, token.EQL) {
			allNil = false
		}
	}
	if allNil {
		names := []string{"ok", "matched", "cond"}
		return names
	}
	return fallback
}

type branchOutcome int

const (
	otherOutcome branchOutcome = iota
	testFails
	testSkips
)

// testOutcome tells what a branch does to the test it runs in: testFails when it reports a
// failure through package testing, testSkips when it skips, and otherOutcome when it does
// anything besides calls into package testing, return, break and continue.
func testOutcome(info *types.Info, body *ast.BlockStmt) branchOutcome {
	fails := false
	skips := false
	for _, stmt := range body.List {
		switch stmt := stmt.(type) {
		case *ast.ReturnStmt:
			if len(stmt.Results) > 0 {
				return otherOutcome
			}
			continue
		case *ast.BranchStmt:
			if stmt.Tok == token.BREAK || stmt.Tok == token.CONTINUE {
				continue
			}
			return otherOutcome
		case *ast.ExprStmt:
			method := testingMethod(info, stmt.X)
			switch {
			case method == "":
				return otherOutcome
			case strings.HasPrefix(method, "Fatal"), strings.HasPrefix(method, "Error"), strings.HasPrefix(method, "Fail"):
				fails = true
			case strings.HasPrefix(method, "Skip"):
				skips = true
			}
		default:
			return otherOutcome
		}
	}
	switch {
	case fails:
		return testFails
	case skips:
		return testSkips
	}
	return otherOutcome
}

// testingMethod returns the name of the package testing method e calls, through *testing.T,
// testing.TB or an interface that embeds it, or "".
func testingMethod(info *types.Info, e ast.Expr) string {
	call, isCall := e.(*ast.CallExpr)
	if !isCall {
		return ""
	}
	sel, isSel := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	if !isSel {
		return ""
	}
	fn, isFunc := info.Uses[sel.Sel].(*types.Func)
	if !isFunc {
		return ""
	}
	pkg := fn.Pkg()
	if pkg == nil {
		return ""
	}
	path := pkg.Path()
	if path != "testing" {
		return ""
	}
	name := fn.Name()
	return name
}

// operands flattens a chain of op, through parentheses: a || (b || c) gives a, b and c. Any
// other expression is a chain of one.
func operands(e ast.Expr, op token.Token) []ast.Expr {
	bin, isBin := ast.Unparen(e).(*ast.BinaryExpr)
	if !isBin || bin.Op != op {
		single := []ast.Expr{e}
		return single
	}
	left := operands(bin.X, op)
	right := operands(bin.Y, op)
	chain := append(left, right...)
	return chain
}

// isErrorCompare reports whether e compares an error with nil by op.
func isErrorCompare(info *types.Info, e ast.Expr, op token.Token) bool {
	bin, isBin := ast.Unparen(e).(*ast.BinaryExpr)
	if !isBin || bin.Op != op {
		return false
	}
	value := bin.X
	other := bin.Y
	if info.Types[value].IsNil() {
		value, other = other, value
	}
	if !info.Types[other].IsNil() {
		return false
	}
	valueType := info.TypeOf(value)
	compares := isError(valueType)
	return compares
}
