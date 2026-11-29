package test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/golangci/golangci-lint/v2/pkg/exitcodes"
	"github.com/golangci/golangci-lint/v2/test/testshared"
)

const (
	msgHelperUnused = "func helper is unused"
	debugCache      = "GL_DEBUG=goanalysis/issues/cache,goanalysis/facts/cache"
)

// The cache is shared between runs that differ only by the build target.
func TestCache_buildTarget(t *testing.T) {
	binPath := testshared.InstallGolangciLint(t)

	setupModule(t, map[string]string{
		"go.mod":       "module example.com/m\n\ngo 1.25\n",
		"p/a.go":       "package p\n\nfunc helper() int { return 1 }\n",
		"p/z_linux.go": "package p\n\nvar _ = helper()\n",
	})

	for _, order := range [][]string{{"linux", "darwin"}, {"darwin", "linux"}} {
		t.Run(strings.Join(order, "_then_"), func(t *testing.T) {
			cacheDir := t.TempDir()

			for _, goos := range order {
				result := runWithCache(t, binPath, cacheDir, []string{"GOOS=" + goos}, "--enable=unused")

				if goos == "linux" {
					result.ExpectExitCode(exitcodes.Success).ExpectOutputNotContains(msgHelperUnused)
				} else {
					result.ExpectExitCode(exitcodes.IssuesFound).ExpectOutputContains(msgHelperUnused)
				}
			}
		})
	}
}

func TestCache_buildTags(t *testing.T) {
	binPath := testshared.InstallGolangciLint(t)

	setupModule(t, map[string]string{
		"go.mod":      "module example.com/m\n\ngo 1.25\n",
		"p/a.go":      "package p\n\nfunc helper() int { return 1 }\n",
		"p/tagged.go": "//go:build cachetag\n\npackage p\n\nvar _ = helper()\n",
	})

	cacheDir := t.TempDir()

	testCases := []struct {
		tags     string
		analyzed string
		unused   bool
	}{
		{tags: "", analyzed: "analyzing 1/1 packages", unused: true},
		{tags: "unrelated", analyzed: "analyzing 0/1 packages", unused: true},
		{tags: "cachetag", analyzed: "analyzing 1/1 packages", unused: false},
		{tags: "unrelated,cachetag", analyzed: "analyzing 0/1 packages", unused: false},
		{tags: "", analyzed: "analyzing 0/1 packages", unused: true},
	}

	for _, test := range testCases {
		result := runWithCache(t, binPath, cacheDir, []string{debugCache}, "--enable=unused", "--build-tags="+test.tags)

		result.ExpectOutputContains(test.analyzed)

		if test.unused {
			result.ExpectExitCode(exitcodes.IssuesFound).ExpectOutputContains(msgHelperUnused)
		} else {
			result.ExpectExitCode(exitcodes.Success).ExpectOutputNotContains(msgHelperUnused)
		}
	}
}

// A go.mod change that doesn't change the packages must not invalidate the cached issues and facts.
func TestCache_goModComment(t *testing.T) {
	binPath := testshared.InstallGolangciLint(t)

	dir := setupModule(t, map[string]string{
		"go.mod":     "module example.com/m\n\ngo 1.25\n",
		"dep/dep.go": "package dep\n\nimport \"fmt\"\n\nfunc Logf(format string, args ...any) { fmt.Printf(format, args...) }\n",
		"p/p.go":     "package p\n\nimport \"example.com/m/dep\"\n\nfunc F() { dep.Logf(\"%d\", \"a\") }\n",
	})

	cacheDir := t.TempDir()

	// The package dep is only a dependency: its facts (printf wrapper) come from the facts cache.
	run := func() *testshared.RunnerResult {
		return runWithCache(t, binPath, cacheDir, []string{debugCache}, "--enable=govet", "./p/...").
			ExpectExitCode(exitcodes.IssuesFound).
			ExpectOutputContains("Logf format %d has arg \"a\" of wrong type string")
	}

	run().ExpectOutputContains("analyzing 1/1 packages")

	appendFile(t, filepath.Join(dir, "go.mod"), "\n// comment\n")

	run().ExpectOutputContains("analyzing 0/1 packages")

	appendFile(t, filepath.Join(dir, "p", "p.go"), "\n// comment\n")

	// The debug logs are in logfmt: the quotes are escaped.
	run().
		ExpectOutputContains("analyzing 1/1 packages", `Loaded 1 cached facts for package \"dep\" and analyzer printf`).
		ExpectOutputNotContains(`No cached facts for package \"dep\"`)
}

