//go:build realsteam

package steamcmd_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/steamcmd"
)

// TestRealAppInfo consulta o buildid do servidor DayZ com o SteamCMD real e login anonimo.
// Nao baixa nada alem da atualizacao do proprio SteamCMD.
//
//	$env:ORD_REAL_STEAMCMD = "C:\caminho\steamcmd.exe"
//	go test -tags realsteam -run TestRealAppInfo -v ./internal/steamcmd/
func TestRealAppInfo(t *testing.T) {
	path := os.Getenv("ORD_REAL_STEAMCMD")
	if path == "" {
		t.Skip("defina ORD_REAL_STEAMCMD")
	}
	r := &steamcmd.Runner{Path: path, Retries: 1, Backoff: 10 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	lines := 0
	res, err := r.Run(ctx, steamcmd.AppInfoArgs("223350"), func(l steamcmd.Line) { lines++ })
	require.NoError(t, err)
	t.Logf("tentativas=%d linhas=%d", res.Attempts, lines)
	for _, branch := range []string{"public", "experimental"} {
		b, err := steamcmd.BuildIDFromAppInfo(res.Output, "223350", branch)
		if err != nil {
			t.Logf("branch %s: %v", branch, err)
			continue
		}
		t.Logf("buildid %s = %s", branch, b)
	}
	b, err := steamcmd.BuildIDFromAppInfo(res.Output, "223350", "public")
	require.NoError(t, err, "saida (inicio): %s", head(res.Output, 1500))
	require.NotEmpty(t, b)
}

func head(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return strings.TrimSpace(s)
}
