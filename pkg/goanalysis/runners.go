package goanalysis

import (
	"fmt"
	"go/token"
	"maps"
	"slices"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/packages"

	"github.com/golangci/golangci-lint/v2/pkg/goanalysis/pkgerrors"
	"github.com/golangci/golangci-lint/v2/pkg/lint/linter"
	"github.com/golangci/golangci-lint/v2/pkg/logutils"
	"github.com/golangci/golangci-lint/v2/pkg/result"
	"github.com/golangci/golangci-lint/v2/pkg/timeutils"
)

type runAnalyzersConfig interface {
	getName() string
	getLinterNameForDiagnostic(*Diagnostic) string
	getLinters() []*Linter
	useOriginalPackages() bool
	getLoadMode() LoadMode
}

func runAnalyzers(cfg runAnalyzersConfig, lintCtx *linter.Context, inputKey string) ([]*result.Issue, error) {
	log := lintCtx.Log.Child(logutils.DebugKeyGoAnalysis)
	sw := timeutils.NewStopwatch("analyzers", log)

	const stagesToPrint = 10
	defer sw.PrintTopStages(stagesToPrint)

	runner := newRunner(cfg.getName(), log, lintCtx.PkgCache, lintCtx.LoadGuard, cfg.getLoadMode(), sw)

	pkgs := lintCtx.Packages
	if cfg.useOriginalPackages() {
		pkgs = lintCtx.OriginalPackages
	}

	linters := cfg.getLinters()
	keys, facts, err := cacheKeys(linters, lintCtx.Cfg, cfg.getLoadMode(), inputKey)
	if err != nil {
		return nil, err
	}
	runner.factKeys = facts
	batch := loadLinterBatch(linters, pkgs, lintCtx, keys)
	runner.requests = batch.requests
	runner.factInputs = batch.factInputs
	diags, errs, passToPkg := runner.run(batch.roots)
	batch.collectHits(linters, pkgs)
	issues, err := pkgerrors.BuildIssuesFromIllTypedError(errs, lintCtx)
	if err != nil {
		return nil, err
	}

	for _, issue := range buildIssues(diags, cfg.getLinterNameForDiagnostic) {
		entry := batch.entries[issue.FromLinter]
		if !entry.hits[issue.Pkg] {
			entry.fresh.diagnostics = append(entry.fresh.diagnostics, issue)
		}
	}

	for _, l := range linters {
		entry := batch.entries[l.Name()]
		for _, report := range l.reportIssues(lintCtx) {
			if report.Pkg == nil {
				report.Pkg = passToPkg[report.Pass]
			}
			if !entry.hits[report.Pkg] {
				entry.fresh.reported = append(entry.fresh.reported, report.Issue)
			}
		}
		if len(errs) == 0 && entry.hits != nil && len(entry.exactHits) < len(pkgs) {
			saveIssuesToCache(pkgs, entry.exactHits, entry.fresh, lintCtx, keys[l], entry.requests)
		}
		issues = append(issues, entry.cached.reported...)
		issues = append(issues, entry.fresh.reported...)
	}
	if len(errs) == 0 {
		batch.cache.save(pkgs, batch.found, batch.entries, lintCtx)
	}

	// The first report on a line wins when uniq-by-line is enabled. Keep
	// reporter output ahead of analysis diagnostics, including on partial hits.
	for _, l := range linters {
		entry := batch.entries[l.Name()]
		issues = append(issues, entry.cached.diagnostics...)
		issues = append(issues, entry.fresh.diagnostics...)
	}

	return issues, nil
}

type linterIssues struct {
	reported, diagnostics []*result.Issue
}

type linterEntry struct {
	exactHits     map[*packages.Package]bool
	requests      map[*packages.Package]*issueRequest
	hits          map[*packages.Package]bool
	cached, fresh linterIssues
}

type linterBatch struct {
	requests   map[*packages.Package][]*issueRequest
	factInputs map[*analysis.Analyzer][]*analysis.Analyzer
	entries    map[string]*linterEntry
	roots      analysisRoots
	cache      *batchCache
	found      map[*packages.Package]batchIssues
}