// Runs with a different GOMAXPROCS share the cache.
func TestCache_GOMAXPROCS(t *testing.T) {
	binPath := testshared.InstallGolangciLint(t)

	setupModule(t, map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.25\n",
		"p/p.go": "package p\n\nimport (\"fmt\"; \"math/rand\")\n\nfunc F() { fmt.Printf(\"%d\", \"a\") }\nfunc R() int { return rand.Int() }\n",
	})

	cacheDir := t.TempDir()

	run := func(gomaxprocs string) *testshared.RunnerResult {
		return runWithCache(t, binPath, cacheDir, []string{debugCache, "GOMAXPROCS=" + gomaxprocs}, "--enable=govet,gosec").
			ExpectExitCode(exitcodes.IssuesFound).
			ExpectOutputContains("fmt.Printf format %d has arg \"a\" of wrong type string", "G404")
	}

	run("1").ExpectOutputContains("analyzing 1/1 packages")

	run("2").ExpectOutputRegexp("gosec: Loaded .*analyzing 0/1 packages").
		ExpectOutputRegexp("govet: Loaded .*analyzing 0/1 packages")
}

// Editing a module directive invalidates module diagnostics independently of govet.
func TestCache_goModDirectives(t *testing.T) {
	binPath := testshared.InstallGolangciLint(t)

	dir := setupModule(t, map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.25\n",
		"p/p.go": "package p\n\nimport \"fmt\"\n\nfunc F() { fmt.Printf(\"%d\", \"a\") }\n",
	})

	cacheDir := t.TempDir()

	goMod := filepath.Join(dir, "go.mod")

	const msgReplace = "local replacement are not allowed: example.com/other"
	const msgPrintf = "fmt.Printf format %d has arg \"a\" of wrong type string"

	run := func() *testshared.RunnerResult {
		return runWithCache(t, binPath, cacheDir, []string{debugCache}, "--enable=govet,gomoddirectives").
			ExpectExitCode(exitcodes.IssuesFound).
			ExpectOutputContains(msgPrintf)
	}

	run().ExpectOutputContains("analyzing 1/1 packages").ExpectOutputNotContains(msgReplace)

	appendFile(t, goMod, "\nreplace example.com/other => ../other\n")

	run().ExpectOutputContains("analyzing 0/1 packages", msgReplace)

	require.NoError(t, os.WriteFile(goMod, []byte("module example.com/m\n\ngo 1.25\n"), 0o600))

	run().ExpectOutputContains("analyzing 0/1 packages").ExpectOutputNotContains(msgReplace)
}

