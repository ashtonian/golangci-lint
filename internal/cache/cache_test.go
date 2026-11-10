package cache

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/tools/go/packages"

	"github.com/golangci/golangci-lint/v2/pkg/logutils"
	"github.com/golangci/golangci-lint/v2/pkg/timeutils"
)

func setupCache(t *testing.T) *Cache {
	t.Helper()

	log := logutils.NewStderrLog("skip")
	sw := timeutils.NewStopwatch("pkgcache", log)

	pkgCache, err := NewCache(sw, log)
	require.NoError(t, err)

	return pkgCache
}

func fakePackage() *packages.Package {
	return &packages.Package{
		PkgPath: "github.com/golangci/example",
		CompiledGoFiles: []string{
			"./testdata/hello.go",
		},
		Imports: map[string]*packages.Package{
			"a": {
				PkgPath: "github.com/golangci/example/a",
			},
			"b": {
				PkgPath: "github.com/golangci/example/b",
			},
			"unsafe": {
				PkgPath: "unsafe",
			},
		},
	}
}

type Foo struct {
	Value string
}

func TestCache_Put(t *testing.T) {
	t.Setenv("GOLANGCI_LINT_CACHE", t.TempDir())

	pkgCache := setupCache(t)

	pkg := fakePackage()

	in := &Foo{Value: "hello"}

	err := pkgCache.Put(pkg, HashModeNeedAllDeps, "key", in)
	require.NoError(t, err)

	out := &Foo{}
	err = pkgCache.Get(pkg, HashModeNeedAllDeps, "key", out)
	require.NoError(t, err)

	assert.Equal(t, in, out)

	pkgCache.Close()
}

func TestCache_Get_missing_data(t *testing.T) {
	t.Setenv("GOLANGCI_LINT_CACHE", t.TempDir())

	pkgCache := setupCache(t)

	pkg := fakePackage()

	out := &Foo{}
	err := pkgCache.Get(pkg, HashModeNeedAllDeps, "key", out)
	require.Error(t, err)

	require.ErrorIs(t, err, ErrMissing)

	pkgCache.Close()
}

func TestCache_buildKey(t *testing.T) {
	pkgCache := setupCache(t)

	pkg := fakePackage()

	actionID, err := pkgCache.buildKey(pkg, HashModeNeedAllDeps, "")
	require.NoError(t, err)

	assert.Equal(t, "c0cb0e9b3f0a923b76c86968bc507bb59945155a7c82e93ab00362565c8d191b", fmt.Sprintf("%x", actionID))
}

func TestCache_pkgActionID(t *testing.T) {
	pkgCache := setupCache(t)

	pkg := fakePackage()

	actionID, err := pkgCache.pkgActionID(pkg, HashModeNeedAllDeps)
	require.NoError(t, err)

	assert.Equal(t, "22b83cb82644e5b7e026f3223997f0a683646173e8ed815adeeab580e9287c07", fmt.Sprintf("%x", actionID))
}

func TestCache_packageHash_load(t *testing.T) {
	pkgCache := setupCache(t)

	pkg := fakePackage()

	pkgCache.pkgHashes.Store(pkg, hashResults{HashModeNeedAllDeps: "fake"})

	hash, err := pkgCache.packageHash(pkg, HashModeNeedAllDeps)
	require.NoError(t, err)

	assert.Equal(t, "fake", hash)
}

func TestCache_packageHash_store(t *testing.T) {
	pkgCache := setupCache(t)

	pkg := fakePackage()

	hash, err := pkgCache.packageHash(pkg, HashModeNeedAllDeps)
	require.NoError(t, err)

	assert.Equal(t, "4078de105228ed23c63bf87fe5b7e058af591f8239e731faa4f28114b325acd0", hash)

	results, ok := pkgCache.pkgHashes.Load(pkg)
	require.True(t, ok)

	hashRes := results.(hashResults)

	require.Len(t, hashRes, 3)

	assert.Equal(t, "48b01489ee9ccdab4382a732767cf4a2352b18779893414e126ccd06886cfc6e", hashRes[HashModeNeedOnlySelf])
	assert.Equal(t, "f6eff743b04c1db3bed29fb1ed14d96a60e089dec9db7d7ca35bf3ccf0061e23", hashRes[HashModeNeedDirectDeps])
	assert.Equal(t, "4078de105228ed23c63bf87fe5b7e058af591f8239e731faa4f28114b325acd0", hashRes[HashModeNeedAllDeps])
}

