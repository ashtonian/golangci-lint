package returnexpr

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

type Server struct{ addr string }

type Config struct{ name string }

type Point struct{ x, y int }

type Dur int64

type holder struct{ inner Point }

func read(path string) ([]byte, error)         { return nil, nil }
func parseConfig(data []byte) (*Config, error) { return nil, nil }
func step() error                              { return nil }
func count() int                               { return 0 }
func name() string                             { return "" }
func countErr() (int, error)                   { return 0, nil }

func NewServer(addr string) *Server {
	return &Server{addr: addr} // want "return of a composite literal"
}

func load(path string) (*Config, error) {
	data, err := read(path)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err) // want "return of a call result"
	}
	return parseConfig(data) // want "return of a call result"
}

func check(n int) error {
	if n < 0 {
		return errors.New("negative") // want "return of a call result"
	}
	return nil
}

func captured() (int, error) {
	var err error
	defer func() { _ = err }()
	err = step()
	if err != nil {
		return 0, fmt.Errorf("step: %w", err) // want "return of a call result"
	}
	return 1, nil
}

func size(items []int) (n int) {
	return len(items) // want "return of a call result"
}

func run() (err error) {
	return fmt.Errorf("run") // want "return of a call result"
}

func allowed(s *Server, h holder) (any, error) {
	if s == nil {
		return nil, io.EOF
	}
	if s.addr == "" {
		return s.addr, nil
	}
	if h.inner.x > 0 {
		return h.inner.x, nil
	}
	if h.inner.y > 0 {
		return -1, nil
	}
	return Point{}, nil
}

func origin() *Point {
	p := &Point{}
	return p
}

// The variable a pointer points to is an existing value, as a field is; the target of a
// pointer a call returns is not.
func pointee(s *string, h *holder) (string, Point) {
	if s == nil {
		return "", *origin() // want "return of a computed value"
	}
	return *s, h.inner
}

func pointeeField(w struct{ p *Point }) Point {
	return *w.p
}

func (p Point) Equal(q Point) bool {
	return p.x == q.x && p.y == q.y // want "return of a computed value"
}

func sorted(xs []int) {
	sort.Slice(xs, func(i, j int) bool {
		return xs[i] < xs[j] // want "return of a computed value"
	})
}

func (d Dur) Seconds() int64 {
	return int64(d) // want "return of a conversion"
}

func pair() (int, string) {
	return count(), name() // want "return of a call result" "return of a call result"
}

func swap() (a, b int) {
	return b + 1, a + 1 // want "return of a computed value" "return of a computed value"
}

func both() (n int, err error) {
	return countErr() // want "return of a call result"
}

func outer() error {
	err := step()
	inner := func() error {
		return fmt.Errorf("inner: %w", err) // want "return of a call result"
	}
	_ = inner
	return err
}

func withGoto(n int) int {
	if n > 0 {
		goto done
	}
	return count() // want "return of a call result"
done:
	return n
}

func (p Point) Sum() int { return p.x + p.y } // want "return of a computed value"

var factories = map[string]func() *Server{
	"a": func() *Server { return &Server{} }, // want "return of a composite literal"
}

type dialCell struct{}

func dialWith() *dialCell { return nil }

func dialOn() *dialCell {
	return dialWith() // want "return of a call result"
}

type Option func(*Server)

func WithAddr(addr string) Option {
	return func(s *Server) {} // want "return of a function literal"
}

// A constant is an existing value: returning one needs no variable.
func transfers(short bool) uint64 {
	if short {
		return 1 << 12
	}
	return 1 << 16
}

func timeout() time.Duration {
	return 5 * time.Second
}

type Flag bool

// An untyped comparison or shift takes the result type in the return; on its own line it
// would take its default type, so the declaration spells the result type.
func sameFlag(a, b int) Flag {
	return a == b // want "return of a computed value"
}

func samePlain(a, b int) bool {
	return a == b // want "return of a computed value"
}

func lowMask(n uint) uint64 {
	return 1<<n - 1 // want "return of a computed value"
}

func ones[T ~uint32](n uint) T {
	return 1<<n - 1 // want "return of a computed value"
}

