package goanalysis

import (
	"context"
	"crypto/sha256"
	"fmt"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ldez/grignotin/goenv"
	"golang.org/x/mod/modfile"
	"golang.org/x/tools/go/packages"

	"github.com/golangci/golangci-lint/v2/internal/cache"
	"github.com/golangci/golangci-lint/v2/pkg/lint/linter"
	"github.com/golangci/golangci-lint/v2/pkg/result"
)

// WithModuleFile scopes analysis and cached diagnostics to the manifest used by
// each package. Module-wide checks need only one root package per manifest.
func (lnt *Linter) WithModuleFile(moduleWide bool, prepare func(*modfile.File) error) *Linter {
	lnt.moduleWide = moduleWide
	lnt.prepareModule = prepare
	return lnt
}

func (lnt *Linter) CanMerge() bool {
	return lnt.UsesIssuesCache() && lnt.prepareModule == nil
}

func (lnt *Linter) runModules(ctx context.Context, lintCtx *linter.Context) ([]*result.Issue, error) {
	groups := make(map[string][]*packages.Package)
	for _, pkg := range lintCtx.Packages {
		var path string
		if pkg.Module != nil {
			path = pkg.Module.GoMod
		}
		groups[path] = append(groups[path], pkg)
	}

	var issues []*result.Issue
	for _, path := range slices.Sorted(maps.Keys(groups)) {
		pkgs := groups[path]
		if path == "" {
			var err error
			path, err = goenv.GetOne(ctx, goenv.GOMOD)
			if err != nil || path == "" || path == os.DevNull {
				lintCtx.Log.Warnf("running %s: missing module file for %s", lnt.Name(), pkgs[0].ID)
				continue
			}
		}

		file, key, err := readModuleFile(path, pkgs[0].Module)
		if err == nil {
			err = lnt.prepareModule(file)
		}
		if err != nil {
			lintCtx.Log.Warnf("running %s with %s: %v", lnt.Name(), path, err)
			continue
		}
		group := *lintCtx
		group.Packages = pkgs
		if lnt.moduleWide {
			representative := slices.MinFunc(pkgs, func(a, b *packages.Package) int { return strings.Compare(a.ID, b.ID) })
			group.Packages = []*packages.Package{representative}
		}
		found, err := runAnalyzers(lnt, &group, key)
		if err != nil {
			return nil, err
		}
		issues = append(issues, found...)
	}
	return issues, nil
}

func readModuleFile(path string, module *packages.Module) (*modfile.File, string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, "", err
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, "", err
	}
	file, err := modfile.Parse(abs, data, nil)
	if err != nil {
		return nil, "", err
	}
	if file.Module == nil {
		return nil, "", fmt.Errorf("missing module directive in %s", abs)
	}
	name := cache.RelativePosition(module, token.Position{Filename: abs}).Filename
	return file, fmt.Sprintf("%q/%x", name, sha256.Sum256(data)), nil
}
