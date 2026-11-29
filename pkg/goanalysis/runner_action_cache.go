package goanalysis

import (
	"bytes"
	"crypto/sha256"
	"encoding/gob"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/types"
	"io"
	"reflect"
	"slices"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/types/objectpath"

	"github.com/golangci/golangci-lint/v2/internal/cache"
)

type Fact struct {
	Path     string // non-empty only for object facts
	Fact     analysis.Fact
	Digest   string
	Exported bool
}

type factValue struct {
	value  analysis.Fact
	digest string
}

func (act *action) loadActionCachedFacts(reload bool) bool {
	if reload {
		if !act.loadCachedFactsOk && !act.retryFactsFromSource {
			return act.loadCachedFactsOk
		}
	} else if act.loadCachedFactsDone { // can't be set in parallel
		return act.loadCachedFactsOk
	}

	act.retryFactsFromSource = false
	act.loadCachedFactsOk = act.loadCacheFacts(reload)
	act.loadCachedFactsDone = true

	return act.loadCachedFactsOk
}

func (act *action) loadCacheFacts(reset bool) bool {
	if act.isInitialPkg {
		return true // load cached facts only for non-initial packages
	}

	if len(act.Analyzer.FactTypes) == 0 {
		return true // no need to load facts
	}

	if reset {
		act.objectFacts = make(map[objectFactKey]*factValue)
		act.packageFacts = make(map[packageFactKey]*factValue)
	}

	if !act.loadPersistedFacts() {
		return false
	}

	// The cache only stores the facts a package produces about its own objects.
	// The facts a package re-exports from its dependencies (see exportedFrom) are not persisted,
	// to avoid duplicating them in every cache entry (which grows quadratically with the import graph).
	// Instead, we rebuild them in memory here by inheriting from the dependencies,
	// exactly like analyze() does for packages analyzed from source.
	// This is safe because every dependency is fully analyzed (from cache or source) before this package is loaded,
	// so their facts are already available.
	act.inheritFactsFromDeps()

	return true
}

// inheritFactsFromDeps rebuilds, in memory,
// the facts re-exported from this action's dependencies (vertical edges: same analyzer, different package),
// mirroring the inheritance performed by analyze() for packages analyzed from source.
func (act *action) inheritFactsFromDeps() {
	for _, dep := range act.Deps {
		if dep.Package == act.Package || dep.Analyzer != act.Analyzer {
			continue
		}

		inheritFacts(act, dep)
	}
}

func (act *action) persistFactsToCache() error {
	analyzer := act.Analyzer

	if len(analyzer.FactTypes) == 0 || act.runner.factKeys[analyzer] == "" {
		return nil
	}

	// Persist only the facts this package produces about its own objects.
	//
	// Facts about objects from other packages (inherited through this package's export data) are intentionally NOT persisted:
	// doing so duplicates them in every cache entry along the import graph and makes the cache grow quadratically.
	// When a package is restored from the cache,
	// those re-exported facts are rebuilt in memory by inheriting from its dependencies (see inheritFactsFromDeps).

	_, cutoff := act.runner.factInputs[analyzer]
	var record storedFacts
	for key, fact := range act.packageFacts {
		if key.pkg != act.Package.Types {
			// The fact is inherited from another package.
			continue
		}

		entry := act.encodeFact("", fact)
		record.Facts = append(record.Facts, entry)
	}

	for key, fact := range act.objectFacts {
		obj := key.obj

		if obj.Pkg() != act.Package.Types {
			// The fact is inherited from another package.
			continue
		}

		path, err := objectpath.For(obj)
		if err != nil {
			// These objects are visible to a source-loaded importer via AllObjectFacts.
			// Keep them distinct from facts restored through an export object path.
			if cutoff && exportedFrom(obj, act.Package.Types) {
				act.identifySourceFact(obj, fact)
				record.NeedsSource = true
			}
			continue
		}

		entry := act.encodeFact(string(path), fact)
		entry.Exported = cutoff && exportedFrom(obj, act.Package.Types)
		record.Facts = append(record.Facts, entry)
	}

	if isFactsCacheDebug {
		factsCacheDebugf("Caching %d facts for package %q and analyzer %s", len(record.Facts), act.Package.Name, act.Analyzer.Name)
	}

	act.hashExportedFacts()
	record.ExportHash = act.factHash
	err := act.runner.pkgCache.Put(act.Package, act.factKey.mode, act.factKey.subkey+"/facts-v3", record)
	return err
}

type storedFacts struct {
	Facts       []Fact
	ExportHash  string // keyed by the inputs that produced the complete outgoing fact set
	NeedsSource bool   // an observable object has no export path
}