func deadline() time.Duration {
	n := uint(3)
	return 1 << n // want "return of a computed value"
}

func shadowedType(a, b int) Flag {
	Flag := 0
	_ = Flag
	return a == b // want "return of a computed value: assign it to a named variable on its own line, then return the variable \\(no automatic fix: the variable needs its type written out, and this file has no name for that type here\\)"
}

type guarded struct {
	mu sync.Mutex
	n  int
}

type counted struct{ hits atomic.Int64 }

// A value that holds a lock is returned as it is: returning a variable copies the lock.
func newGuarded() guarded {
	return guarded{n: 1}
}

func newCounted() [2]counted {
	return [2]counted{} // empty: an existing value
}

func pairGuarded() (guarded, error) {
	return newGuarded(), nil
}

func newGuardedPtr() *guarded {
	return &guarded{n: 1} // want "return of a composite literal"
}

func parseGuarded() (guarded, error) { return newGuarded(), nil }

func reparse() (guarded, error) {
	return parseGuarded()
}

func guardedErr(name string) (guarded, error) {
	return newGuarded(), fmt.Errorf("parsing %s", name) // want "return of a call result: .*\\(no automatic fix: an operand before it holds a lock, so it stays in the return, and it runs first\\)"
}

func errThenGuarded(name string) (error, guarded) {
	return fmt.Errorf("parsing %s", name), newGuarded() // want "return of a call result"
}

const (
	relSuccess = "success"
	relFailure = "failure"
)

// Expression names: shared leading words of constants, a field, a plural collection's
// element, an alias, and fallbacks for collections nothing names.
func relations(ok bool) ([]string, error) {
	if ok {
		return []string{relSuccess}, nil // want "return of a composite literal"
	}
	return []string{relFailure, relSuccess}, errors.New("failed") // want "return of a composite literal" "return of a call result"
}

var errMissing = errors.New("missing")

type wrapped struct{ err error }

func (w *wrapped) Unwrap() []error {
	return []error{errMissing, w.err} // want "return of a composite literal"
}

type match struct{ id, tenant int }

func firstMatch(matches []match) (int, int) {
	return matches[0].id, matches[0].tenant // want "return of a computed value" "return of a computed value"
}

func pick(users []string, i int) string {
	return users[i] // want "return of a computed value"
}

type Handler = func(int) error

func New() Handler {
	return func(int) error { return nil } // want "return of a function literal"
}

func payload() (map[string]any, []string) {
	return map[string]any{"a": 1}, []string{"x"} // want "return of a composite literal" "return of a composite literal"
}

func build() struct{ a int } {
	return struct{ a int }{a: 1} // want "return of a composite literal: assign it to a named variable on its own line, then return the variable \\(no automatic fix: no name for it follows from its function, call, type or expression\\)"
}

func remove(path string) error { return nil }

// In a closure the enclosing function's err isn't the closure's to assign, and a new err
// would hide it: the error is named after its call, or, for one fmt.Errorf makes, after the
// operation its message names, and errors.Join's is joinedErr. A callee too short to say
// anything names nothing.
func cleanup(paths []string, register func(func() error), fn func() error) error {
	err := step()
	register(func() error {
		return remove(paths[0]) // want "return of a call result"
	})
	register(func() error {
		return fmt.Errorf("cleanup: %w", err) // want "return of a call result"
	})
	register(func() error {
		return errors.Join(err, io.EOF) // want "return of a call result"
	})
	register(func() error {
		return fn() // want "return of a call result: .*\\(no automatic fix: the err in scope belongs to an enclosing function"
	})
	return err
}

// The function's err is dead here but declared further out, so := would hide it: the new
// name is declared on its own and the call assigns both.
func loadFirst(paths []string) (*Config, error) {
	err := step()
	if err != nil {
		return nil, err
	}
	for _, p := range paths {
		if p != "" {
			return load(p) // want "return of a call result"
		}
	}
	return nil, nil
}

func lookupAll(keys []string) (map[string][]int, error) { return nil, nil }

func firstLookup(groups [][]string) (map[string][]int, error) {
	err := step()
	if err != nil {
		return nil, err
	}
	for _, keys := range groups {
		if len(keys) > 0 {
			return lookupAll(keys) // want "return of a call result"
		}
	}
	return nil, nil
}

