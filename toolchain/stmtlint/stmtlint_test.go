package stmtlint

import (
	"bytes"
	"context"
	"go/ast"
	"go/format"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/analysistest"
)

// Each package under testdata marks the diagnostics it expects with `// want` comments, and
// its .golden file holds the source after every suggested fix is applied.
func TestAnalyzers(t *testing.T) {
	testdata := analysistest.TestData()
	tests := []struct {
		name  string
		rules Rules
		pkg   string
	}{
		{"headerinit", Rules{HeaderInit: true}, "headerinit"},
		{"condcall", Rules{CondCall: true}, "condcall"},
		{"condition names", Rules{CondCall: true}, "condnames"},
		{"returnexpr", Rules{ReturnExpr: true}, "returnexpr"},
		{"error names in a command", Rules{ReturnExpr: true}, "archiver/v2"},
		{"returnvar", Rules{ReturnVar: true}, "returnvar"},
		// A file the package and its test variant both hold gets one plan.
		{"test variant", Rules{HeaderInit: true}, "variants"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			analyzers := Analyzers(tt.rules)
			analysistest.RunWithSuggestedFixes(t, testdata, analyzers[0], tt.pkg)
		})
	}
	t.Run("generated files are skipped", func(t *testing.T) {
		analyzers := Analyzers(Rules{HeaderInit: true})
		analysistest.Run(t, testdata, analyzers[0], "headerinitgen")
	})
	// With every rule on, fixes that share a variable are planned as one.
	t.Run("all rules", func(t *testing.T) {
		all := allRules(AllRules())
		analysistest.RunWithSuggestedFixes(t, testdata, all, "combined")
	})
}

// allRules reports every rule's findings as one analyzer, so a test applies all the fixes
// together, as a driver does.
func allRules(rules Rules) *analysis.Analyzer {
	planner := newPlanner(rules)
	run := func(pass *analysis.Pass) (any, error) {
		planned := pass.ResultOf[planner].(*plan)
		for _, diags := range planned.diagnostics {
			for _, diag := range diags {
				pass.Report(diag)
			}
		}
		return nil, nil
	}
	analyzer := &analysis.Analyzer{
		Name:     "stmtlint",
		Doc:      "every stmtlint rule",
		Requires: []*analysis.Analyzer{planner},
		Run:      run,
	}
	return analyzer
}

// The fixed source must still compile: a fix that is right alone can break when applied
// with the others. Each package is checked whole, its fixed files with the ones no fix
// touched, since a test file's fix can depend on the package's other files.
func TestGoldenFilesTypeCheck(t *testing.T) {
	dirs, err := filepath.Glob(filepath.Join("testdata", "src", "*"))
	assert.NoError(t, err)
	checked := 0
	for _, dir := range dirs {
		sources, globErr := filepath.Glob(filepath.Join(dir, "*.go"))
		assert.NoError(t, globErr)
		fset := token.NewFileSet()
		var files []*ast.File
		goldens := 0
		for _, source := range sources {
			path := source
			golden := source + ".golden"
			_, statErr := os.Stat(golden)
			if statErr == nil {
				path = golden
				goldens++
			}
			file, parseErr := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			assert.NoError(t, parseErr)
			files = append(files, file)
		}
		if goldens == 0 {
			continue
		}
		checked++
		t.Run(dir, func(t *testing.T) {
			var typeErrors []error
			conf := types.Config{
				Importer: importer.ForCompiler(fset, "source", nil),
				Error:    func(err error) { typeErrors = append(typeErrors, err) },
			}
			name := files[0].Name.Name
			_, _ = conf.Check(name, fset, files, nil)
			assert.Empty(t, typeErrors)
		})
	}
	assert.NotZero(t, checked)
}

// TestGoldenFilesVetNoWorse vets each testdata package before and after its fixes and fails
// on a finding the fixes add: a rewrite can type-check and still break vet, as returning a
// lock-holding value through a variable does (copylocks).
func TestGoldenFilesVetNoWorse(t *testing.T) {
	_, lookErr := exec.LookPath("go")
	if lookErr != nil {
		t.Skip("needs go on PATH")
	}
	dirs, err := filepath.Glob(filepath.Join("testdata", "src", "*"))
	assert.NoError(t, err)
	assert.NotEmpty(t, dirs)
	for _, dir := range dirs {
		t.Run(dir, func(t *testing.T) {
			goldens, globErr := filepath.Glob(filepath.Join(dir, "*.go.golden"))
			assert.NoError(t, globErr)
			if len(goldens) == 0 {
				t.Skip("no fixes")
			}
			before := vetFindings(t, dir, false)
			after := vetFindings(t, dir, true)
			for finding := range after {
				assert.Contains(t, before, finding, "the fixes add a vet finding")
			}
		})
	}
}

// vetPosition matches a vet finding's position prefix, which the fixes move.
var vetPosition = regexp.MustCompile(`^\S+\.go:\d+:\d+: `)

// vetFindings copies the package in dir into a module of its own, as its sources or, with
// fixed, as each source's .golden file where it has one, and returns what go vet reports
// there without the positions.
func vetFindings(t *testing.T, dir string, fixed bool) map[string]bool {
	t.Helper()
	module := t.TempDir()
	writeErr := os.WriteFile(filepath.Join(module, "go.mod"), []byte("module example.com/fixture\n\ngo 1.26\n"), 0o600)
	assert.NoError(t, writeErr)
	sources, globErr := filepath.Glob(filepath.Join(dir, "*.go"))
	assert.NoError(t, globErr)
	for _, source := range sources {
		from := source
		golden := source + ".golden"
		_, statErr := os.Stat(golden)
		if fixed && statErr == nil {
			from = golden
		}
		content, readErr := os.ReadFile(from)
		assert.NoError(t, readErr)
		target := filepath.Join(module, filepath.Base(source))
		copyErr := os.WriteFile(target, content, 0o600)
		assert.NoError(t, copyErr)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	vet := exec.CommandContext(ctx, "go", "vet", ".")
	vet.Dir = module
	vet.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=")
	// vet exits non-zero when it reports anything; the findings are the result.
	out, _ := vet.CombinedOutput()
	findings := make(map[string]bool)
	for line := range strings.Lines(string(out)) {
		line = strings.TrimSpace(line)
		located := vetPosition.MatchString(line)
		if !located {
			continue
		}
		message := vetPosition.ReplaceAllString(line, "")
		findings[message] = true
	}
	return findings
}

// Format fixtures as ordinary Go source so repository-wide gofmt preserves them.
func TestSourcesAreGofmtClean(t *testing.T) {
	walkErr := filepath.WalkDir(".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		goSource := !entry.IsDir() && filepath.Ext(path) == ".go"
		if !goSource {
			return nil
		}
		content, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		formatted, formatErr := format.Source(content)
		assert.NoError(t, formatErr, path)
		clean := bytes.Equal(formatted, content)
		assert.True(t, clean, "%s is not gofmt-clean: run gofmt -w %s", path, path)
		return nil
	})
	assert.NoError(t, walkErr)
}
