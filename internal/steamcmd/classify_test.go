package steamcmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Linhas reais do console_log.txt do SteamCMD na validacao do W4 (spec 15.6).
func TestClassifyRealLoginLines(t *testing.T) {
	ok := []string{
		"Steam Guard code provided.", // o SteamCMD aceitou o codigo: nao e pedido
		"Logging in using username/password.",
		"Logging in user 'conta' [U:1:0] to Steam Public...",
		"Waiting for client config...",
		"Waiting for user info...",
		"Loading Steam API...",
	}
	for _, l := range ok {
		assert.Nil(t, classify(l), l)
	}
	cases := map[string]string{
		"Please check your email for the message from Steam, and enter the Steam Guard": FailSteamGuard,
		"Steam Guard code:":               FailSteamGuard,
		"Two-factor code:":                FailSteamGuard,
		"ERROR (Account Logon Denied)":    FailSteamGuard,
		"ERROR (Invalid Login Auth Code)": FailSteamGuard,
		"ERROR (Invalid Password)":        FailLogin,
		"ERROR (Rate Limit Exceeded)":     FailLogin,
	}
	for l, code := range cases {
		e := classify(l)
		if assert.NotNil(t, e, l) {
			assert.Equal(t, code, e.Code, l)
		}
	}
}
