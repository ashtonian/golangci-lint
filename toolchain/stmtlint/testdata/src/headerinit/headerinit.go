package headerinit

import (
	"errors"
	"fmt"
	"strconv"
	"sync/atomic"
)

var errMissing = errors.New("missing")

func check() error            { return nil }
func first() error            { return nil }
func second() error           { return nil }
func get() any                { return nil }
func do(n int) error          { return nil }
func pair() (int, bool)       { return 0, false }
func lookup(m map[string]int) {}

func parse(s string) (int, error) {
	if n, err := strconv.Atoi(s); err == nil { // want "init clause in if header"
		return n, nil
	}
	return 0, errMissing
}

func errOnly() error {
	if err := check(); err != nil { // want "init clause in if header"
		return err
	}
	return nil
}

func mapLookup(m map[string]int) int {
	if v, ok := m["a"]; ok { // want "init clause in if header"
		return v
	}
	return 0
}

func assertion(x any) string {
	if s, ok := x.(fmt.Stringer); ok { // want "init clause in if header"
		return s.String()
	}
	return ""
}

func assign() int {
	var i int
	if i = 3; i > 2 { // want "init clause in if header"
		return i
	}
	count := 0
	if count++; count > 3 { // want "init clause in if header"
		return count
	}
	return 0
}

func switches(s string, x any) int {
	switch n := len(s); n { // want "init clause in switch header"
	case 0:
		return 0
	}
	switch b, ok := pair(); { // want "init clause in switch header"
	case ok:
		return b
	}
	switch y := get(); v := y.(type) { // want "init clause in switch header"
	case int:
		return v
	}
	switch v := x.(type) {
	case int:
		return v
	}
	for i := 0; i < 3; i++ {
		_ = i
	}
	return 1
}

func multiline() error {
	if err := do( // want "init clause in if header"
		1,
	); err != nil {
		return err
	}
	return nil
}

func inCase(m map[string]int, k int) int {
	switch k {
	case 1:
		if v, ok := m["a"]; ok { // want "init clause in if header"
			return v
		}
	}
	return 0
}

func elseIf(a, b int) int {
	if x := a; x > 0 { // want "init clause in if header"
		return x
	} else if y := b; y > 0 { // want "init clause in if header"
		return y
	}
	return 0
}

func declaredLater() int {
	if n, ok := pair(); ok { // want "init clause in if header"
		return n
	}
	n := 2
	return n
}

func outerUsedAfter(flag bool) error {
	err := first()
	if flag {
		if err := second(); err != nil { // want "init clause in if header"
			return err
		}
		return err
	}
	return nil
}

func outerUnused(flag bool) error {
	err := first()
	if err != nil {
		return err
	}
	if flag {
		if err := second(); err != nil { // want "init clause in if header"
			return err
		}
	}
	return nil
}

func commented() bool {
	if _, ok := pair(); /* why */ ok { // want "init clause in if header"
		return true
	}
	return false
}

func withGoto(n int) int {
	if n > 0 {
		goto done
	}
	if m, ok := pair(); ok { // want "init clause in if header"
		return m
	}
done:
	return n
}

func reuseDead() error {
	n, err := pair()
	_ = n
	if !err {
		return nil
	}
	if err := first(); err != nil { // want "init clause in if header"
		return err
	}
	if err := second(); err != nil { // want "init clause in if header"
		return err
	}
	return nil
}

func reuseError() error {
	err := first()
	if err != nil {
		return err
	}
	if err := second(); err != nil { // want "init clause in if header"
		return err
	}
	if v, err := atoiErr("1"); err != nil { // want "init clause in if header"
		return fmt.Errorf("%d: %w", v, err)
	}
	return nil
}

func reuseLive() error {
	err := first()
	if err := second(); err != nil { // want "init clause in if header"
		return err
	}
	return err
}

func reuseCaptured() error {
	err := first()
	defer func() { _ = err }()
	if err := second(); err != nil { // want "init clause in if header"
		return err
	}
	return nil
}

func reuseOverwritten() error {
	err := first()
	if err := second(); err != nil { // want "init clause in if header"
		return err
	}
	err = first()
	return err
}

func atoiErr(s string) (int, error) { return strconv.Atoi(s) }