func TestCache_goModGuard(t *testing.T) {
	binPath := testshared.InstallGolangciLint(t)

	testCases := []struct {
		linter string
		config string
	}{
		{
			linter: "gomodguard",
			config: `
version: "2"
linters:
  settings:
    gomodguard:
      blocked:
        versions:
          - example.com/blocked:
              version: "< 1.0.0"
              reason: "too old"
`,
		},
		{
			linter: "gomodguard_v2",
			config: `
version: "2"
linters:
  settings:
    gomodguard_v2:
      blocked:
        - module: example.com/blocked
          version: "< 1.0.0"
          reason: "too old"
`,
		},
	}

	for _, test := range testCases {
		t.Run(test.linter, func(t *testing.T) {
			goModWithVersion := func(version string) string {
				return "module example.com/m\n\ngo 1.25\n\nrequire example.com/blocked " + version + "\n\nreplace example.com/blocked => ./blocked\n"
			}

			dir := setupModule(t, map[string]string{
				"go.mod":             goModWithVersion("v0.1.0"),
				"blocked/go.mod":     "module example.com/blocked\n\ngo 1.25\n",
				"blocked/blocked.go": "package blocked\n\nconst A = 1\n",
				"p/p.go":             "package p\n\nimport \"example.com/blocked\"\n\nvar _ = blocked.A\n",
			})

			cacheDir := t.TempDir()

			goMod := filepath.Join(dir, "go.mod")

			run := func() *testshared.RunnerResult {
				return testshared.NewRunnerBuilder(t).
					WithBinPath(binPath).
					WithConfig(test.config).
					WithEnviron("GOLANGCI_LINT_CACHE="+cacheDir).
					WithArgs("--default=none", "--enable="+test.linter, "--show-stats=false").
					Runner().
					Run()
			}

			run().ExpectExitCode(exitcodes.IssuesFound).ExpectOutputContains("too old")

			require.NoError(t, os.WriteFile(goMod, []byte(goModWithVersion("v1.2.0")), 0o600))

			run().ExpectExitCode(exitcodes.Success).ExpectOutputNotContains("too old")

			require.NoError(t, os.WriteFile(goMod, []byte(goModWithVersion("v0.1.0")), 0o600))

			run().ExpectExitCode(exitcodes.IssuesFound).ExpectOutputContains("too old")

			t.Run("workspace", func(t *testing.T) {
				workspace := setupModule(t, map[string]string{
					"go.work":        "go 1.25\nuse (\n ./a\n ./b\n)\n",
					"a/go.mod":       "module example.com/a\ngo 1.25\nrequire example.com/blocked v0.1.0\nreplace example.com/blocked => ../blocked\n",
					"b/go.mod":       "module example.com/b\ngo 1.25\nrequire example.com/blocked v1.2.0\nreplace example.com/blocked => ../blocked\n",
					"a/p.go":         "package a\nimport _ \"example.com/blocked\"\n",
					"b/p.go":         "package b\nimport _ \"example.com/blocked\"\n",
					"blocked/go.mod": "module example.com/blocked\ngo 1.25\n",
					"blocked/p.go":   "package blocked\n",
				})
				workspaceCache := t.TempDir()
				for range 2 {
					testshared.NewRunnerBuilder(t).WithBinPath(binPath).WithConfig(test.config).
						WithEnviron("GOWORK="+filepath.Join(workspace, "go.work"), "GOLANGCI_LINT_CACHE="+workspaceCache).
						WithArgs("--default=none", "--enable="+test.linter, "./a", "./b").Runner().Run().
						ExpectExitCode(exitcodes.IssuesFound).ExpectOutputContains("a/p.go:2:", "too old").ExpectOutputNotContains("b/p.go:2:")
				}
			})
		})
	}
}

func runWithCache(t *testing.T, binPath, cacheDir string, env []string, args ...string) *testshared.RunnerResult {
	t.Helper()

	return testshared.NewRunnerBuilder(t).
		WithBinPath(binPath).
		WithNoConfig().
		WithEnviron(append(env, "GOLANGCI_LINT_CACHE="+cacheDir)...).
		WithArgs(append([]string{"--default=none", "--show-stats=false"}, args...)...).
		Runner().
		Run()
}

// setupModule creates a module and changes the working directory to it.
func setupModule(t *testing.T, files map[string]string) string {
	t.Helper()

	dir := t.TempDir()

	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))

		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}

	t.Chdir(dir)

	return dir
}

func appendFile(t *testing.T, path, content string) {
	t.Helper()

	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)

	_, err = f.WriteString(content)
	require.NoError(t, err)

	require.NoError(t, f.Close())
}

