package gocritic

import "github.com/go-critic/go-critic/linter"

// The release build supplies IR for its exact rule sources through a Go overlay.
func buildRuleguard(ctx *linter.Context, info *linter.CheckerInfo) (*linter.Checker, error) {
	checker, err := linter.NewChecker(ctx, info)
	return checker, err
}
