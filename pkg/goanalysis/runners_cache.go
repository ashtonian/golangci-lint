package goanalysis

import (
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/tools/go/packages"

	"github.com/golangci/golangci-lint/v2/internal/cache"
	"github.com/golangci/golangci-lint/v2/pkg/lint/linter"
	"github.com/golangci/golangci-lint/v2/pkg/result"
)

func saveIssuesToCache(allPkgs []*packages.Package, pkgsFromCache map[*packages.Package]bool,
	issues linterIssues, lintCtx *linter.Context, key resultKey, requests map[*packages.Package]*issueRequest,
) {
	startedAt := time.Now()
	perPkgIssues := encodeIssues(issues)
	for _, request := range requests {
		if request.hit {
			for pkg, items := range encodeIssues(request.issues) {
				perPkgIssues[pkg] = append(perPkgIssues[pkg], items...)
			}
		}
	}

	var savedIssuesCount int64

	forEachPackage(allPkgs, func(_ int, pkg *packages.Package) {
		if pkgsFromCache[pkg] {
			return
		}
		pkgIssues := perPkgIssues[pkg]
		atomic.AddInt64(&savedIssuesCount, int64(len(pkgIssues)))
		request := requests[pkg]
		if request != nil && request.key != "" && !request.hit {
			err := lintCtx.PkgCache.Put(pkg, cache.HashModeNeedOnlySelf, request.key, pkgIssues)
			if err != nil {
				lintCtx.Log.Infof("Saving %s issues by import inputs: %s", pkg, err)
			}
		}
		err := lintCtx.PkgCache.Put(pkg, key.mode, key.subkey, pkgIssues)
		if err != nil {
			lintCtx.Log.Infof("Failed to save package %s issues (%d) to cache: %s", pkg, len(pkgIssues), err)
		} else {
			issuesCacheDebugf("Saved package %s issues (%d) to cache", pkg, len(pkgIssues))
		}
	})

	issuesCacheDebugf("Saved %d issues from %d packages to cache in %s", savedIssuesCount, len(allPkgs), time.Since(startedAt))
}

// loadIssuesFromCache returns the issues of one linter, from the found entries of all linters or from its own.
func loadIssuesFromCache(pkgs []*packages.Package, lintCtx *linter.Context,
	key resultKey, name string, found map[*packages.Package]batchIssues,
) (issuesFromCache linterIssues, pkgsFromCache map[*packages.Package]bool) {
	type cacheRes struct {
		issues  linterIssues
		loadErr error
	}
	results := make([]cacheRes, len(pkgs))

	forEachPackage(pkgs, func(i int, pkg *packages.Package) {
		if all, ok := found[pkg]; ok {
			results[i].issues = all[name]
			return
		}
		results[i].issues, results[i].loadErr = loadPackageIssues(lintCtx.PkgCache, pkg, key)
	})

	pkgsFromCache = map[*packages.Package]bool{}
	for i, pkg := range pkgs {
		cacheRes := results[i]
		if pkg.IllTyped || len(pkg.Errors) != 0 {
			issuesCacheDebugf("Skipping cached issues for ill-typed package %s", pkg)
			continue
		}
		if cacheRes.loadErr == nil {
			count := len(cacheRes.issues.reported) + len(cacheRes.issues.diagnostics)
			pkgsFromCache[pkg] = true
			issuesFromCache.reported = append(issuesFromCache.reported, cacheRes.issues.reported...)
			issuesFromCache.diagnostics = append(issuesFromCache.diagnostics, cacheRes.issues.diagnostics...)
			issuesCacheDebugf("Loaded package %s issues (%d) from cache", pkg, count)
		} else {
			issuesCacheDebugf("Didn't load package %s issues from cache: %s", pkg, cacheRes.loadErr)
		}
	}

	return issuesFromCache, pkgsFromCache
}

func loadPackageIssues(c *cache.Cache, pkg *packages.Package, key resultKey) (linterIssues, error) {
	var pkgIssues []EncodingIssue
	err := c.Get(pkg, key.mode, key.subkey, &pkgIssues)
	if err != nil {
		return linterIssues{}, err
	}
	issues := decodeIssues(pkg, pkgIssues)
	return issues, nil
}

// forEachPackage calls do for every package, on as many goroutines as can run at once.
func forEachPackage(pkgs []*packages.Package, do func(i int, pkg *packages.Package)) {
	var wg sync.WaitGroup
	indexes := make(chan int, len(pkgs))
	for range runtime.GOMAXPROCS(-1) {
		wg.Go(func() {
			for i := range indexes {
				do(i, pkgs[i])
			}
		})
	}
	for i := range pkgs {
		indexes <- i
	}
	close(indexes)
	wg.Wait()
}

func decodeIssues(pkg *packages.Package, pkgIssues []EncodingIssue) linterIssues {
	var issues linterIssues
	for i := range pkgIssues {
		issue := &pkgIssues[i]
		decoded := &result.Issue{
			FromLinter:           issue.FromLinter,
			Text:                 issue.Text,
			Severity:             issue.Severity,
			Pos:                  cache.AbsolutionPosition(pkg.Module, issue.Pos),
			LineRange:            issue.LineRange,
			SuggestedFixes:       issue.SuggestedFixes,
			Pkg:                  pkg,
			ExpectNoLint:         issue.ExpectNoLint,
			ExpectedNoLintLinter: issue.ExpectedNoLintLinter,
		}
		if issue.Reported {
			issues.reported = append(issues.reported, decoded)
		} else {
			issues.diagnostics = append(issues.diagnostics, decoded)
		}
	}
	return issues
}

func encodeIssues(issues linterIssues) map[*packages.Package][]EncodingIssue {
	encoded := make(map[*packages.Package][]EncodingIssue)
	add := func(items []*result.Issue, reported bool) {
		for _, issue := range items {
			pkg := issue.Pkg
			if pkg != nil {
				encoded[pkg] = append(encoded[pkg], encodeIssue(issue, reported))
			}
		}
	}
	add(issues.reported, true)
	add(issues.diagnostics, false)
	return encoded
}

func encodeIssue(issue *result.Issue, reported bool) EncodingIssue {
	return EncodingIssue{
		Reported:             reported,
		FromLinter:           issue.FromLinter,
		Text:                 issue.Text,
		Severity:             issue.Severity,
		Pos:                  cache.RelativePosition(issue.Pkg.Module, issue.Pos),
		LineRange:            issue.LineRange,
		SuggestedFixes:       issue.SuggestedFixes,
		ExpectNoLint:         issue.ExpectNoLint,
		ExpectedNoLintLinter: issue.ExpectedNoLintLinter,
	}
}
