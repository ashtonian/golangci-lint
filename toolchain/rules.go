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