func TestCache_computeHash(t *testing.T) {
	pkgCache := setupCache(t)

	pkg := fakePackage()

	results, err := pkgCache.computePkgHash(pkg)
	require.NoError(t, err)

	require.Len(t, results, 3)

	assert.Equal(t, "48b01489ee9ccdab4382a732767cf4a2352b18779893414e126ccd06886cfc6e", results[HashModeNeedOnlySelf])
	assert.Equal(t, "f6eff743b04c1db3bed29fb1ed14d96a60e089dec9db7d7ca35bf3ccf0061e23", results[HashModeNeedDirectDeps])
	assert.Equal(t, "4078de105228ed23c63bf87fe5b7e058af591f8239e731faa4f28114b325acd0", results[HashModeNeedAllDeps])
}

func TestCache_computePkgHash_inputs(t *testing.T) {
	// The file hashes are memoized by path, so each content has its own directory.
	dirA := writeFiles(t, map[string]string{"a.go": "package a\n", "z_linux.go": "package a\n"})
	dirB := writeFiles(t, map[string]string{"a.go": "package a\n", "z_linux.go": "package a // changed\n"})

	module := func(dir, goVersion string) *packages.Module {
		return &packages.Module{Path: "example.com/m", Dir: dir, GoVersion: goVersion}
	}

	testCases := []struct {
		desc  string
		a, b  func() *packages.Package
		equal bool
	}{
		{
			desc: "same inputs",
			a: func() *packages.Package {
				return fakeModulePackage(module(dirA, "1.25"), []string{"a.go", "z_linux.go"}, nil, nil, dirA)
			},
			b: func() *packages.Package {
				return fakeModulePackage(module(dirA, "1.25"), []string{"a.go", "z_linux.go"}, nil, nil, dirA)
			},
			equal: true,
		},
		{
			desc: "same inputs in another directory",
			a: func() *packages.Package {
				return fakeModulePackage(module(dirA, "1.25"), []string{"a.go"}, nil, nil, dirA)
			},
			b: func() *packages.Package {
				return fakeModulePackage(module(dirB, "1.25"), []string{"a.go"}, nil, nil, dirB)
			},
			equal: true,
		},
		{
			desc: "file moved from compiled to ignored",
			a: func() *packages.Package {
				return fakeModulePackage(module(dirA, "1.25"), []string{"a.go", "z_linux.go"}, nil, nil, dirA)
			},
			b: func() *packages.Package {
				return fakeModulePackage(module(dirA, "1.25"), []string{"a.go"}, []string{"z_linux.go"}, nil, dirA)
			},
		},
		{
			desc: "file moved from ignored to other",
			a: func() *packages.Package {
				return fakeModulePackage(module(dirA, "1.25"), []string{"a.go"}, []string{"z_linux.go"}, nil, dirA)
			},
			b: func() *packages.Package {
				return fakeModulePackage(module(dirA, "1.25"), []string{"a.go"}, nil, []string{"z_linux.go"}, dirA)
			},
		},
		{
			desc: "compiled file content changed",
			a: func() *packages.Package {
				return fakeModulePackage(module(dirA, "1.25"), []string{"a.go", "z_linux.go"}, nil, nil, dirA)
			},
			b: func() *packages.Package {
				return fakeModulePackage(module(dirB, "1.25"), []string{"a.go", "z_linux.go"}, nil, nil, dirB)
			},
		},
		{
			desc: "ignored file content changed",
			a: func() *packages.Package {
				return fakeModulePackage(module(dirA, "1.25"), []string{"a.go"}, []string{"z_linux.go"}, nil, dirA)
			},
			b: func() *packages.Package {
				return fakeModulePackage(module(dirB, "1.25"), []string{"a.go"}, []string{"z_linux.go"}, nil, dirB)
			},
		},
		{
			desc: "other file content changed",
			a: func() *packages.Package {
				return fakeModulePackage(module(dirA, "1.25"), []string{"a.go"}, nil, []string{"z_linux.go"}, dirA)
			},
			b: func() *packages.Package {
				return fakeModulePackage(module(dirB, "1.25"), []string{"a.go"}, nil, []string{"z_linux.go"}, dirB)
			},
		},
		{
			desc: "go version changed",
			a: func() *packages.Package {
				return fakeModulePackage(module(dirA, "1.24"), []string{"a.go"}, nil, nil, dirA)
			},
			b: func() *packages.Package {
				return fakeModulePackage(module(dirA, "1.25"), []string{"a.go"}, nil, nil, dirA)
			},
		},
		{
			desc: "no module",
			a: func() *packages.Package {
				return fakeModulePackage(nil, []string{"a.go"}, nil, nil, dirA)
			},
			b: func() *packages.Package {
				return fakeModulePackage(nil, []string{"a.go"}, nil, nil, dirA)
			},
			equal: true,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			hashA, err := setupCache(t).computePkgHash(test.a())
			require.NoError(t, err)

			hashB, err := setupCache(t).computePkgHash(test.b())
			require.NoError(t, err)

			for _, mode := range []HashMode{HashModeNeedOnlySelf, HashModeNeedDirectDeps, HashModeNeedAllDeps} {
				if test.equal {
					assert.Equal(t, hashA[mode], hashB[mode], "mode %d", mode)
				} else {
					assert.NotEqual(t, hashA[mode], hashB[mode], "mode %d", mode)
				}
			}
		})
	}
}

