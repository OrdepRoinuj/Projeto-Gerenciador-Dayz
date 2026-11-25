package cli_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
)

func TestCode(t *testing.T) {
	assert.Equal(t, cli.ExitOK, cli.Code(nil))
	assert.Equal(t, cli.ExitError, cli.Code(errors.New("x")))
	assert.Equal(t, cli.ExitConfig, cli.Code(cli.Codef(cli.ExitConfig, "chave ausente")))

	wrapped := fmt.Errorf("contexto: %w", cli.WithCode(cli.ExitConflict, errors.New("porta ocupada")))
	assert.Equal(t, cli.ExitConflict, cli.Code(wrapped))
	assert.NoError(t, cli.WithCode(cli.ExitUsage, nil))
}
