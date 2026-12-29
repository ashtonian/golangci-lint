package goanalysis

import (
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/packages"

	"github.com/golangci/golangci-lint/v2/internal/cache"
	"github.com/golangci/golangci-lint/v2/pkg/config"
	"github.com/golangci/golangci-lint/v2/pkg/lint/linter"
	"github.com/golangci/golangci-lint/v2/pkg/logutils"
	"github.com/golangci/golangci-lint/v2/pkg/timeutils"
)

// batchTest runs two linters that report one issue per package, and records what they analyze.
type batchTest struct {
	linters  []*Linter
	analyzed sync.Map
	settings string // the cache input of the linter named second
}

func newBatchTest() *batchTest {
	bt := &batchTest{}
	for _, name := range []string{"first", "second"} {
		l := NewLinterFromAnalyzer(&analysis.Analyzer{
			Name: name,
			Doc:  "reports every package",
			Run: func(pass *analysis.Pass) (any, error) {
				bt.analyzed.Store(name+" "+pass.Pkg.Name(), true)
				pass.Reportf(pass.Files[0].Name.Pos(), "package %s", pass.Pkg.Name())
				return nil, nil
			},
		}).WithLoadMode(LoadModeTypesInfo)
		bt.linters = append(bt.linters, l)
	}
	bt.linters[1].WithCacheInputs(func() (string, bool) { return bt.settings, true })
	return bt
}

// run lints the packages c, d and e of the module in dir with an empty memory, as a new process would.
// It returns the issues and the analyses that ran, and the issues of the packages that had an entry for all linters.
func (bt *batchTest) run(t *testing.T, dir string) (issues, analyzed []string, batched map[string][]string) {
	t.Helper()

	pkgs, loadGuard := loadTestPackages(t, dir, []string{"./c", "./d", "./e"})
	log := logutils.NewStderrLog(logutils.DebugKeyGoAnalysis)
	pkgCache, err := cache.NewCache(timeutils.NewStopwatch("test", log), log)
	require.NoError(t, err)
	lintCtx := &linter.Context{
		Packages: pkgs, OriginalPackages: pkgs, Cfg: config.NewDefault(), Log: log, PkgCache: pkgCache, LoadGuard: loadGuard,
	}

	keys, _, err := cacheKeys(bt.linters, lintCtx.Cfg, LoadModeTypesInfo, "")
	require.NoError(t, err)
	batched = make(map[string][]string)
	for pkg, byLinter := range newBatchCache(bt.linters, keys).load(pkgs, lintCtx) {
		for _, name := range []string{"first", "second"} {
			for _, issue := range byLinter[name].diagnostics {
				batched[pkg.Name] = append(batched[pkg.Name], issue.FromLinter+": "+issue.Text)
			}
		}
	}

	bt.analyzed.Clear()
	found, err := NewMetaLinter(bt.linters).Run(t.Context(), lintCtx)
	require.NoError(t, err)
	for _, issue := range found {
		issues = append(issues, issue.FromLinter+": "+issue.Text)
	}
	bt.analyzed.Range(func(key, _ any) bool {
		analyzed = append(analyzed, key.(string))
		return true
	})
	return issues, analyzed, batched
}

func TestBatchCache(t *testing.T) {
	bt := newBatchTest()
	nonce := strconv.FormatInt(time.Now().UnixNano(), 10)
	dir := t.TempDir()
	writeFactsTestFiles(t, dir, nonce, "")
	all := []string{
		"first: package c", "first: package d", "first: package e",
		"second: package c", "second: package d", "second: package e",
	}

	issues, analyzed, batched := bt.run(t, dir)
	assert.ElementsMatch(t, all, issues)
	assert.ElementsMatch(t, []string{"first c", "first d", "first e", "second c", "second d", "second e"}, analyzed)
	assert.Empty(t, batched)

	// Unchanged: one entry per package answers for both linters.
	issues, analyzed, batched = bt.run(t, dir)
	assert.ElementsMatch(t, all, issues)
	assert.Empty(t, analyzed)
	assert.Equal(t, map[string][]string{
		"c": {"first: package c", "second: package c"},
		"d": {"first: package d", "second: package d"},
		"e": {"first: package e", "second: package e"},
	}, batched)

	// New settings for one linter: the other keeps its own entries.
	bt.settings = "changed"
	issues, analyzed, batched = bt.run(t, dir)
	assert.ElementsMatch(t, all, issues)
	assert.ElementsMatch(t, []string{"second c", "second d", "second e"}, analyzed)
	assert.Empty(t, batched)

	// A changed package: the others keep their entry for both linters.
	// The hashes of files are kept by name for the process lifetime, so the module moves.
	modified := t.TempDir()
	writeFactsTestFiles(t, modified, nonce, "e/e.go")
	issues, analyzed, batched = bt.run(t, modified)
	assert.ElementsMatch(t, all, issues)
	assert.ElementsMatch(t, []string{"first e", "second e"}, analyzed)
	assert.Contains(t, batched, "c")
	assert.Contains(t, batched, "d")
	assert.NotContains(t, batched, "e")
}

// A linter answered by the imports of a package adds those issues to the entry of all linters.
func TestBatchCacheAfterImportHits(t *testing.T) {
	// Export data otherwise holds the directory of the module, which moves below.
	t.Setenv("GOFLAGS", "-trimpath")
	bt := newBatchTest()
	bt.linters[0].WithExportDataInputs()
	nonce := strconv.FormatInt(time.Now().UnixNano(), 10)
	dir := t.TempDir()
	writeFactsTestFiles(t, dir, nonce, "")
	want, _, _ := bt.run(t, dir)
	require.Len(t, want, 6)

	// The dependency b changes without changing what it exports.
	modified := t.TempDir()
	writeFactsTestFiles(t, modified, nonce, "b/b.go")
	issues, analyzed, batched := bt.run(t, modified)
	assert.ElementsMatch(t, want, issues)
	assert.ElementsMatch(t, []string{"second c", "second d", "second e"}, analyzed)
	assert.Empty(t, batched)

	issues, analyzed, batched = bt.run(t, modified)
	assert.ElementsMatch(t, want, issues)
	assert.Empty(t, analyzed)
	assert.Equal(t, []string{"first: package c", "second: package c"}, batched["c"])
}

// A package found in the entry of all linters needs no entry of its own.
func TestLoadIssuesFromBatch(t *testing.T) {
	dir := t.TempDir()
	writeFactsTestFiles(t, dir, strconv.FormatInt(time.Now().UnixNano(), 10), "")
	pkgs, _ := loadTestPackages(t, dir, []string{"./c", "./d"})
	log := logutils.NewStderrLog(logutils.DebugKeyGoAnalysis)
	pkgCache, err := cache.NewCache(timeutils.NewStopwatch("test", log), log)
	require.NoError(t, err)

	key := resultKey{subkey: "absent", mode: cache.HashModeNeedAllDeps}
	found := map[*packages.Package]batchIssues{pkgs[0]: {"first": linterIssues{}}}
	_, hits := loadIssuesFromCache(pkgs, &linter.Context{PkgCache: pkgCache, Log: log}, key, "first", found)

	assert.Equal(t, map[*packages.Package]bool{pkgs[0]: true}, hits)
}