func poll(cond func() bool) {}

func orderAt() (string, error) { return "", nil }

// A one-line block of several statements is split, each statement on its own line.
func pollOrder() {
	poll(func() bool { got, err := orderAt(); return err == nil && got == "x" }) // want "return of a computed value"
}

type counter struct{ n int }

func (c *counter) next() int { c.n++; return c.n * 2 } // want "return of a computed value"

func either(first, second func() int) {}

// Two blocks on one line: the second is split by the next run.
func pair2() {
	either(func() int { n := 1; return n + 1 }, func() int { m := 2; return m * 2 }) // want "return of a computed value" "return of a computed value: .*\\(no automatic fix: it shares its line with a block another fix splits"
}

type redirector struct{}

func (redirector) To(path string) error { return nil }

type fiberCtx struct{}

func (fiberCtx) Redirect() redirector { return redirector{} }

// The callee To is too short to name the error, so its receiver's call names it too.
func routes(c fiberCtx, register func(func() error)) error {
	err := step()
	register(func() error {
		return c.Redirect().To("/admin/") // want "return of a call result"
	})
	return err
}

var ErrDeliveryFailed = errors.New("delivery failed")

type ViewError struct{ Detail string }

func (e *ViewError) Error() string { return e.Detail }

// An error errors.New or fmt.Errorf makes is named after the operation its message starts
// with, else after the sentinel it wraps, and a value of an error type after the type.
func deliver(register func(func() error)) error {
	err := step()
	register(func() error {
		return errors.New("drain the pipe: injected") // want "return of a call result"
	})
	register(func() error {
		return fmt.Errorf("%w: %v", ErrDeliveryFailed, err) // want "return of a call result"
	})
	register(func() error {
		return &ViewError{Detail: "stale"} // want "return of"
	})
	return err
}

type valuer struct{ x any }

func (v valuer) Interface() any { return v.x }

// A pointer, a function or an interface value whose expression and type name nothing takes
// Go's short names, or its receiver's.
func strp(s string) *string {
	return &s // want "return of"
}

func wrap(fn func() int) func() int {
	return func() int { // want "return of a function literal"
		n := fn()
		return n
	}
}

func unwrap(rv valuer) (any, error) {
	return rv.Interface(), nil // want "return of a call result"
}

// A message without a colon names the failure whole, less a parenthetical and the words that
// say it failed; a long one names its subject, the words before its first verb, and one with
// neither names nothing. A later part before a colon follows the first.
func fakes(register func(func() error), tenant string) error {
	err := step()
	register(func() error {
		return errors.New("db down") // want "return of a call result"
	})
	register(func() error {
		return fmt.Errorf("skipped (config not loaded)") // want "return of a call result"
	})
	register(func() error {
		return errors.New("replay child failed to stop") // want "return of a call result"
	})
	register(func() error {
		return errors.New("no field with db column") // want "return of a call result"
	})
	register(func() error {
		return fmt.Errorf("tenant %s moved during the reparent of its group", tenant) // want "return of a call result"
	})
	register(func() error {
		return errors.New("phase lost the boot cancellation context") // want "return of a call result: .*\\(no automatic fix: the err in scope belongs to an enclosing function"
	})
	return err
}

func appendRows(register func(func() error)) error {
	err := step()
	duckdbErr := step()
	register(func() error {
		return fmt.Errorf("duckdb: append row: %w", duckdbErr) // want "return of a call result"
	})
	if err != nil {
		return err
	}
	return duckdbErr
}

// A message part that only names the package says less than the operation after it, a
// sentinel or a wrapped error, so it names the error last.
func flushRows(register func(func() error)) error {
	err := step()
	register(func() error {
		return fmt.Errorf("returnexpr: flush rows: %w", err) // want "return of a call result"
	})
	register(func() error {
		return fmt.Errorf("returnexpr: %w", errTruncated) // want "return of a call result"
	})
	register(func() error {
		return fmt.Errorf("returnexpr: %w", err) // want "return of a call result"
	})
	return err
}

func validateAll[T any](items []T) error { return nil }

