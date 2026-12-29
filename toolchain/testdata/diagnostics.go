// F marks ruleguard findings and S marks stmtlint findings.
package sample

import (
	"context"
	"errors"
	"net/http"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

type T struct{ A, B int }

var errMissing = errors.New("missing")

func f() (int, error) { return 1, nil }

func ready() bool { return true }

func parse(m map[string]int, s string) int {
	if n, err := strconv.Atoi(s); err == nil { // S
		return n
	}
	if v, ok := m[s]; ok { // S
		return v
	}
	switch k := len(s); k { // S
	case 0:
		return 0
	}
	n, err := f()
	if err != nil {
		return n
	}
	return 0
}

func conditions(start time.Time, limit time.Duration, err error, x any) bool {
	if time.Since(start) > limit { // S
		return true
	}
	switch strconv.Itoa(int(limit)) { // S
	case "0":
		return false
	}
	if ready() && len(limit.String()) > 0 { // S
		return true
	}
	if errors.Is(err, errMissing) || ready() {
		return false
	}
	if int(limit) > min(3, 4) {
		return true
	}
	for i := 0; i < 3; i++ {
		_ = i
	}
	switch v := x.(type) {
	case int:
		positive := v > 0
		return positive
	}
	elapsed := time.Since(start)
	late := elapsed > limit
	return late
}

func r1() T { return T{A: 1} } // S

func r2() (T, error) { return T{}, nil }

func r3() time.Duration { return 5 * time.Second }

func r4(a, b int) bool { return a == b } // S

func r5() (int, error) { return f() } // S

func r6() (int, int) { return 1 << 12, -1 }

func r7() T {
	t := T{A: 1}
	return t
}

func r8(t T) (int, error) { return t.A, errMissing }

func load() error { return errors.New("failed to load config") } // F S

func loadNamed() error { return errors.New("loading config") } // S

func childOfTest(t *testing.T) error {
	cmd := exec.CommandContext(t.Context(), "true") // F
	err := cmd.Run()
	return err
}

func childOfBenchmark(b *testing.B) error {
	cmd := exec.CommandContext(b.Context(), "true") // F
	err := cmd.Run()
	return err
}

func childOfFuzz(f *testing.F) error {
	cmd := exec.CommandContext(f.Context(), "true") // F
	err := cmd.Run()
	return err
}

func childOfHelper(tb testing.TB) error {
	cmd := exec.CommandContext(tb.Context(), "true") // F
	err := cmd.Run()
	return err
}

func childWithDeadline(t *testing.T) error {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "true")
	err := cmd.Run()
	return err
}

func childOfRequest(r *http.Request) error {
	cmd := exec.CommandContext(r.Context(), "true")
	err := cmd.Run()
	return err
}
