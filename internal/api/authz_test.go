package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
)

func TestStepUpRejectsOwnerAPIKey(t *testing.T) {
	s := &Server{}
	req := httptest.NewRequest(http.MethodPost, "http://ordd/v1/service/restart", nil)
	req.Header.Set(OTPHeader, "123456")

	p := auth.Principal{
		Kind:    auth.KindAPIKey,
		ID:      "key_owner_test",
		Name:    "ci-owner",
		Global:  auth.RoleOwner,
		HasTOTP: true,
	}
	err := s.stepUp(req, p)
	require.Error(t, err)
	assert.Equal(t, cli.ExitAuth, cli.Code(err))
	assert.Contains(t, err.Error(), "API key")
}