// A generic function names the error as itself.
func validateLater(register func(func() error)) error {
	err := step()
	register(func() error {
		return validateAll[int](nil) // want "return of a call result"
	})
	return err
}

func indexFunc(s string, f func(rune) bool) int { return -1 }

// A literal named only as a function, as indexFunc's f, names its result after the value.
func firstSpace(s string) int {
	i := indexFunc(s, func(r rune) bool {
		return r == ' ' || r == '\t' // want "return of a computed value"
	})
	return i
}

func doubler() func(int) int {
	fn := func(x int) int {
		return x * 2 // want "return of a computed value"
	}
	return fn
}

type grower struct{ size int }

func (g *grower) Size() int { return g.size }

func (g *grower) Grow() { g.size++ }

// A return reading what a dead variable already holds assigns it.
func lastSize(x *grower) int {
	size := x.Size()
	if size == 0 {
		return 0
	}
	x.Grow()
	return x.Size() // want "return of a call result"
}

// A second call's error assigns the error the first declared once its value is dead.
func removeBoth(paths []string, register func(func() error)) error {
	err := step()
	register(func() error {
		removeErr := remove(paths[0])
		if removeErr != nil {
			return removeErr
		}
		return remove(paths[1]) // want "return of a call result"
	})
	return err
}

// An append assigns its result back to the slice it appends to.
func extend(base []string, wide bool) []string {
	fields := []string{"id"}
	if wide {
		return append(fields, "wide") // want "return of a call result"
	}
	return append(fields, base...) // want "return of a call result"
}

// So does an append to a slice of a variable.
func closeObject(b []byte) []byte {
	return append(b[:len(b)-1], '}') // want "return of a call result"
}

// A slice a closure holds takes a name of its own: assigning it would change what the
// closure reads.
func heldSlice(xs []int) ([]int, func() int) {
	count := func() int { return len(xs) } // want "return of a call result"
	return append(xs, 1), count            // want "return of a call result"
}

// So does a slice another operand of the return reads.
func readTwice(xs []int, n int) ([]int, []int) {
	return append(xs, n), xs // want "return of a call result"
}

func cloneOf(m map[string]int) map[string]int { return m }

// A function's leading verb names the call, not what it returns.
func CloneValues(m map[string]int) map[string]int {
	return cloneOf(m) // want "return of a call result"
}

// So does the to of a conversion after it, for a predicate too.
func CoerceToBool(s string) bool {
	return s != "" && s != "0" // want "return of a computed value"
}

func tally(m map[string]int) int { return 0 }

// A lint directive covers a line, and the fix would spread the line's code over two, so
// which part it suppresses can't be told: one trailing the statement,
func trailingDirective(m map[string]int) int {
	return tally(m) //nolint:gosec // want "return of a call result: .*\\(no automatic fix: a //nolint"
}

// one on its own line above a statement the fix would put two statements in front of,
func directiveAboveTwo(m, other map[string]int) (mine, theirs int) {
	//nolint:gosec // the caller bounds both
	return tally(m), tally(other) // want "return of a call result: .*\\(no automatic fix: a //nolint" "return of a call result: .*\\(no automatic fix: a //nolint"
}

// and one after a one-line block the fix would split. A directive on its own line above
// goes on covering the one statement the fix puts in front: it starts where the return did.
func directiveAbove(m map[string]int) int {
	//nolint:gosec // the caller bounds m
	return tally(m) // want "return of a call result"
}

func directiveAfterBlock(m map[string]int) int { return tally(m) } //nolint:unused // want "return of a call result: .*\\(no automatic fix: a //nolint"

var errTruncated = errors.New("truncated")

// A comment trailing the return goes with the moved operand, unless the return keeps a
// sentinel the comment may be about. A local variable only passes through.
func truncated(rows []int) (int, error) {
	return len(rows) + 1, errTruncated // want "return of a computed value"
}

func started(svc *Server) (*Server, error) {
	return svc, step() // want "return of a call result"
}

type Blob struct{}

// A function's leading marshal names the call: MarshalJSON's []byte is data.
func (Blob) MarshalJSON() ([]byte, error) {
	return []byte(`{}`), nil // want "return of a conversion"
}

