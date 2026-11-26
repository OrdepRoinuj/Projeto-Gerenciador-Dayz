package cli_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
)

func TestTrimLine(t *testing.T) {
	assert.Equal(t, "abc", cli.TrimLine("\xef\xbb\xbfabc\r\n"), "BOM do PowerShell 5.1")
	assert.Equal(t, "abc", cli.TrimLine("abc\n"))
	assert.Equal(t, " a b ", cli.TrimLine(" a b \r\n"), "espacos da senha ficam")
}