func (act *action) identifySourceFact(obj types.Object, fact *factValue) {
	pos := act.Package.Fset.PositionFor(obj.Pos(), false)
	if !pos.IsValid() {
		return
	}
	source, err := act.runner.pkgCache.SourceHash(act.Package)
	if err != nil {
		return
	}
	rel := cache.RelativePosition(act.Package.Module, pos)
	path := fmt.Sprintf("source/%s/%q/%d/%s", source, rel.Filename, rel.Offset, obj.Id())
	fact.digest = factDigest(act.Package.ID, path, fact.value)
}

func (act *action) encodeFact(path string, fact *factValue) Fact {
	_, needed := act.runner.factInputs[act.Analyzer]
	if needed {
		fact.digest = factDigest(act.Package.ID, path, fact.value)
	}
	record := Fact{Path: path, Fact: fact.value, Digest: fact.digest}
	return record
}

// Gob's wire type IDs and map iteration order can differ across processes.
// Use canonical JSON only for values that round-trip without loss.
func factDigest(pkgID, path string, value analysis.Fact) string {
	typ := reflect.TypeOf(value).Elem()
	data, err := json.Marshal(value)
	clone := reflect.New(typ).Interface()
	if err == nil {
		err = json.Unmarshal(data, clone)
	}
	encoding := "json"
	if err != nil || !reflect.DeepEqual(value, clone) {
		// Some facts use a custom gob encoding for private fields.
		var buf bytes.Buffer
		encoder := gob.NewEncoder(&buf)
		err = encoder.Encode(value)
		if err != nil {
			return ""
		}
		data = buf.Bytes()
		encoding = "gob"
	}
	hash := sha256.New()
	_, _ = fmt.Fprintf(hash, "%q %q %q %q %s\n", pkgID, path, typ.PkgPath(), typ.Name(), encoding)
	_, _ = hash.Write(data)
	digest := hex.EncodeToString(hash.Sum(nil))
	return digest
}

// Hash the same set inheritFacts exposes to an importer, including re-exports.
// An empty fact set has the same identity regardless of the import graph shape.
func (act *action) hashExportedFacts() {
	_, needed := act.runner.factInputs[act.Analyzer]
	if !needed {
		return
	}
	act.factHash = ""
	var digests []string
	for key, fact := range act.objectFacts {
		if !exportedFrom(key.obj, act.Package.Types) {
			continue
		}
		if fact.digest == "" {
			return
		}
		digests = append(digests, fact.digest)
	}
	for _, fact := range act.packageFacts {
		if fact.digest == "" {
			return
		}
		digests = append(digests, fact.digest)
	}
	slices.Sort(digests)
	hash := sha256.New()
	for _, digest := range digests {
		_, _ = io.WriteString(hash, digest)
	}
	act.factHash = hex.EncodeToString(hash.Sum(nil))
}

func (act *action) loadPersistedFacts() bool {
	if act.runner.factKeys[act.Analyzer] == "" {
		return false
	}
	var record storedFacts

	err := act.runner.pkgCache.Get(act.Package, act.factKey.mode, act.factKey.subkey+"/facts-v3", &record)
	if err != nil {
		if !errors.Is(err, cache.ErrMissing) && !errors.Is(err, io.EOF) {
			act.runner.log.Warnf("Failed to get persisted facts: %s", err)
		}

		if isFactsCacheDebug {
			factsCacheDebugf("No cached facts for package %q and analyzer %s", act.Package.Name, act.Analyzer.Name)
		}

		return false
	}

	if record.NeedsSource {
		return false
	}
	facts := record.Facts
	if isFactsCacheDebug {
		factsCacheDebugf("Loaded %d cached facts for package %q and analyzer %s", len(facts), act.Package.Name, act.Analyzer.Name)
	}

	for _, f := range facts {
		if f.Path == "" { // this is a package fact
			key := packageFactKey{pkg: act.Package.Types, typ: act.factType(f.Fact)}
			act.packageFacts[key] = &factValue{value: f.Fact, digest: f.Digest}
			continue
		}

		obj, err := objectpath.Object(act.Package.Types, objectpath.Path(f.Path))
		if err != nil {
			// Export data may omit methods on unexported receiver types.
			// Importers can enumerate those facts when the producer ran from source.
			if f.Exported {
				act.retryFactsFromSource = true
				return false
			}
			continue
		}
		factKey := objectFactKey{obj, act.factType(f.Fact)}
		act.objectFacts[factKey] = &factValue{value: f.Fact, digest: f.Digest}
	}

	act.factHash = record.ExportHash
	return true
}
