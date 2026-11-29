package goanalysis

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/tools/go/analysis"

	"github.com/golangci/golangci-lint/v2/internal/cache"
	"github.com/golangci/golangci-lint/v2/pkg/config"
)

type inputFact struct{}

func (*inputFact) AFact() {}

func TestCacheKeysSharedPrerequisite(t *testing.T) {
	source := &analysis.Analyzer{Name: "source", FactTypes: []analysis.Fact{new(inputFact)}}
	consumer := &analysis.Analyzer{Name: "consumer", Requires: []*analysis.Analyzer{source}}
	input, complete := "first", true
	producer := NewLinterFromAnalyzer(source).WithCacheInputs(func() (string, bool) { return input, complete })
	reader := NewLinterFromAnalyzer(consumer).WithPackageLocalInputs()
	linters := []*Linter{producer, reader}
	safe := exportSafeAnalyzers(linters)
	assert.False(t, safe[consumer])
	assert.False(t, safe[source])
	cfg := config.NewDefault()

	first, facts, err := cacheKeys(linters, cfg, LoadModeSyntax, "")
	require.NoError(t, err)
	assert.Equal(t, cache.HashModeNeedAllDeps, first[reader].mode)
	assert.NotEmpty(t, facts[source])

	input = "changed"
	second, updatedFacts, err := cacheKeys(linters, cfg, LoadModeSyntax, "")
	require.NoError(t, err)
	assert.NotEqual(t, first[reader], second[reader])
	assert.NotEqual(t, facts[source], updatedFacts[source])

	complete = false
	incomplete, noFacts, err := cacheKeys(linters, cfg, LoadModeSyntax, "")
	require.NoError(t, err)
	assert.Empty(t, incomplete[producer].subkey)
	assert.Empty(t, incomplete[reader].subkey)
	assert.NotContains(t, noFacts, source)
}