func TestCache_workspaceManifests(t *testing.T) {
	bin := testshared.InstallGolangciLint(t)
	dir := setupModule(t, map[string]string{
		"go.work":  "go 1.25\nuse (\n ./a\n ./b\n)\n",
		"a/go.mod": "module example.com/a\ngo 1.25\nreplace example.com/adep => ../other\n",
		"a/p.go":   "package a\n",
		"b/go.mod": "module example.com/b\ngo 1.25\nreplace example.com/bdep => ../other\n",
		"b/p.go":   "package b\n",
	})
	cacheDir := t.TempDir()
	run := func() *testshared.RunnerResult {
		return runWithCache(t, bin, cacheDir, []string{"GOWORK=" + filepath.Join(dir, "go.work"), debugCache},
			"--enable=gomoddirectives", "./a/...", "./b/...").ExpectExitCode(exitcodes.IssuesFound)
	}
	a := filepath.Join("a", "go.mod") + ":3:1: local replacement are not allowed: example.com/adep"
	b := filepath.Join("b", "go.mod") + ":3:1: local replacement are not allowed: example.com/bdep"
	run().ExpectOutputContains(a, b)
	run().ExpectOutputContains(a, b, "analyzing 0/1 packages")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a", "go.mod"), []byte("module example.com/a\ngo 1.25\n"), 0o600))
	run().ExpectOutputContains(b).ExpectOutputNotContains(a)
}

func TestCache_linterSettings(t *testing.T) {
	bin := testshared.InstallGolangciLint(t)
	setupModule(t, map[string]string{
		"go.mod": "module example.com/m\ngo 1.25\n",
		"p.go":   "package p\nimport \"fmt\"\nfunc f() error {return nil}\nfunc F(){\n _ = f()\n fmt.Printf(\"%d\", \"a\")\n _ = f(); fmt.Printf(\"%d\", \"b\") }\n",
	})
	cacheDir := t.TempDir()
	run := func(checkBlank, verbose bool) *testshared.RunnerResult {
		cfg := fmt.Sprintf("version: \"2\"\nlinters:\n  default: none\n  enable: [govet,errcheck]\n  settings:\n    errcheck:\n      check-blank: %t\n    goconst:\n      numbers: %t\n", checkBlank, verbose)
		return testshared.NewRunnerBuilder(t).WithBinPath(bin).WithConfig(cfg).
			WithEnviron("GOLANGCI_LINT_CACHE="+cacheDir, debugCache).Runner().Run().
			ExpectExitCode(exitcodes.IssuesFound).ExpectOutputContains("fmt.Printf format %d")
	}
	run(false, false).ExpectOutputNotContains("Error return value").ExpectOutputRegexp(`p.go:7:\d+: .*fmt.Printf format`)
	run(false, true).ExpectOutputRegexp("errcheck: Loaded .*analyzing 0/1 packages")
	run(true, true).ExpectOutputRegexp("govet: Loaded .*analyzing 0/1 packages").
		ExpectOutputRegexp("errcheck: Loaded .*analyzing 1/1 packages").ExpectOutputRegexp(`p.go:7:\d+: Error return value`)
	run(true, true).ExpectOutputRegexp(`p.go:7:\d+: Error return value`)
	run(false, false).ExpectOutputNotContains("Error return value").ExpectOutputRegexp(`p.go:7:\d+: .*fmt.Printf format`)
}

func TestCache_assembly(t *testing.T) {
	bin := testshared.InstallGolangciLint(t)
	const valid = "TEXT ·F(SB),0,$0-8\n RET\n"
	dir := setupModule(t, map[string]string{
		"go.mod":    "module example.com/m\ngo 1.25\n",
		"p.go":      "package p\nfunc F(x uint64)\n",
		"p_amd64.s": valid,
	})
	cacheDir := t.TempDir()
	run := func() *testshared.RunnerResult {
		return runWithCache(t, bin, cacheDir, []string{debugCache, "GOARCH=amd64", "CGO_ENABLED=0"}, "--enable=govet")
	}
	run().ExpectExitCode(exitcodes.Success)
	path := filepath.Join(dir, "p_amd64.s")
	require.NoError(t, os.WriteFile(path, []byte(strings.Replace(valid, "$0-8", "$0-2", 1)), 0o600))
	// The CLI filters reports on assembly files after caching raw diagnostics.
	run().ExpectExitCode(exitcodes.Success).ExpectOutputContains("Saved 1 issues from 1 packages")
	run().ExpectExitCode(exitcodes.Success).ExpectOutputContains("Loaded 1 issues from cache")
	require.NoError(t, os.WriteFile(path, []byte(valid), 0o600))
	run().ExpectExitCode(exitcodes.Success)
}

