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
	perPkgIssues := make(map[*packages.Package][]EncodingIssue)
	add := func(items []*result.Issue, reported bool) {
		for _, issue := range items {
			pkg := issue.Pkg
			if pkg != nil {
				perPkgIssues[pkg] = append(perPkgIssues[pkg], encodeIssue(issue, reported))
			}
		}
	}
	add(issues.reported, true)
	add(issues.diagnostics, false)
	for _, request := range requests {
		if request.hit {
			add(request.issues.reported, true)
			add(request.issues.diagnostics, false)
		}
	}

	var savedIssuesCount int64

	workerCount := runtime.GOMAXPROCS(-1)
	var wg sync.WaitGroup

	pkgCh := make(chan *packages.Package, len(allPkgs))
	for range workerCount {
		wg.Go(func() {
			for pkg := range pkgCh {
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
			}
		})
	}

	for _, pkg := range allPkgs {
		if pkgsFromCache[pkg] {
			continue
		}

		pkgCh <- pkg
	}
	close(pkgCh)
	wg.Wait()

	issuesCacheDebugf("Saved %d issues from %d packages to cache in %s", savedIssuesCount, len(allPkgs), time.Since(startedAt))
}

func loadIssuesFromCache(pkgs []*packages.Package, lintCtx *linter.Context,
	key resultKey,
) (issuesFromCache linterIssues, pkgsFromCache map[*packages.Package]bool) {
	type cacheRes struct {
		issues  linterIssues
		loadErr error
	}
	pkgToCacheRes := make(map[*packages.Package]*cacheRes, len(pkgs))
	for _, pkg := range pkgs {
		pkgToCacheRes[pkg] = &cacheRes{}
	}

	workerCount := runtime.GOMAXPROCS(-1)
	var wg sync.WaitGroup

	pkgCh := make(chan *packages.Package, len(pkgs))
	for range workerCount {
		wg.Go(func() {
			for pkg := range pkgCh {
				cacheRes := pkgToCacheRes[pkg]
				cacheRes.issues, cacheRes.loadErr = loadPackageIssues(lintCtx.PkgCache, pkg, key)
			}
		})
	}

	for _, pkg := range pkgs {
		pkgCh <- pkg
	}
	close(pkgCh)
	wg.Wait()

	pkgsFromCache = map[*packages.Package]bool{}
	for _, pkg := range pkgs {
		cacheRes := pkgToCacheRes[pkg]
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
	var pkgIssues []*EncodingIssue
	err := c.Get(pkg, key.mode, key.subkey, &pkgIssues)
	if err != nil {
		return linterIssues{}, err
	}
	var issues linterIssues
	for _, issue := range pkgIssues {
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
	return issues, nil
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
