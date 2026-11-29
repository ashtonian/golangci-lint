package condcall

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var errX = errors.New("x")

type Kind int

type node struct{ size int }

func (n *node) Kind() Kind { return 0 }
func (n *node) Size() int  { return n.size }

func name() string    { return "" }
func a() int          { return 0 }
func b() int          { return 0 }
func ok() bool        { return true }
func count() int      { return 0 }
func validate() error { return nil }

func since(start time.Time, timeout time.Duration) bool {
	if time.Since(start) > timeout { // want "call in if condition"
		return true
	}
	return false
}

func allowed(err error, xs []int, n int32) bool {
	if errors.Is(err, errX) || len(xs) == 0 || cap(xs) > 3 || int64(n) > 0 {
		return true
	}
	return false
}

func shortCircuit(x *node) bool {
	if x != nil && x.Size() > 0 { // want "call in if condition"
		return true
	}
	return false
}

func order() bool {
	if ok() == (count() > 0) { // want "call in if condition"
		return true
	}
	return false
}

func nested() bool {
	if strings.HasPrefix(name(), "x") { // want "call in if condition"
		return true
	}
	return false
}

func tag(n *node) int {
	switch n.Kind() { // want "call in switch tag"
	case 1:
		return 1
	}
	return 0
}

func receive(done chan bool) bool {
	if <-done { // want "channel receive in if condition"
		return true
	}
	return false
}

func errCall() error {
	if validate() != nil { // want "call in if condition"
		return errX
	}
	return nil
}

func errTaken() error {
	err := validate()
	if validate() != nil { // want "call in if condition"
		return err
	}
	return nil
}

func elseIf(n int) int {
	if n > 0 {
		return 1
	} else if count() > 0 { // want "call in if condition"
		return 2
	}
	return 0
}

func withInit() int {
	if n := 1; count() > n { // want "call in if condition"
		return n
	}
	return 0
}

func two() bool {
	if a() > b() { // want "call in if condition" "call in if condition"
		return true
	}
	return false
}

// The compiler evaluates a call on constants: it is no work.
func constantCall(x int) bool {
	if x > min(3, 4) {
		return true
	}
	return false
}

// A condition whose call runs only sometimes moves whole; one block reuses its name once
// the earlier value is dead.
func twoGuards(x, y *node) int {
	if a() > 0 && x.Size() > 1 { // want "call in if condition" "call in if condition"
		return 1
	}
	if y != nil && y.Size() > 0 { // want "call in if condition"
		return 2
	}
	return 0
}

func guardedSwitch(x *node) int {
	switch x != nil && x.Size() > 0 { // want "call in switch tag"
	case true:
		return 1
	}
	return 0
}

func liveName(m map[string]int, x *node) bool {
	matched := m["k"] > 0
	if x != nil && x.Size() > 0 { // want "call in if condition"
		return matched
	}
	return !matched
}

func guardedElseIf(x *node, n int) int {
	if n > 0 {
		return 1
	} else if x != nil && x.Size() > 0 { // want "call in if condition: assign it to a variable on its own line before the if$"
		return 2
	}
	return 0
}

func deadSourceName(x *node) bool {
	matched := a() > 0
	_ = matched
	if x != nil && x.Size() > 0 { // want "call in if condition"
		return true
	}
	return false
}

func pickKind(x *node, n int) Kind { return 0 }

func kindSwitch(x *node) int {
	labels := map[bool]string{true: "sized"}
	switch labels[x != nil && x.Size() > 0] { // want "call in switch tag"
	case "sized":
		return 1
	}
	switch pickKind(x, len("k")) == 1 || x.Size() > 0 { // want "call in switch tag" "call in switch tag"
	case true:
		return 2
	}
	return 0
}

type locked struct {
	mu sync.Mutex
	n  int
}

// Receiving a value that holds a lock into a variable copies the lock, so the receive stays,
// and a condition with a call after it moves whole.
func receiveLocked(ch chan locked) bool {
	if (<-ch).n > 0 {
		return true
	}
	if (<-ch).n > count() { // want "call in if condition"
		return true
	}
	return false
}

type tracer struct{ traceCtx doner }

type doner interface{ Err() error }

// Err says nothing of its own, and err is still read afterwards: the error takes its
// receiver's name.
func traceDone(ctx doner, t *tracer) error {
	err := validate()
	if ctx.Err() != nil { // want "call in if condition"
		return err
	}
	if t.traceCtx.Err() != nil { // want "call in if condition"
		return err
	}
	return err
}

type gauge struct{ v int }

func (g *gauge) Load() int { return g.v }

type driver struct{ closes gauge }

type addrer struct{ a string }

func (x addrer) Addr() string { return x.a }

type buffer struct{ n int }

func (b buffer) Len() int { return b.n }

// A method whose own name gives no free name names its result after its receiver: a field
// receiver by its own name, and any receiver qualified by the method's noun.
func receivers(d *driver, second addrer, zero buffer, addr string) bool {
	if d.closes.Load() != 1 { // want "call in if condition"
		return false
	}
	if addr != second.Addr() { // want "call in if condition"
		return false
	}
	if zero.Len() != 0 { // want "call in if condition"
		return false
	}
	return true
}