type bounded struct{ n int }

func (b *bounded) Bound() int { return b.n }

func report(args ...any) {}

// The block's got is still read afterwards, so the clause's got moves under a name of its
// own, and every use in the statement takes it.
func gotLive(b *bounded) {
	got := "label"
	if got := b.Bound(); got != 3 { // want "init clause in if header"
		report("Bound", got)
	}
	report(got)
}

// The goto lands before the statement, so a declaration in front of it sits after the
// label and nothing jumps over it.
func gotoBefore(n int) int {
	if n > 0 {
		goto done
	}
	n++
done:
	n--
	if m, ok := pair(); ok { // want "init clause in if header"
		return m + n
	}
	return n
}

// A label in a nested block can't be jumped into from outside it, and a backward goto
// takes variables out of scope.
func gotoNested(n int) int {
again:
	for n > 0 {
		n--
		if n == 3 {
			goto again
		}
		if n == 5 {
			goto inner
		}
		continue
	inner:
		n -= 2
	}
	if m, ok := pair(); ok { // want "init clause in if header"
		return m + n
	}
	return n
}

// The statement is the goto's target: a declaration in front of it would sit between them.
func gotoTarget(n int) int {
	if n > 0 {
		goto check
	}
	n++
check:
	if m, ok := pair(); ok { // want "init clause in if header: .*\\(no automatic fix: a goto before the statement jumps"
		return m + n
	}
	return n
}

type reply struct{ code int }

func fetch(key string) (reply, bool) { return reply{}, key != "" }

// An else-if's work goes at the top of a new else block, and the rest of the chain moves
// in with it; what the chain holds waits for the next run.
func lookupChain(primary, fallback string) int {
	if primary == "" {
		return 0
	} else if r, ok := fetch(fallback); ok { // want "init clause in if header"
		if code := r.code; code > 0 { // want "init clause in if header"
			return code
		}
		msg := `two
lines`
		return len(msg)
	} else {
		return -1
	}
}

// The second clause shares ok with the first, so their fixes are one group, and the block
// declares its s again later: that declaration becomes an assignment.
func mergeAfterJoin(a, b any) string {
	if n, ok := a.(int); ok { // want "init clause in if header"
		_ = n
		return "int"
	}
	if s, ok := a.(string); ok { // want "init clause in if header"
		return s
	}
	s := fmt.Sprint(b)
	return s
}

const featFlagMinTimeout uint32 = 1 << 15

// The block's got and want have another type, so the clause's take a qualifier from what it
// reads: the constant, for want too, whose value reads nothing.
func bits(report func(string)) {
	got, want := uint16(1<<4), uint16(1<<4)
	if got != want {
		report("bundle")
	}
	if got, want := featFlagMinTimeout, uint32(1<<15); got != want { // want "init clause in if header"
		report("min timeout")
	}
}

// A map's element under a constant key is named after the key, and a plural function's
// integer counts one of what it names; got for a method with no noun takes its receiver's.
func renamedReads(m map[string]int, refusals func() int, released *atomic.Int64, report func(int64)) {
	v, got := "x", "y"
	report(int64(len(v) + len(got)))
	if v, ok := m["data"]; ok { // want "init clause in if header"
		report(int64(v))
	}
	if got := refusals(); got != 2 { // want "init clause in if header"
		report(int64(got))
	}
	if got := released.Load(); got != 1 { // want "init clause in if header"
		report(got)
	}
}

func unmarshal(data []byte, into *string) error { return nil }

// A clause err that can't land in the block, the outer err being live, takes its call's
// error name; a later clause of the same call assigns that error again once it is dead.
func decodeGrant(override, delegation []byte) (string, error) {
	var out string
	n, err := strconv.Atoi("1")
	if err := unmarshal(override, &out); err != nil { // want "init clause in if header"
		return "", fmt.Errorf("unmarshal override: %w", err)
	}
	if err := unmarshal(delegation, &out); err != nil { // want "init clause in if header"
		return "", fmt.Errorf("unmarshal delegation: %w", err)
	}
	out += strconv.Itoa(n)
	return out, err
}

type tally struct{ n atomic.Int64 }