type ctxKey struct{}

// A context a With function derives is ctx, or after the derivation where ctx is taken.
func scopedContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, ctxKey{}, 1) // want "return of a call result"
}

type coder struct{}

func (coder) WrapWithCode(n int) int { return n }

// A preposition after the verb names how, not what the call returns.
func codedValue(c coder) int {
	return c.WrapWithCode(3) // want "return of a call result"
}

func checkCharge(n int) error {
	if n < 0 {
		return errTruncated
	}
	return nil
}

func readGrant(b []byte) ([]byte, error) {
	if len(b) == 0 {
		return nil, io.EOF
	}
	return b, nil
}

// The function's err was last read above a nested declaration of its own name, so the
// return doesn't assign it: that mention would bring the nested err inside the span vet's
// shadow checks. The error takes its call's name instead.
func charged(b []byte, n int) (int, error) {
	err := checkCharge(n)
	if err != nil {
		return 0, err
	}
	if n > 0 {
		g, err := readGrant(b)
		if err != nil {
			return 0, err
		}
		n = len(g)
	}
	return n, checkCharge(n) // want "return of a call result"
}

// An argument nothing has read isn't overwritten either, which staticcheck reports.
func renders(status int, err error) error {
	return checkCharge(status) // want "return of a call result"
}

// One the function has read is the function's to assign, and so is one the return reads.
func rewrapped(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("rewrapped: %w", err) // want "return of a call result"
}

func keyed(key string, err error) error {
	return fmt.Errorf("%s: %w", key, err) // want "return of a call result"
}

// An unexported sentinel names the error that wraps it, as an exported one does.
func classified(b []byte, n int) (int, error) {
	err := checkCharge(n)
	if err != nil {
		return 0, err
	}
	if n > 0 {
		g, err := readGrant(b)
		if err != nil {
			return 0, err
		}
		n = len(g)
	}
	return n, fmt.Errorf("%w: %d rows", errTruncated, n) // want "return of a call result"
}

type codedError struct{ code int }

func (e *codedError) Error() string { return "coded" }

var errCoded = &codedError{code: 7}

// Where err can't take it, an error is named after what its message wraps: a sentinel of
// any error type, the call that makes the error, or a local error variable, which the fix
// assigns in place as it would err.
func wrappedNames(ctx context.Context, b []byte, n int) (int, error) {
	err := checkCharge(n)
	if err != nil {
		return 0, err
	}
	if n > 0 {
		g, err := readGrant(b)
		if err != nil {
			return 0, err
		}
		n = len(g)
	}
	switch n {
	case 1:
		return n, fmt.Errorf("%w: one", errCoded) // want "return of a call result"
	case 2:
		return n, fmt.Errorf("%v: %w", n, ctx.Err()) // want "return of a call result"
	}
	chargeErr := checkCharge(n)
	if chargeErr != nil {
		return n, fmt.Errorf("charge %d: %w", n, chargeErr) // want "return of a call result"
	}
	return n, nil
}

// A named result is assigned only where vet's shadow stays quiet: the nested err below
// lies past the result's last mention, and assigning the result at the last return would
// bring it into view, so the wrapped error is named after its variable instead.
func namedResult(n int) (ok bool, err error) {
	err = checkCharge(n)
	if err != nil {
		return false, err
	}
	if n > 0 {
		g, err := readGrant(nil)
		if err != nil {
			return false, err
		}
		n = len(g)
	}
	chargeErr := checkCharge(n)
	if chargeErr != nil {
		return false, fmt.Errorf("charge: %w", chargeErr) // want "return of a call result"
	}
	return true, nil
}

// An else-if's init clause declares an err nested in the outer one's block, as any
// declaration there does, and it stays nested when headerinit moves it into an else block
// of its own; assigning the outer err below it would bring it into view.
func elseIfClause(b []byte) (int, error) {
	n := len(b)
	err := checkCharge(n)
	if err == nil {
		n++
	} else if g, err := readGrant(b); err == nil {
		n = len(g)
	} else {
		return 0, err
	}
	if n > 3 {
		return 0, fmt.Errorf("grants: %d", n) // want "return of a call result"
	}
	return n, nil
}
