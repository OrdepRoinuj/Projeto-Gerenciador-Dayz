package api

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEveryRouteHasPolicy le as rotas /v1 registradas no codigo e exige uma politica para cada
// uma (e nenhuma politica orfa): rota nova sem regra de acesso quebra o teste, nao a seguranca.
func TestEveryRouteHasPolicy(t *testing.T) {
	re := regexp.MustCompile(`mux\.HandleFunc\("([A-Z]+ /v1/[^"]+)"`)
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	seen := map[string]bool{}
	for _, f := range files {
		data, err := os.ReadFile(f)
		require.NoError(t, err)
		for _, m := range re.FindAllStringSubmatch(string(data), -1) {
			seen[m[1]] = true
			_, ok := policies[m[1]]
			assert.True(t, ok, "rota sem politica: %s", m[1])
		}
	}
	require.NotEmpty(t, seen)
	for p := range policies {
		assert.True(t, seen[p], "politica sem rota: %s", p)
	}
}

func TestInstanceFromPath(t *testing.T) {
	assert.Equal(t, "chernarus_1", instanceFromPath("POST /v1/instances/{id}/start", "/v1/instances/chernarus_1/start"))
	assert.Equal(t, "chernarus_1", instanceFromPath("GET /v1/instances/{id}", "/v1/instances/chernarus_1"))
	assert.Empty(t, instanceFromPath("GET /v1/instances", "/v1/instances"))
	assert.Empty(t, instanceFromPath("GET /v1/jobs/{id}", "/v1/jobs/abc"))
}
