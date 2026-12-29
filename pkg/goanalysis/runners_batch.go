package goanalysis

import (
	"crypto/sha256"
	"fmt"
	"slices"

	"golang.org/x/tools/go/packages"

	"github.com/golangci/golangci-lint/v2/internal/cache"
	"github.com/golangci/golangci-lint/v2/pkg/lint/linter"
)

// batchCache stores the issues of every cacheable linter for a package in one entry.
// An unchanged package then costs one lookup instead of one per linter.
// The entry of each linter remains the answer when a dependency
// or the settings of another linter changed.
type batchCache struct {
	names []string
	key   resultKey
}

// batchIssues holds the issues of a package by linter name.
type batchIssues map[string]linterIssues

func newBatchCache(linters []*Linter, keys map[*Linter]resultKey) *batchCache {
	batch := &batchCache{}
	var subkeys []string
	for _, l := range linters {
		if !l.UsesIssuesCache() || keys[l].subkey == "" {
			continue
		}
		batch.names = append(batch.names, l.Name())
		subkeys = append(subkeys, keys[l].subkey)
	}
	// One linter already has one entry.
	if len(batch.names) < 2 {
		return &batchCache{}
	}
	slices.Sort(subkeys)
	digest := sha256.Sum256(fmt.Appendf(nil, "%q", subkeys))
	// The widest input scope of the linters.
	batch.key = resultKey{subkey: fmt.Sprintf("lint/batch/%x", digest), mode: cache.HashModeNeedAllDeps}
	return batch
}

func (b *batchCache) load(pkgs []*packages.Package, lintCtx *linter.Context) map[*packages.Package]batchIssues {
	found := make(map[*packages.Package]batchIssues, len(pkgs))
	if b.key.subkey == "" {
		return found
	}
	results := make([]batchIssues, len(pkgs))
	forEachPackage(pkgs, func(i int, pkg *packages.Package) {
		var stored map[string][]EncodingIssue
		err := lintCtx.PkgCache.Get(pkg, b.key.mode, b.key.subkey, &stored)
		if err != nil {
			issuesCacheDebugf("Didn't load package %s issues of all linters from cache: %s", pkg, err)
			return
		}
		results[i] = make(batchIssues, len(b.names))
		for _, name := range b.names {
			results[i][name] = decodeIssues(pkg, stored[name])
		}
	})
	for i, pkg := range pkgs {
		if results[i] != nil {
			found[pkg] = results[i]
		}
	}
	return found
}

// save stores the packages that load didn't find. It must follow a run without package errors:
// every linter then has the issues of every package.
func (b *batchCache) save(pkgs []*packages.Package, found map[*packages.Package]batchIssues,
	entries map[string]*linterEntry, lintCtx *linter.Context,
) {
	if b.key.subkey == "" || len(found) == len(pkgs) {
		return
	}
	encoded := make(map[*packages.Package]map[string][]EncodingIssue, len(pkgs))
	for _, pkg := range pkgs {
		if found[pkg] == nil {
			encoded[pkg] = make(map[string][]EncodingIssue)
		}
	}
	for _, name := range b.names {
		entry := entries[name]
		for _, issues := range []linterIssues{entry.cached, entry.fresh} {
			for pkg, items := range encodeIssues(issues) {
				if encoded[pkg] != nil {
					encoded[pkg][name] = append(encoded[pkg][name], items...)
				}
			}
		}
	}
	forEachPackage(pkgs, func(_ int, pkg *packages.Package) {
		if encoded[pkg] == nil {
			return
		}
		err := lintCtx.PkgCache.Put(pkg, b.key.mode, b.key.subkey, encoded[pkg])
		if err != nil {
			lintCtx.Log.Infof("Failed to save package %s issues of all linters to cache: %s", pkg, err)
		}
	})
}
