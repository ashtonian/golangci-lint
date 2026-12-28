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

	// The cache only stores the facts a package produces about its own objects.
	// The facts about the dependencies are read from the actions of the dependencies (see runner_facts.go).
	return act.loadPersistedFacts()
}

func (act *action) persistFactsToCache() error {
	analyzer := act.Analyzer

	if len(analyzer.FactTypes) == 0 || act.runner.factKeys[analyzer] == "" {
		return nil
	}

	// Persist only the facts this package produces about its own objects.
	// An action only holds facts about its own package (see runner_facts.go),
	// the checks below are a safeguard: the facts about other packages must not be persisted,
	// doing so duplicates them in every cache entry along the import graph and makes the cache grow quadratically.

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
	record.TransitHash = act.transitHash
	err := act.runner.pkgCache.Put(act.Package, act.factKey.mode, act.factKey.subkey+factsRecordSuffix, record)
	return err
}

// factsRecordSuffix versions storedFacts: a record holds hashes computed by hashExportedFacts,
// and hashes computed by different rules must not meet.
const factsRecordSuffix = "/facts-v4"

type storedFacts struct {
	Facts       []Fact
	ExportHash  string // the factHash of the action, valid for the inputs the record is keyed by
	TransitHash string // the transitHash of the action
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

// factSet identifies a set of facts by the digests of its members.
type factSet struct {
	members []string
	unknown bool // a member has no digest, so the set has no identity
}

func (s *factSet) add(kind, digest string) {
	if digest == "" {
		s.unknown = true
		return
	}
	s.members = append(s.members, kind+" "+digest)
}

// hash returns the identity of the set, or "" when a member has no digest.
func (s *factSet) hash() string {
	if s.unknown {
		return ""
	}
	slices.Sort(s.members)
	hash := sha256.New()
	for _, member := range s.members {
		_, _ = fmt.Fprintln(hash, member)
	}
	digest := hex.EncodeToString(hash.Sum(nil))
	return digest
}

var noFactsHash = new(factSet).hash()

// hashExportedFacts identifies the facts the dependents of the package can read.
// An action holds the facts of its own package only (see runner_facts.go), so each kind of reader gets a hash:
//   - transitHash covers the facts of the package that an indirect dependent reads;
//   - factHash covers what an importer reads through the package:
//     the facts of the package, and the facts of each of its dependencies that an indirect dependent reads.
//
// Both apply objectFactVisible, the rule the lookups apply.
// They identify sets of facts: a dependency without facts contributes nothing,
// so an import added or removed below the package changes them only when it changes what can be read.
func (act *action) hashExportedFacts() {
	_, needed := act.runner.factInputs[act.Analyzer]
	if !needed {
		return
	}

	var direct, transit factSet
	for key, fact := range act.objectFacts {
		if objectFactVisible(key.obj, true) {
			direct.add("fact", fact.digest)
		}
		if objectFactVisible(key.obj, false) {
			transit.add("fact", fact.digest)
		}
	}
	for _, fact := range act.packageFacts {
		direct.add("fact", fact.digest)
		transit.add("fact", fact.digest)
	}
	act.transitHash = transit.hash()

	act.forEachDepFactProducer(func(producer *action, _ bool) {
		if producer.Package.PkgPath == unsafePkgName {
			return // never analyzed: it has no facts, and no hash
		}
		if producer.transitHash != noFactsHash {
			direct.add("dependency", producer.transitHash)
		}
	})
	act.factHash = direct.hash()
}

func (act *action) loadPersistedFacts() bool {
	if act.runner.factKeys[act.Analyzer] == "" {
		return false
	}
	var record storedFacts

	err := act.runner.pkgCache.Get(act.Package, act.factKey.mode, act.factKey.subkey+factsRecordSuffix, &record)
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
	act.transitHash = record.TransitHash
	return true
}