// recover's result is r; a time.Time whose t is taken is ts.
func mustPanic(f func()) (panicked bool) {
	defer func() {
		if recover() != nil { // want "call in if condition"
			panicked = true
		}
	}()
	f()
	return false
}

func onTime(t, sched time.Time) bool {
	if !t.Equal(sched.Add(time.Second)) { // want "call in if condition"
		return false
	}
	return true
}

// A predicate that stays runs before the call, so the condition moves whole; len and a
// conversion only compute from their operands, so the call moves alone.
func pureFirst(xs []int, w int32, x *node) bool {
	if ok() == (a() > 0) { // want "call in if condition"
		return true
	}
	if len(xs) != a() { // want "call in if condition"
		return true
	}
	if int64(w) > int64(x.Size()) { // want "call in if condition"
		return true
	}
	return false
}

type query map[string][]string

func (q query) Get(key string) string { return "" }

type header map[string][]string

func (h header) Get(key string) string { return "" }

const keyTenant = "tenant"

// A lookup is named after its constant key.
func lookups(q query, h header) bool {
	if q.Get("code_challenge") != "S256" { // want "call in if condition"
		return false
	}
	if h.Get("Content-Type") != "application/json" { // want "call in if condition"
		return false
	}
	if q.Get(keyTenant) == "" { // want "call in if condition"
		return false
	}
	return true
}

type pool struct{ used int }

func (p *pool) inUse() int    { return p.used }
func (p *pool) InFlight() int { return p.used }

// A plural local's count, and a getter for a state the receiver is in.
func counters(calls *atomic.Int64, refusals func() int, sp *pool) bool {
	if calls.Load() != 1 { // want "call in if condition"
		return false
	}
	if refusals() != 2 { // want "call in if condition"
		return false
	}
	if sp.inUse() != 0 { // want "call in if condition"
		return false
	}
	if sp.InFlight() != 0 { // want "call in if condition"
		return false
	}
	return true
}

func loc(node string, n int) string { return node }

// The other side of a check with got is want, through an operator or got's own method; a
// formatting call is named after what it formats; reflect.ValueOf's result is rv.
func checks(got string, at, sched time.Time, expected int, x any) bool {
	if got != loc("n1", 1) { // want "call in if condition"
		return false
	}
	if !at.Equal(sched.Add(time.Second)) { // want "call in if condition"
		return false
	}
	if got != fmt.Sprint(expected) { // want "call in if condition"
		return false
	}
	if reflect.ValueOf(x).IsZero() { // want "call in if condition"
		return false
	}
	return true
}

func gotTime(got, sched time.Time) bool {
	if !got.Equal(sched.Add(time.Second)) { // want "call in if condition"
		return false
	}
	return true
}

type meter struct{ count, total atomic.Int64 }

// A second reading of the same value assigns the variable the first declared, once nothing
// reads the earlier value.
func rereads(m *meter) bool {
	if m.count.Load() != 1 { // want "call in if condition"
		return false
	}
	m.count.Add(1)
	if m.count.Load() != 2 { // want "call in if condition"
		return false
	}
	return true
}

func rereadSource(m *meter) bool {
	total := m.total.Load()
	if total != 0 {
		return false
	}
	m.total.Add(1)
	if m.total.Load() != 1 { // want "call in if condition"
		return false
	}
	return true
}

// A variable the statement reads, one holding another expression's value, and one a pointer
// reaches each keep their value, so the reading takes a name of its own.
func rereadLive(m *meter) bool {
	total := m.total.Load()
	m.total.Add(1)
	if m.total.Load() != total+1 { // want "call in if condition"
		return false
	}
	return true
}

func rereadOther(m *meter) bool {
	total := m.count.Load()
	if total != 0 {
		return false
	}
	if m.total.Load() != 1 { // want "call in if condition"
		return false
	}
	return true
}

func rereadAddressed(m *meter) int64 {
	total := m.total.Load()
	p := &total
	m.total.Add(1)
	if m.total.Load() != 1 { // want "call in if condition"
		return 0
	}
	return *p
}

// got is the side of each check against want, whatever the check reads.
func rereadGot(want int, f func(int) int) bool {
	if f(1) != want { // want "call in if condition"
		return false
	}
	if f(2) != want { // want "call in if condition"
		return false
	}
	return true
}

// A name built on a camel-cased one keeps its casing.
func casing(inFlightCalls *atomic.Int64, label string, selfGenerated int) bool {
	if inFlightCalls.Load() != 0 { // want "call in if condition"
		return false
	}
	if label != fmt.Sprint(selfGenerated) { // want "call in if condition"
		return false
	}
	return true
}

type SQLiteStore struct{}

func NewSQLiteStore() *SQLiteStore { return &SQLiteStore{} }

// A word whose capitals the camel-case split would break apart, like SQLite, lowers whole.
func storeMissing() bool {
	if NewSQLiteStore() == nil { // want "call in if condition"
		return true
	}
	return false
}

type OAuth2Config struct{}

func NewOAuth2Config() *OAuth2Config { return &OAuth2Config{} }

// The digits after such a word stay with it.
func configMissing() bool {
	if NewOAuth2Config() == nil { // want "call in if condition"
		return true
	}
	return false
}