func loadLinterBatch(linters []*Linter, pkgs []*packages.Package, lintCtx *linter.Context, keys map[*Linter]resultKey) linterBatch {
	batch := linterBatch{
		entries:    make(map[string]*linterEntry),
		requests:   make(map[*packages.Package][]*issueRequest),
		factInputs: make(map[*analysis.Analyzer][]*analysis.Analyzer),
		roots:      analysisRoots{packages: make(map[*analysis.Analyzer][]*packages.Package)},
		cache:      newBatchCache(linters, keys),
	}
	batch.found = batch.cache.load(pkgs, lintCtx)
	safe := exportSafeAnalyzers(linters)
	for _, l := range linters {
		entry := &linterEntry{requests: make(map[*packages.Package]*issueRequest)}
		batch.entries[l.Name()] = entry
		if l.UsesIssuesCache() && keys[l].subkey != "" {
			entry.cached, entry.exactHits = loadIssuesFromCache(pkgs, lintCtx, keys[l], l.Name(), batch.found)
			entry.hits = maps.Clone(entry.exactHits)
		}
		eligible := l.exportInputs && keys[l].subkey != "" && l.UsesIssuesCache()
		for _, root := range l.analyzers {
			if !safe[root] {
				eligible = false
				break
			}
		}
		inputs := reachableFactAnalyzers(l.analyzers)
		if eligible {
			for _, a := range inputs {
				batch.factInputs[a] = reachableFactAnalyzers([]*analysis.Analyzer{a})
			}
		}
		var missing []*packages.Package
		for _, pkg := range pkgs {
			if !entry.hits[pkg] {
				missing = append(missing, pkg)
				request := &issueRequest{owner: l, base: keys[l], inputs: inputs, eligible: eligible}
				entry.requests[pkg] = request
				batch.requests[pkg] = append(batch.requests[pkg], request)
			}
		}
		for _, a := range l.analyzers {
			batch.roots.add(a, missing)
		}
	}
	return batch
}

func (b *linterBatch) collectHits(linters []*Linter, pkgs []*packages.Package) {
	for _, l := range linters {
		e := b.entries[l.Name()]
		if e.hits == nil {
			continue
		}
		for _, pkg := range pkgs {
			request := e.requests[pkg]
			if request == nil || !request.hit {
				continue
			}
			e.hits[pkg] = true
			e.cached.reported = append(e.cached.reported, request.issues.reported...)
			e.cached.diagnostics = append(e.cached.diagnostics, request.issues.diagnostics...)
		}
		count := len(e.cached.reported) + len(e.cached.diagnostics)
		issuesCacheDebugf("%s: Loaded %d issues from cache, analyzing %d/%d packages", l.Name(), count, len(pkgs)-len(e.hits), len(pkgs))
	}
}

type analysisRoots struct {
	ordered  []*analysis.Analyzer
	packages map[*analysis.Analyzer][]*packages.Package
}

func (r *analysisRoots) add(a *analysis.Analyzer, missing []*packages.Package) {
	existing, ok := r.packages[a]
	if !ok {
		r.ordered = append(r.ordered, a)
		r.packages[a] = missing
		return
	}
	seen := make(map[*packages.Package]bool, len(existing))
	for _, pkg := range existing {
		seen[pkg] = true
	}
	// Distinct analyzers can share the same missing slice.
	combined := slices.Clip(existing)
	for _, pkg := range missing {
		if !seen[pkg] {
			combined = append(combined, pkg)
		}
	}
	r.packages[a] = combined
}

func buildIssues(diags []*Diagnostic, linterNameBuilder func(diag *Diagnostic) string) []*result.Issue {
	var issues []*result.Issue

	for _, diag := range diags {
		linterName := linterNameBuilder(diag)

		var text string
		if diag.Analyzer.Name == linterName {
			text = diag.Message
		} else {
			text = fmt.Sprintf("%s: %s", diag.Analyzer.Name, diag.Message)
		}

		var suggestedFixes []analysis.SuggestedFix

		for _, sf := range diag.SuggestedFixes {
			// Skip suggested fixes on cgo files.
			// The related error is: "diff has out-of-bounds edits"
			// This is a temporary workaround.
			if !strings.HasSuffix(diag.File.Name(), ".go") {
				continue
			}

			nsf := analysis.SuggestedFix{Message: sf.Message}

			for _, edit := range sf.TextEdits {
				if isOutsideFile(diag.File, edit.Pos) {
					continue
				}

				if edit.End.IsValid() && isOutsideFile(diag.File, edit.End) {
					continue
				}

				end := edit.End

				if !end.IsValid() {
					end = edit.Pos
				}

				// To be applied the positions need to be "adjusted" based on the file.
				// This is the difference between the "displayed" positions and "effective" positions.
				nsf.TextEdits = append(nsf.TextEdits, analysis.TextEdit{
					Pos:     token.Pos(diag.File.Offset(edit.Pos)),
					End:     token.Pos(diag.File.Offset(end)),
					NewText: edit.NewText,
				})
			}

			suggestedFixes = append(suggestedFixes, nsf)
		}

		issues = append(issues, &result.Issue{
			FromLinter:     linterName,
			Text:           text,
			Pos:            diag.Position,
			Pkg:            diag.Pkg,
			SuggestedFixes: suggestedFixes,
		})

		if len(diag.Related) > 0 {
			for _, info := range diag.Related {
				relatedPos := diag.Pkg.Fset.Position(info.Pos)

				if relatedPos.Filename != diag.Position.Filename {
					relatedPos = diag.Position
				}

				issues = append(issues, &result.Issue{
					FromLinter: linterName,
					Text:       fmt.Sprintf("%s(related information): %s", diag.Analyzer.Name, info.Message),
					Pos:        relatedPos,
					Pkg:        diag.Pkg,
				})
			}
		}
	}
	return issues
}

func isOutsideFile(f *token.File, p token.Pos) bool {
	return int(p) < f.Base() || int(p) > f.Base()+f.Size()
}
