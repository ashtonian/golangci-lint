package goanalysis

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"maps"
	"slices"
	"sync"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/packages"

	"github.com/golangci/golangci-lint/v2/internal/cache"
)

// An exact source hit avoids building the action graph. On an exact miss,
// a second lookup is possible once direct imports have produced their facts.
type issueRequest struct {
	owner    *Linter
	base     resultKey
	inputs   []*analysis.Analyzer
	eligible bool
	key      string
	hit      bool
	issues   linterIssues
}

func exportFingerprint(pkg *packages.Package) func() string {
	filename := pkg.ExportFile
	read := func() string {
		f, data, err := openExportFile(filename)
		if err != nil {
			return ""
		}
		defer f.Close()

		hash := sha256.New()
		_, err = io.Copy(hash, data)
		if err != nil {
			return ""
		}
		limited, bounded := data.(*io.LimitedReader)
		if bounded && limited.N != 0 {
			return ""
		}
		digest := hex.EncodeToString(hash.Sum(nil))
		return digest
	}
	fingerprint := sync.OnceValue(read)
	return fingerprint
}

func (lp *loadingPackage) importKey(facts []*analysis.Analyzer) string {
	if lp.pkg.ExportFile == "" || lp.pkg.IllTyped || len(lp.pkg.Errors) != 0 {
		return ""
	}
	hash := sha256.New()
	for _, path := range lp.importPaths {
		if path == unsafePkgName {
			continue
		}
		dep := lp.imports[path]
		export := dep.exportID()
		if export == "" || dep.pkg.IllTyped || len(dep.pkg.Errors) != 0 {
			return ""
		}
		version := ""
		if dep.pkg.Module != nil {
			version = dep.pkg.Module.GoVersion
		}
		_, _ = fmt.Fprintf(hash, "import %q %q %q %s\n", path, dep.pkg.ID, version, export)
		for _, a := range facts {
			act := dep.factActions[a]
			if act == nil || act.factHash == "" || act.Err != nil {
				return ""
			}
			_, _ = fmt.Fprintf(hash, "fact %q %s\n", a.Name, act.factHash)
		}
	}
	digest := hex.EncodeToString(hash.Sum(nil))
	return digest
}

func (request *issueRequest) load(lp *loadingPackage) bool {
	if !request.eligible {
		return false
	}
	imports := lp.importKey(request.inputs)
	if imports == "" {
		return false
	}
	request.key = request.base.subkey + "/imports/" + imports
	key := resultKey{mode: cache.HashModeNeedOnlySelf, subkey: request.key}
	issues, err := loadPackageIssues(lp.pkgCache, lp.pkg, key)
	if err != nil {
		return false
	}
	request.hit = true
	request.issues = issues
	return true
}

func (lp *loadingPackage) selectActions() {
	for a, act := range lp.factActions {
		inputs, eligible := act.runner.factInputs[a]
		if !eligible {
			continue
		}
		imports := lp.importKey(inputs)
		if imports != "" {
			act.factKey = resultKey{mode: cache.HashModeNeedOnlySelf, subkey: act.factKey.subkey + "/imports/" + imports}
		}
	}

	if len(lp.requests) == 0 {
		return
	}
	required := make(map[*analysis.Analyzer]bool)
	for _, request := range lp.requests {
		if request.load(lp) {
			continue
		}
		for _, a := range request.owner.analyzers {
			required[a] = true
		}
	}
	lp.fromSource = len(required) != 0
	for _, act := range lp.actions {
		act.IsRoot = required[act.Analyzer]
		act.isInitialPkg = act.IsRoot
		act.needAnalyzeSource = act.IsRoot
	}
	for _, act := range lp.actions {
		if act.IsRoot {
			act.markDepsForAnalyzingSource()
		}
	}
}

func (lp *loadingPackage) indexImports() {
	lp.importPaths = slices.Sorted(maps.Keys(lp.imports))
	lp.factActions = make(map[*analysis.Analyzer]*action)
	for _, act := range lp.actions {
		if len(act.Analyzer.FactTypes) != 0 {
			lp.factActions[act.Analyzer] = act
		}
	}
}

// A configured analyzer may also run as another linter's prerequisite.
func exportSafeAnalyzers(linters []*Linter) map[*analysis.Analyzer]bool {
	opaque := make(map[*analysis.Analyzer]bool)
	for _, l := range linters {
		if l.exportInputs || l.packageLocal {
			continue
		}
		for _, a := range l.analyzers {
			opaque[a] = true
		}
	}
	safe := make(map[*analysis.Analyzer]bool)
	var visit func(*analysis.Analyzer) bool
	visit = func(a *analysis.Analyzer) bool {
		known, seen := safe[a]
		if seen {
			return known
		}
		allowed := !opaque[a]
		for _, req := range a.Requires {
			if !visit(req) {
				allowed = false
			}
		}
		safe[a] = allowed
		return allowed
	}
	for _, l := range linters {
		for _, a := range l.analyzers {
			visit(a)
		}
	}
	return safe
}
