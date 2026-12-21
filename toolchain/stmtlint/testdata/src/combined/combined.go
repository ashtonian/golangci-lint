package combined

import (
	"errors"
	"fmt"
)

var errX = errors.New("x")

func a() error              { return nil }
func b() error              { return nil }
func ok() bool              { return true }
func size() int             { return 0 }
func measure() (int, error) { return 0, nil }

// Each fix alone declares err; together they declare it once and assign it after.
func chain() error {
	if err := a(); err != nil { // want "init clause in if header"
		return err
	}
	if err := b(); err != nil { // want "init clause in if header"
		return err
	}
	if b() != nil { // want "call in if condition"
		return errX
	}
	return nil
}

// A later declaration in the block reuses the hoisted variable.
func laterMixed() (int, error) {
	if err := a(); err != nil { // want "init clause in if header"
		return 0, err
	}
	n, err := measure()
	return n, err
}

func laterAll() error {
	if err := a(); err != nil { // want "init clause in if header"
		return err
	}
	err := b()
	return err
}

// A nested statement after the planned err assigns it.
func nestedAfter(xs []int) error {
	if err := a(); err != nil { // want "init clause in if header"
		return err
	}
	for range xs {
		if err := b(); err != nil { // want "init clause in if header"
			return err
		}
	}
	return nil
}

// Inside the statement whose err is still read afterwards, nothing assigns it: the inner
// clause's err moves under a name of its own.
func nestedInside() error {
	if err := a(); err != nil { // want "init clause in if header"
		if err := b(); err != nil { // want "init clause in if header"
			return err
		}
		return err
	}
	return nil
}

// A return in a nested block assigns the planned err rather than declaring another.
func wrapNested() error {
	if err := a(); err != nil { // want "init clause in if header"
		return err
	}
	if ok() {
		return fmt.Errorf("wrapped") // want "return of a call result"
	}
	return nil
}

// The block's own err is dead after the first check, so the condition's call assigns it.
func blockErr() error {
	n, err := measure()
	if err != nil {
		return err
	}
	_ = n
	if b() != nil { // want "call in if condition"
		return errX
	}
	return nil
}

type Op func() int

// The inner return moves with the literal; it is fixed on the next run.
func makeOp() Op {
	return func() int { // want "return of a function literal"
		return size() + 1 // want "return of a computed value"
	}
}

func labeled() int {
L:
	switch n := size(); n { // want "init clause in switch header"
	case 0:
		break L
	}
	return 0
}

type sized struct{ n int }

func (s *sized) Size() int { return s.n }

func guardWithInit(m map[string]*sized, k string) bool {
	if v, found := m[k]; found && v.Size() > 0 { // want "init clause in if header" "call in if condition"
		return true
	}
	return false
}

type bounded struct{ n int }

func (b *bounded) Bound() int { return b.n }

func pick(n int) int { return n }

// The renamed variable sits in the condition work, which moves with the new name, and in a
// nested clause, which the next run moves.
func renameWithWork(b *bounded) string {
	got := "label"                                  // want "variable declared only to return an existing value"
	if got := b.Bound(); got > 0 && pick(got) > 1 { // want "init clause in if header" "call in if condition"
		if v := pick(got); v > 2 { // want "init clause in if header"
			return "high"
		}
		return "low"
	}
	return got
}

// The outer got moves under a fresh name, so the nested clause can't assign it: past the
// rename, got is the function's string, which a nested got would hide, so the nested clause
// takes a name of its own too.
func renameThenNested(b *bounded) string {
	got := "label"                 // want "variable declared only to return an existing value"
	if got := b.Bound(); got > 0 { // want "init clause in if header"
		if got := b.Bound() + 1; got > 1 { // want "init clause in if header"
			return "high"
		}
		return "low"
	}
	return got
}

// An err a moved clause declares is assigned only where vet's shadow stays quiet. The
// else-if's err stays nested, in an else block of its own, below the moved one's last read,
// so the return after it names its error instead of assigning it.
func parseEach(fields []string) ([]int, error) {
	var out []int
	for _, f := range fields {
		if n, err := measure(); err == nil { // want "init clause in if header"
			if n == 0 {
				return nil, fmt.Errorf("zero: %s", f) // want "return of a call result"
			}
			out = append(out, n)
		} else if m, err := measure(); err == nil { // want "init clause in if header"
			out = append(out, m)
		} else {
			return nil, err
		}
		if len(out) > 3 {
			return nil, fmt.Errorf("too many: %s", f) // want "return of a call result"
		}
	}
	return out, nil
}

// A constant's variable goes while the call beside it moves to a line of its own, and a
// local's goes beside an operand that only computes.
func constantBesideCall() (int, error) {
	// want +1 "variable declared only to return an existing value"
	n := 5
	return n, a() // want "return of a call result"
}

func localBesideComputed(total, extra int) (int, int) {
	// want +1 "variable declared only to return an existing value"
	v := total
	return v, total + extra // want "return of a computed value"
}

// The hoisted err takes the later declaration's name, so the later declaration would
// become an assignment; it goes instead, in the same fix.
func mergedDecl() (int, error) {
	if err := a(); err != nil { // want "init clause in if header"
		return 0, err
	}
	err := errX // want "variable declared only to return an existing value"
	return 0, err
}

// The hoisted got is renamed, so the value's text would read the outer got.
func renamedValue(b *bounded) int {
	got := 1                       // want "variable declared only to return an existing value"
	if got := b.Bound(); got > 0 { // want "init clause in if header"
		v := got // want "variable declared only to return an existing value: return the value directly \\(no automatic fix: another fix declares or renames a name it reads; run the fix again after that one\\)"
		return v
	}
	return got
}

func movedReturn() int {
	if pick(func() int { // want "call in if condition"
		n := size() + 1
		v := n // want "variable declared only to return an existing value: return the value directly \\(no automatic fix: it sits inside code another fix moves; run the fix again after that one\\)"
		return v
	}()) > 0 {
		return 1
	}
	return 0
}

func splitLine() (int, int) { n := 5; return size(), n } // want "return of a call result" "variable declared only to return an existing value: return the value directly \\(no automatic fix: it shares its line with a block another fix splits onto lines; run the fix again after that one\\)"

func unreachable() int { n := 5; return n; return size() } // want "variable declared only to return an existing value: return the value directly \\(no automatic fix: the statement shares its line with other code\\)" "return of a call result"