func TestCache_packageLocalSyntax(t *testing.T) {
	bin := testshared.InstallGolangciLint(t)
	dir := setupModule(t, map[string]string{
		"go.mod":     "module example.com/m\ngo 1.25\n",
		"dep/dep.go": "package dep\nimport \"fmt\"\nconst N = 1\nfunc Print() { fmt.Println(N) }\n",
		"p/p.go":     "package p\nimport \"example.com/m/dep\"\nconst Número = dep.N\n",
	})
	cacheDir := t.TempDir()
	run := func() *testshared.RunnerResult {
		return runWithCache(t, bin, cacheDir, []string{debugCache}, "--enable=asciicheck,nestif,govet,staticcheck,gocyclo", "./p")
	}
	run().ExpectExitCode(exitcodes.IssuesFound).ExpectOutputContains("(asciicheck)")
	appendFile(t, filepath.Join(dir, "dep", "dep.go"), "// A comment.\n")
	run().ExpectExitCode(exitcodes.IssuesFound).
		ExpectOutputRegexp("asciicheck: Loaded 1 .*analyzing 0/1 packages").
		ExpectOutputRegexp("nestif: Loaded 0 .*analyzing 0/1 packages").
		ExpectOutputRegexp("govet: Loaded .*analyzing 0/1 packages").
		ExpectOutputRegexp("staticcheck: Loaded .*analyzing 0/1 packages").
		ExpectOutputRegexp("gocyclo: Loaded .*analyzing 1/1 packages")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "dep", "dep.go"), []byte("package dep\nconst M = 2\n"), 0o600))
	run().ExpectExitCode(exitcodes.IssuesFound).ExpectOutputContains("undefined: dep.N", "(typecheck)")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "p", "p.go"), []byte("package p\n"), 0o600))
	run().ExpectExitCode(exitcodes.Success)
}

func TestCache_changedExport(t *testing.T) {
	bin := testshared.InstallGolangciLint(t)
	dir := setupModule(t, map[string]string{
		"go.mod":       "module example.com/m\ngo 1.25\n",
		"leaf/leaf.go": "package leaf\ntype T struct{}\nfunc (T) Call() int { return 0 }\n",
		"api/api.go":   "package api\nimport \"example.com/m/leaf\"\ntype T = leaf.T\n",
		"client/p.go":  "package client\nimport \"example.com/m/api\"\nfunc F(t api.T) { t.Call() }\n",
	})
	cacheDir := t.TempDir()
	run := func() *testshared.RunnerResult {
		result := runWithCache(t, bin, cacheDir, []string{debugCache}, "--enable=errcheck", "./client")
		return result
	}
	first := run()
	first.ExpectExitCode(exitcodes.Success)
	path := filepath.Join(dir, "leaf", "leaf.go")
	appendFile(t, path, "// ordinary edit\n")
	same := run()
	same.ExpectExitCode(exitcodes.Success).ExpectOutputRegexp("errcheck: Loaded .*analyzing 0/1 packages")
	const changed = "package leaf\ntype T struct{}\nfunc (T) Call() error { return nil }\n"
	err := os.WriteFile(path, []byte(changed), 0o600)
	require.NoError(t, err)
	updated := run()
	updated.ExpectExitCode(exitcodes.IssuesFound).ExpectOutputContains("t.Call", "(errcheck)")
}

