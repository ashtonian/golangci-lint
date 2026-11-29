package gocritic

import (
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/go-critic/go-critic/linter"
	"golang.org/x/tools/go/analysis"
)

// Only ruleguard keeps its checker across packages to retain the compiled rules.
// A checker has a mutable warning buffer, so give it one package context at a time.
type ruleguardCheck struct {
	mu   sync.Mutex
	info *linter.CheckerInfo
	ctx  *linter.Context
	load func() (*linter.Checker, error)
}

func newRuleguardCheck(info *linter.CheckerInfo, ctx *linter.Context) *ruleguardCheck {
	load := func() (*linter.Checker, error) {
		checker, err := buildRuleguard(ctx, info)
		return checker, err
	}
	check := &ruleguardCheck{info: info, ctx: ctx, load: sync.OnceValues(load)}
	return check
}

func (r *ruleguardCheck) report(pass *analysis.Pass, f *ast.File, check *linter.Checker) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ctx.FileSet, r.ctx.Pkg, r.ctx.TypesInfo = pass.Fset, pass.Pkg, pass.TypesInfo
	defer func() { r.ctx.FileSet, r.ctx.Pkg, r.ctx.TypesInfo = nil, nil, nil }()
	reportCheck(pass, f, check)
}

func (r *ruleguardCheck) cacheInput() (string, bool) {
	if r == nil {
		return "", true
	}
	patterns, ok := r.info.Params["rules"].Value.(string)
	if !ok {
		return "", false
	}
	if patterns == "" {
		return "", true
	}
	h := sha256.New()
	for pattern := range strings.SplitSeq(patterns, ",") {
		names, err := filepath.Glob(strings.TrimSpace(pattern))
		if err != nil || len(names) == 0 {
			return "", false
		}
		for _, name := range names {
			data, err := os.ReadFile(filepath.Clean(name))
			if err != nil {
				return "", false
			}
			f, err := parser.ParseFile(token.NewFileSet(), name, data, parser.ImportsOnly)
			if err != nil || !onlyDSLImports(f) {
				return "", false
			}
			fmt.Fprintf(h, "%q/%x\n", name, sha256.Sum256(data))
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil)), true
}

// Rule bundles can import more rule files. Only cache rules whose inputs are known.
func onlyDSLImports(f *ast.File) bool {
	for _, spec := range f.Imports {
		path, err := strconv.Unquote(spec.Path.Value)
		if err != nil || (path != "github.com/quasilyte/go-ruleguard/dsl" && path != "github.com/quasilyte/go-ruleguard/dsl/types") {
			return false
		}
	}
	return true
}
