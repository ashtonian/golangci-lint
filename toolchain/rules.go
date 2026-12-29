//go:build ruleguard

// Package gorules supplies the release ruleguard checks.
package gorules

import "github.com/quasilyte/go-ruleguard/dsl"

// errorPrefix rejects error strings that state the failure instead of the operation.
// Wrapped, they stutter: "failed to load config: failed to open file: ...".
func errorPrefix(m dsl.Matcher) {
	m.Match(`fmt.Errorf($msg, $*_)`, `errors.New($msg)`).
		Where(m["msg"].Text.Matches(`(?i)^"(failed|unable|could not|cannot|error)\b`)).
		Report(`error strings name the operation, not the failure ("loading config: ...")`)
}

// testProcessDeadline rejects a child process whose only bound is its test's
// context. That context ends when the test does, so a command that hangs holds
// the test until the test binary's own timeout.
//
// The filter names the testing types: Implements would type-check the testing
// package from source in every run that analyzes a file.
func testProcessDeadline(m dsl.Matcher) {
	m.Match(`exec.CommandContext($t.Context(), $*_)`).
		Where(m["t"].Type.Is(`*testing.T`) || m["t"].Type.Is(`*testing.B`) || m["t"].Type.Is(`*testing.F`) || m["t"].Type.Is(`testing.TB`)).
		Report(`a test's context has no deadline of its own: give the command one that has`)
}
