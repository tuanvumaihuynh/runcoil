package configtest

import (
	"bufio"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"github.com/runcoil/runcoil/pkg/configutil"
)

func noEnv(string) (string, bool) { return "", false }

// Defaults returns the configuration with no file, variable or flag set.
func Defaults[C any, P interface {
	*C
	configutil.Registerer
}](t *testing.T) C {
	t.Helper()

	var cfg C
	require.NoError(t, configutil.Load("test", P(&cfg), nil, noEnv))

	return cfg
}

// CheckExamples checks that config.example.yml and .env.example, in the directory of the
// test, hold every key with its default.
func CheckExamples[C any, P interface {
	*C
	configutil.Registerer
}](t *testing.T) {
	t.Helper()

	t.Run("config.example.yml", func(t *testing.T) {
		b, err := os.ReadFile("config.example.yml")
		require.NoError(t, err)

		var doc map[string]any
		require.NoError(t, yaml.Unmarshal(b, &doc))

		var keys []string
		flatKeys("", doc, &keys)
		slices.Sort(keys)

		assert.Equal(t, configutil.FlagNames(P(new(C))), keys)

		var cfg C
		require.NoError(t, configutil.Load("test", P(&cfg), []string{"--config", "config.example.yml"}, noEnv))
		assert.Equal(t, Defaults[C, P](t), cfg)
	})

	t.Run(".env.example", func(t *testing.T) {
		vars := readEnv(t, ".env.example")

		var want []string
		for _, flag := range configutil.FlagNames(P(new(C))) {
			want = append(want, configutil.EnvName(flag))
		}

		names := make([]string, 0, len(vars))
		for name := range vars {
			names = append(names, name)
		}

		assert.ElementsMatch(t, want, names)

		var cfg C
		require.NoError(t, configutil.Load("test", P(&cfg), nil, func(key string) (string, bool) {
			v, ok := vars[key]
			return v, ok
		}))
		assert.Equal(t, Defaults[C, P](t), cfg)
	})
}

func readEnv(t *testing.T, path string) map[string]string {
	t.Helper()

	f, err := os.Open(path)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()

	vars := map[string]string{}
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		name, value, ok := strings.Cut(line, "=")
		require.True(t, ok, line)
		require.NotContains(t, vars, name)
		vars[name] = value
	}
	require.NoError(t, scanner.Err())

	return vars
}

func flatKeys(prefix string, in map[string]any, out *[]string) {
	for k, v := range in {
		key := strings.ReplaceAll(prefix+k, "_", "-")
		if m, ok := v.(map[string]any); ok {
			flatKeys(key+".", m, out)
			continue
		}
		*out = append(*out, key)
	}
}