// A clause whose own name a later clause of another type needs takes a name of its own; a
// later reading of the same value assigns it again.
func tallies(s *tally, count func() int) bool {
	if got := s.n.Load(); got != 1 { // want "init clause in if header"
		return false
	}
	if got := count(); got != 2 { // want "init clause in if header"
		return false
	}
	s.n.Add(1)
	if got := s.n.Load(); got != 2 { // want "init clause in if header"
		return false
	}
	return true
}

// A clause whose name would hide a named result takes a name of its own.
func scanAll(rows []string, scan func(string) error) (err error) {
	for _, r := range rows {
		if err := scan(r); err != nil { // want "init clause in if header"
			return err
		}
	}
	return nil
}

type errer interface{ Err() error }

// A clause the block declares again takes a name of its own when a closure in that later
// declaration declares the name too: the merged variable would cover the closure.
func runOwned(ctx errer, run func(func() error) error) error {
	if err := ctx.Err(); err != nil { // want "init clause in if header"
		return err
	}
	err := run(func() error {
		err := first()
		return err
	})
	return err
}

// A clause a closure later in the block would hide takes a name of its own.
func laterClosure(each func(func() error)) error {
	if err := check(); err != nil { // want "init clause in if header"
		return err
	}
	each(func() error {
		err := second()
		return err
	})
	return nil
}

// A dead outer variable that a clause declaring something new can't assign gives way to a
// name of its own, rather than a declaration hiding it.
func loadEach(times int) (int64, error) {
	_, err := strconv.ParseInt("0", 10, 64)
	if err != nil {
		return 0, err
	}
	for range times {
		if n, err := strconv.ParseInt("1", 10, 64); err != nil { // want "init clause in if header"
			return n, err
		}
	}
	return 0, nil
}

// A directive on its own line above the if covers the init clause, which the fix leaves on
// the line after it.
func directiveAboveHeader(x any) int {
	//nolint:forcetypeassert // only ints reach here
	if n, ok := x.(int); ok { // want "init clause in if header"
		return n
	}
	return 0
}

// A comment trailing the header goes with an init clause that makes a call, unless the
// condition the if keeps makes one too: either may be what it describes.
func keptCall(x any) bool {
	if s, ok := describe(x); ok && s.String() != "" { // want "init clause in if header"
		return true
	}
	return false
}

func describe(x any) (fmt.Stringer, bool) {
	s, ok := x.(fmt.Stringer)
	return s, ok
}

// An init clause that only reads a value leaves the comment on the branch it describes.
func readsOnly(counters map[string]int, peak int) int {
	if v := counters["peak"]; v > peak { // want "init clause in if header"
		peak = v
	}
	return peak
}

// A directive trailing the header covers the init clause the fix would move.
func assertDirective(x any) int {
	if n, ok := x.(int); ok { //nolint:forcetypeassert // want "init clause in if header: .*\\(no automatic fix: a //nolint"
		return n
	}
	return 0
}

func readNames() ([]string, error)     { return nil, nil }
func readOne(name string) (int, error) { return 0, nil }
func writeOut(path string) error       { return nil }

// The function's err was last read above a nested declaration of its own name, so the
// hoisted clause doesn't assign it: that mention would bring the nested err inside the span
// vet's shadow checks. The clause takes its call's name instead.
func wroteAll(out string) (int, error) {
	names, err := readNames()
	if err != nil {
		return 0, err
	}
	total := 0
	for _, name := range names {
		n, err := readOne(name)
		if err != nil {
			continue
		}
		total += n
	}
	if err := writeOut(out); err != nil { // want "init clause in if header"
		return 0, err
	}
	return total, nil
}

// An argument nothing has read isn't overwritten either, which staticcheck reports.
func rendered(path string, err error) error {
	if err := writeOut(path); err != nil { // want "init clause in if header"
		return err
	}
	return nil
}

func withTx(fn func() error) error { return fn() }

// A closure in the clause's value keeps its own declarations: its err lies below the outer
// err's last read, so assigning the outer err would bring it into view.
func closureInClause() error {
	err := first()
	if err != nil {
		return err
	}
	if err := withTx(func() error { // want "init clause in if header"
		v, err := atoiErr("2")
		if err != nil {
			return err
		}
		_ = v
		return nil
	}); err != nil {
		return err
	}
	return nil
}
