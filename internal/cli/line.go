package cli

import "strings"

// TrimLine limpa uma linha lida da entrada padrao: tira a quebra de linha e o BOM UTF-8 que o
// PowerShell 5.1 poe na frente ao canalizar texto para um executavel ("senha" | ordd ...).
// Sem isso a senha seria gravada com o BOM e nunca mais conferiria.
func TrimLine(s string) string {
	return strings.TrimRight(strings.TrimPrefix(s, "\uFEFF"), "\r\n")
}
