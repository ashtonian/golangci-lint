// Command stmtlint runs the stmtlint analyzers outside golangci-lint, like go vet:
// `stmtlint ./...` reports, `stmtlint -fix ./...` applies the fixes, and
// `go vet -vettool=$(command -v stmtlint) ./...` runs them through vet. It runs every rule;
// the -headerinit=false style flags hide a rule's findings but its fixes are still planned
// alongside the others, so switch a rule off through the golangci-lint plugin's settings.
//
// Build tags go through GOFLAGS, as for any go/packages tool: `GOFLAGS=-tags=unit stmtlint
// ./...`. x/tools keeps -tags only as a vet compatibility flag that does nothing, so a run
// given it would load the packages untagged and skip every tagged file; stmtlint refuses it.
package main

import (
	"fmt"
	"os"
	"strings"

	"golang.org/x/tools/go/analysis/multichecker"

	"github.com/ashtonian/golangci-lint/toolchain/stmtlint"
)

func main() {
	if setsTags(os.Args[1:]) {
		fmt.Fprintln(os.Stderr, "stmtlint: -tags has no effect here; set build tags with GOFLAGS=-tags=a,b")
		os.Exit(2)
	}
	rules := stmtlint.AllRules()
	analyzers := stmtlint.Analyzers(rules)
	multichecker.Main(analyzers...)
}

// setsTags reports whether args pass -tags or --tags, in either the -tags=x or the -tags x
// form, before a "--" terminator.
func setsTags(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		isFlag := strings.HasPrefix(arg, "-")
		trimmed := strings.TrimLeft(arg, "-")
		name, _, _ := strings.Cut(trimmed, "=")
		if isFlag && name == "tags" {
			return true
		}
	}
	return false
}
