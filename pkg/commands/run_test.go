package commands

import (
	"maps"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/golangci/golangci-lint/v2/pkg/config"
)

func Test_computeConfigSalt_buildTags(t *testing.T) {
	cfg := config.NewDefault()

	saltA, err := computeConfigSalt(cfg)
	require.NoError(t, err)

	cfg.Run.BuildTags = []string{"foo", "bar"}

	saltB, err := computeConfigSalt(cfg)
	require.NoError(t, err)

	assert.Equal(t, saltA, saltB)
}

func Test_computeTargetSalt(t *testing.T) {
	base := map[string]string{"GOOS": "linux", "GOARCH": "amd64", "CGO_ENABLED": "0"}

	salt := func(t *testing.T, env map[string]string) []byte {
		t.Helper()

		for k, v := range env {
			t.Setenv(k, v)
		}

		s, err := computeTargetSalt(t.Context())
		require.NoError(t, err)

		return s
	}

	baseSalt := salt(t, base)

	assert.Equal(t, baseSalt, salt(t, base))

	testCases := []struct {
		key, value string
	}{
		{key: "GOOS", value: "darwin"},
		{key: "GOARCH", value: "arm64"},
		{key: "CGO_ENABLED", value: "1"},
	}

	for _, test := range testCases {
		t.Run(test.key, func(t *testing.T) {
			env := maps.Clone(base)
			env[test.key] = test.value

			assert.NotEqual(t, baseSalt, salt(t, env))
		})
	}
}
