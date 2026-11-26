package acl_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/acl"
)

func TestServiceSID(t *testing.T) {
	// vetor conhecido do proprio Windows: NT SERVICE\TrustedInstaller
	assert.Equal(t, "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464", acl.ServiceSID("TrustedInstaller"))
	assert.Equal(t, acl.ServiceSID("trustedinstaller"), acl.ServiceSID("TrustedInstaller"), "o nome vai em maiusculas")
}
