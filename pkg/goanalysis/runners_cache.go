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
	issues linterIssues, lintCtx *linter.Context, key resultKey,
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

	var savedIssuesCount int64

	workerCount := runtime.GOMAXPROCS(-1)
	var wg sync.WaitGroup

	pkgCh := make(chan *packages.Package, len(allPkgs))
	for range workerCount {
		wg.Go(func() {
			for pkg := range pkgCh {
				pkgIssues := perPkgIssues[pkg]
				atomic.AddInt64(&savedIssuesCount, int64(len(pkgIssues)))
				if err := lintCtx.PkgCache.Put(pkg, key.mode, key.subkey, pkgIssues); err != nil {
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

func loadIssuesFromCache(name string, pkgs []*packages.Package, lintCtx *linter.Context,
	key resultKey,
) (issuesFromCache linterIssues, pkgsFromCache map[*packages.Package]bool) {
	startedAt := time.Now()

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
				var pkgIssues []*EncodingIssue
				err := lintCtx.PkgCache.Get(pkg, key.mode, key.subkey, &pkgIssues)
				cacheRes := pkgToCacheRes[pkg]
				cacheRes.loadErr = err
				if err != nil {
					continue
				}
				if len(pkgIssues) == 0 {
					continue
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
				cacheRes.issues = issues
			}
		})
	}

	for _, pkg := range pkgs {
		pkgCh <- pkg
	}
	close(pkgCh)
	wg.Wait()

	loadedIssuesCount := 0
	pkgsFromCache = map[*packages.Package]bool{}
	for _, pkg := range pkgs {
		cacheRes := pkgToCacheRes[pkg]
		if pkg.IllTyped || len(pkg.Errors) != 0 {
			issuesCacheDebugf("Skipping cached issues for ill-typed package %s", pkg)
			continue
		}
		if cacheRes.loadErr == nil {
			count := len(cacheRes.issues.reported) + len(cacheRes.issues.diagnostics)
			loadedIssuesCount += count
			pkgsFromCache[pkg] = true
			issuesFromCache.reported = append(issuesFromCache.reported, cacheRes.issues.reported...)
			issuesFromCache.diagnostics = append(issuesFromCache.diagnostics, cacheRes.issues.diagnostics...)
			issuesCacheDebugf("Loaded package %s issues (%d) from cache", pkg, count)
		} else {
			issuesCacheDebugf("Didn't load package %s issues from cache: %s", pkg, cacheRes.loadErr)
		}
	}
	issuesCacheDebugf("%s: Loaded %d issues from cache in %s, analyzing %d/%d packages", name,
		loadedIssuesCount, time.Since(startedAt), len(pkgs)-len(pkgsFromCache), len(pkgs))
	return issuesFromCache, pkgsFromCache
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
