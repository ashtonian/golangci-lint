package goanalysis

import (
	"crypto/sha256"
	"flag"
	"fmt"
	"reflect"
	"slices"

	"go.yaml.in/yaml/v3"
	"golang.org/x/tools/go/analysis"

	"github.com/golangci/golangci-lint/v2/internal/cache"
	"github.com/golangci/golangci-lint/v2/pkg/config"
)

func linterSettings(cfg *config.Config) map[string]any {
	values := make(map[string]any)
	v := reflect.ValueOf(cfg.Linters.Settings)
	for _, field := range reflect.VisibleFields(v.Type()) {
		name := field.Tag.Get("mapstructure")
		if !field.Anonymous && name != "" && name != "-" && name != "custom" {
			values[name] = v.FieldByIndex(field.Index).Interface()
		}
	}
	for name, custom := range cfg.Linters.Settings.Custom {
		// Plugins can inspect go/build.Default.BuildTags directly.
		values[name] = struct {
			Plugin    config.CustomLinterSettings
			BuildTags []string
		}{custom, cfg.Run.BuildTags}
	}
	return values
}

type resultKey struct {
	subkey string
	mode   cache.HashMode
}

func cacheKeys(linters []*Linter, cfg *config.Config, mode LoadMode, input string) (
	results map[*Linter]resultKey, facts map[*analysis.Analyzer]string, err error,
) {
	keys, err := newAnalyzerCacheKeys(linters, cfg)
	if err != nil {
		return nil, nil, err
	}

	results = make(map[*Linter]resultKey)
	factOwners := make(map[*analysis.Analyzer][]string)
	for _, l := range linters {
		var roots []string
		complete := true
		for _, a := range l.analyzers {
			key := keys.key(a)
			if key == "" {
				complete = false
			}
			roots = append(roots, key)
		}
		key := ""
		if complete {
			slices.Sort(roots)
			data := fmt.Sprintf("%q/%d/%q", roots, mode, input)
			key = fmt.Sprintf("lint/result/%s/%x", l.Name(), sha256.Sum256([]byte(data)))
		}
		factAnalyzers := reachableFactAnalyzers(l.analyzers)
		for _, a := range factAnalyzers {
			factOwners[a] = append(factOwners[a], key)
		}
		scope := cache.HashModeNeedAllDeps
		if l.packageLocal && l.loadMode <= LoadModeSyntax && len(factAnalyzers) == 0 {
			scope = cache.HashModeNeedOnlySelf
		}
		results[l] = resultKey{subkey: key, mode: scope}
	}
	facts = make(map[*analysis.Analyzer]string)
	for a, ids := range factOwners {
		if slices.Contains(ids, "") {
			continue
		}
		slices.Sort(ids)
		facts[a] = fmt.Sprintf("%s/facts/%x", a.Name, sha256.Sum256([]byte(fmt.Sprintf("%q", ids))))
	}
	return results, facts, nil
}

func reachableFactAnalyzers(roots []*analysis.Analyzer) []*analysis.Analyzer {
	var facts []*analysis.Analyzer
	seen := make(map[*analysis.Analyzer]bool)
	var visit func(*analysis.Analyzer)
	visit = func(a *analysis.Analyzer) {
		if seen[a] {
			return
		}
		seen[a] = true
		if len(a.FactTypes) != 0 {
			facts = append(facts, a)
		}
		for _, req := range a.Requires {
			visit(req)
		}
	}
	for _, a := range roots {
		visit(a)
	}
	return facts
}

// A prerequisite can also be a configured root. Both its consumers and its
// persisted facts must then include that root's effective configuration.
type analyzerCacheKeys struct {
	owners   map[*analysis.Analyzer][]string
	computed map[*analysis.Analyzer]string
}

func newAnalyzerCacheKeys(linters []*Linter, cfg *config.Config) (*analyzerCacheKeys, error) {
	values := linterSettings(cfg)
	keys := &analyzerCacheKeys{
		owners:   make(map[*analysis.Analyzer][]string),
		computed: make(map[*analysis.Analyzer]string),
	}
	for _, l := range linters {
		data, err := yaml.Marshal(values[l.Name()])
		if err != nil {
			return nil, fmt.Errorf("encoding %s settings: %w", l.Name(), err)
		}
		key := fmt.Sprintf("%s/%x", l.Name(), sha256.Sum256(data))
		if l.cacheInputs != nil {
			extra, complete := l.cacheInputs()
			if complete {
				key += "/" + extra
			} else {
				key = ""
			}
		}
		for _, a := range l.analyzers {
			keys.owners[a] = append(keys.owners[a], key)
		}
	}
	return keys, nil
}

func (k *analyzerCacheKeys) key(a *analysis.Analyzer) string {
	if key, ok := k.computed[a]; ok {
		return key
	}
	if slices.Contains(k.owners[a], "") {
		k.computed[a] = ""
		return ""
	}
	var flags, requires []string
	a.Flags.VisitAll(func(f *flag.Flag) {
		flags = append(flags, fmt.Sprintf("%q=%q", f.Name, f.Value.String()))
	})
	for _, req := range a.Requires {
		prereq := k.key(req)
		if prereq == "" {
			k.computed[a] = ""
			return ""
		}
		requires = append(requires, prereq)
	}
	// Keep the order of owners: the last one supplies the diagnostic name.
	data := fmt.Sprintf("%q/%q/%q/%q", a.Name, k.owners[a], flags, requires)
	key := fmt.Sprintf("%s/%x", a.Name, sha256.Sum256([]byte(data)))
	k.computed[a] = key
	return key
}
