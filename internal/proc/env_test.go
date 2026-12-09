package proc_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/proc"
)

func TestFilteredEnvRemovesORDCaseInsensitiveAndPreservesSystemVars(t *testing.T) {
	in := []string{
		"PATH=C:\\Windows\\System32",
		"SystemRoot=C:\\Windows",
		"TEMP=C:\\Temp",
		"ORD_JWT_SECRET=super-secret-jwt",
		"ORD_DISCORD_WEBHOOK_URL=https://discord.com/api/webhooks/1/2",
		"ORD_CLI_API_KEY=ord_sk_123",
		"ORD_MASTER_KEY=deadbeef",
		"ord_lowercase_secret=xyz",
		"Ord_Mixed_Case=abc",
		"ORDER_ID=preserved",
		"=C:=C:\\Dayz",
	}

	got := proc.FilteredEnv(in)

	assert.Equal(t, []string{
		"PATH=C:\\Windows\\System32",
		"SystemRoot=C:\\Windows",
		"TEMP=C:\\Temp",
		"ORDER_ID=preserved",
		"=C:=C:\\Dayz",
	}, got)
	assert.NotNil(t, proc.FilteredEnv([]string{"ORD_ONLY=1"}), "slice nunca deve ser nil")
}