func TestCache_computePkgHash_dependency(t *testing.T) {
	dirA := writeFiles(t, map[string]string{"dep.go": "package dep\n"})
	dirB := writeFiles(t, map[string]string{"dep.go": "package dep // changed\n"})
	dirMain := writeFiles(t, map[string]string{"main.go": "package main\n"})

	hash := func(depDir string) hashResults {
		dep := fakeModulePackage(&packages.Module{Path: "example.com/dep", Dir: depDir}, []string{"dep.go"}, nil, nil, depDir)
		dep.PkgPath = "example.com/dep"

		pkg := fakeModulePackage(&packages.Module{Path: "example.com/m", Dir: dirMain}, []string{"main.go"}, nil, nil, dirMain)
		pkg.Imports = map[string]*packages.Package{dep.PkgPath: dep}

		results, err := setupCache(t).computePkgHash(pkg)
		require.NoError(t, err)

		return results
	}

	hashA := hash(dirA)
	hashB := hash(dirB)

	assert.Equal(t, hashA[HashModeNeedOnlySelf], hashB[HashModeNeedOnlySelf])
	assert.NotEqual(t, hashA[HashModeNeedDirectDeps], hashB[HashModeNeedDirectDeps])
	assert.NotEqual(t, hashA[HashModeNeedAllDeps], hashB[HashModeNeedAllDeps])
}

func fakeModulePackage(module *packages.Module, compiled, ignored, other []string, dir string) *packages.Package {
	abs := func(names []string) []string {
		var files []string
		for _, name := range names {
			files = append(files, filepath.Join(dir, name))
		}

		return files
	}

	return &packages.Package{
		PkgPath:         "example.com/m",
		Module:          module,
		CompiledGoFiles: abs(compiled),
		IgnoredFiles:    abs(ignored),
		OtherFiles:      abs(other),
	}
}

func writeFiles(t *testing.T, files map[string]string) string {
	t.Helper()

	dir := t.TempDir()

	for name, content := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
	}

	return dir
}