func TestCache_reexportedFacts(t *testing.T) {
	bin := testshared.InstallGolangciLint(t)
	const src = "package leaf\ntype T struct{}\n// Deprecated: FIRST.\nfunc (T) Old() {}\n"
	dir := setupModule(t, map[string]string{
		"go.mod":       "module example.com/m\ngo 1.25\n",
		"leaf/leaf.go": src,
		"api/api.go":   "package api\nimport \"example.com/m/leaf\"\ntype T = leaf.T\n",
		"client/p.go":  "package client\nimport \"example.com/m/api\"\nfunc Call(t api.T) { t.Old() }\n",
	})
	cacheDir := t.TempDir()
	run := func() *testshared.RunnerResult {
		builder := testshared.NewRunnerBuilder(t).WithBinPath(bin).WithConfig(`
version: "2"
linters:
  default: none
  enable: [staticcheck]
  settings:
    staticcheck:
      checks: [SA1019]
`).WithEnviron("GOLANGCI_LINT_CACHE="+cacheDir, debugCache).WithArgs("./client")
		result := builder.Runner().Run()
		return result
	}
	first := run()
	first.ExpectExitCode(exitcodes.IssuesFound).ExpectOutputContains("FIRST.")
	path := filepath.Join(dir, "leaf", "leaf.go")
	appendFile(t, path, "// unrelated\n")
	same := run()
	same.ExpectOutputContains("FIRST.").ExpectOutputRegexp("staticcheck: Loaded 1 .*analyzing 0/1 packages")

	changed := strings.Replace(src, "FIRST", "OTHER", 1)
	err := os.WriteFile(path, []byte(changed), 0o600)
	require.NoError(t, err)
	updated := run()
	updated.ExpectOutputContains("OTHER.").ExpectOutputNotContains("FIRST.").
		ExpectOutputRegexp("staticcheck: Loaded 0 .*analyzing 1/1 packages")

	removed := strings.Replace(changed, "Deprecated:", "Ordinary:  ", 1)
	err = os.WriteFile(path, []byte(removed), 0o600)
	require.NoError(t, err)
	clean := run()
	clean.ExpectExitCode(exitcodes.Success).ExpectOutputNotContains("is deprecated")
}

func TestCache_ruleguardSource(t *testing.T) {
	bin := testshared.InstallGolangciLint(t)
	dir := setupModule(t, map[string]string{
		"go.mod": "module example.com/m\ngo 1.25\nrequire github.com/quasilyte/go-ruleguard/dsl v0.3.23\n",
		"go.sum": `github.com/quasilyte/go-ruleguard/dsl v0.3.23 h1:lxjt5B6ZCiBeeNO8/oQsegE6fLeCzuMRoVWSkXC4uvY=
github.com/quasilyte/go-ruleguard/dsl v0.3.23/go.mod h1:KeCP03KrjuSO0H1kTuZQCWlQPulDV6YMIXmpQss17rU=
`,
		"p/p.go": "package p\nfunc F(){ println(1) }\n",
	})
	path := filepath.Join(dir, "rules.go")
	cacheDir := t.TempDir()
	run := func() *testshared.RunnerResult {
		return testshared.NewRunnerBuilder(t).WithBinPath(bin).WithConfig(fmt.Sprintf(`
version: "2"
linters:
  default: none
  enable: [gocritic]
  settings:
    gocritic:
      disable-all: true
      enabled-checks: [ruleguard]
      settings:
        ruleguard:
          rules: %q
          failOn: all
`, path)).WithEnviron("GOLANGCI_LINT_CACHE="+cacheDir, debugCache).WithArgs("./p").Runner().Run()
	}
	writeRule := func(message string) {
		src := fmt.Sprintf("package gorules\nimport \"github.com/quasilyte/go-ruleguard/dsl\"\nfunc check(m dsl.Matcher) {m.Match(\"println($x)\").Report(%q)}\n", message)
		require.NoError(t, os.WriteFile(path, []byte(src), 0o600))
	}
	writeRule("first message")
	run().ExpectExitCode(exitcodes.IssuesFound).ExpectOutputContains("first message")
	run().ExpectExitCode(exitcodes.IssuesFound).ExpectOutputRegexp("gocritic: Loaded 1 .*analyzing 0/1 packages")
	writeRule("second message")
	run().ExpectExitCode(exitcodes.IssuesFound).ExpectOutputContains("second message").ExpectOutputNotContains("first message")
}
