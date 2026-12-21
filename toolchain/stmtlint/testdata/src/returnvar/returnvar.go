package returnvar

import (
	"errors"
	"fmt"
	"strings"
	"sync"
)

var ErrNotFound = errors.New("not found")

const limit = 10

type Config struct{ name string }

type node struct {
	next *node
	n    int
}

type myErr struct{}

func (*myErr) Error() string { return "mine" }

type guarded struct {
	mu sync.Mutex
	n  int
}

// Reported and fixed.

func sentinel() (*Config, error) {
	err := ErrNotFound // want "variable declared only to return an existing value"
	return nil, err
}

func constant() int {
	n := 42 // want "variable declared only to return an existing value"
	return n
}

func interfaceNil() error {
	var err error = nil // want "variable declared only to return an existing value"
	return err
}

func local(in []string) []string {
	out := in // want "variable declared only to return an existing value"
	return out
}

func field(c *Config) (string, error) {
	name := c.name // want "variable declared only to return an existing value"
	return name, nil
}

func zero() (Config, error) {
	cfg := Config{} // want "variable declared only to return an existing value"
	return cfg, nil
}

// An immutable value can't change while other statements run.
func between() int {
	code := 2 // want "variable declared only to return an existing value"
	fmt.Println("done")
	return code
}

func carried() int {
	size := limit // the API's page size // want "variable declared only to return an existing value"
	return size
}

func oneLine() int { n := 1; return n } // want "variable declared only to return an existing value"

func function() func(string) string {
	f := strings.ToUpper // want "variable declared only to return an existing value"
	return f
}

// The value reads the outer node, which the declaration's own name hides.
func advance(node *node) *node {
	if node != nil {
		node := node.next // want "variable declared only to return an existing value"
		return node
	}
	return nil
}

func clause(k int) string {
	switch k {
	case 1:
		s := "one" // want "variable declared only to return an existing value"
		return s
	}
	return ""
}

// Reported without a fix.

func directive() int {
	//nolint:gocritic
	n := 7 // want "variable declared only to return an existing value: return the value directly \\(no automatic fix: a //nolint, //lint:ignore or .nosec directive covers a line the fix would move code off, and which part it suppresses can't be told\\)"
	return n
}

func commentBetween() int { n := 1; /* one */ return n } // want "variable declared only to return an existing value: return the value directly \\(no automatic fix: a comment beside the declaration has no line to move to\\)"

func trailingDirective() int {
	n := 4 //nolint:mnd // want "variable declared only to return an existing value: return the value directly \\(no automatic fix: a //nolint, //lint:ignore or .nosec directive covers a line the fix would move code off, and which part it suppresses can't be told\\)"
	return n
}

func continued() int {
	n := 8   // first // want "variable declared only to return an existing value: return the value directly \\(no automatic fix: a comment beside the declaration has no line to move to\\)"
	return n // second
}

// Not reported: the variable does more than rename a value.

func usedElsewhere() int {
	v := 3
	fmt.Println(v)
	return v
}

func returnedTwice(x int) (int, int) {
	v := x
	return v, v
}

func snapshot(counter int) int {
	v := counter
	counter++
	fmt.Println(counter)
	return v
}

func (n *node) reset() error { n.n = 0; return nil }

func beforeWork(n *node) (int, error) {
	v := n.n
	return v, n.reset()
}

func beforeComputed(n *node, a, b int) (int, int) {
	v := n.n
	return v, a / b
}

func bump(total *int) error { *total++; return nil }

// The call may run before the return reads total, which v read first.
func beforeCall(total int) (int, error) {
	v := total
	return v, bump(&total)
}

func typedConstant() any {
	var n int64 = 5
	return n
}

func typedNil() error {
	var p *myErr = nil
	return p
}

func hidden() int {
	v := limit
	limit := 3
	fmt.Println(limit)
	return v
}

func lock() *guarded {
	g := &guarded{}
	return g
}

func locked() guarded {
	g := guarded{}
	return g
}
