package test

import (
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
		"p/p.go": "package p\n\nimport \"fmt\"\n\nfunc F() { fmt.Printf(\"%d\", \"a\") }\n",
	})

	cacheDir := t.TempDir()

	run := func(gomaxprocs string) *testshared.RunnerResult {
		return runWithCache(t, binPath, cacheDir, []string{debugCache, "GOMAXPROCS=" + gomaxprocs}, "--enable=govet").
			ExpectExitCode(exitcodes.IssuesFound).
			ExpectOutputContains("fmt.Printf format %d has arg \"a\" of wrong type string")
	}

	run("1").ExpectOutputContains("analyzing 1/1 packages")

	run("2").ExpectOutputContains("analyzing 0/1 packages")
}

// The issues of the linters reading go.mod are never cached,
// the issues of the other linters stay cached.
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
