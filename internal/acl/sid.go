package acl

import (
	"crypto/sha1" //nolint:gosec // o Windows deriva o SID de servico com SHA-1; nao e uso criptografico nosso
	"encoding/binary"
	"strconv"
	"strings"
	"unicode/utf16"
)

// ServiceSID devolve o SID da conta virtual "NT SERVICE\<nome>": S-1-5-80 seguido dos 5 inteiros
// de 32 bits (little-endian) do SHA-1 do nome em maiusculas, em UTF-16LE. E deterministico, entao
// da para usar o SID antes de o servico existir (ex.: ACL do arquivo da chave em "secrets init").
func ServiceSID(name string) string {
	u := utf16.Encode([]rune(strings.ToUpper(name)))
	b := make([]byte, 2*len(u))
	for i, c := range u {
		binary.LittleEndian.PutUint16(b[2*i:], c)
	}
	sum := sha1.Sum(b) //nolint:gosec // ver o import
	parts := []string{"S-1-5-80"}
	for i := 0; i < len(sum); i += 4 {
		parts = append(parts, strconv.FormatUint(uint64(binary.LittleEndian.Uint32(sum[i:])), 10))
	}
	return strings.Join(parts, "-")
}
