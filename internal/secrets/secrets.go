// Package secrets cifra os campos *_enc do banco com AES-256-GCM (spec §3.6, §8).
// Formato: base64(nonce || ciphertext || tag).
//
// Fontes da chave mestra nesta fatia: ORD_MASTER_KEY_FILE e ORD_MASTER_KEY (so em development).
// DPAPI (config/master.key.dpapi) e "ordd secrets init" entram numa fatia seguinte.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
)

// KeySize e o tamanho da chave mestra.
const KeySize = 32

var (
	// ErrNoKey indica que nenhuma fonte de chave mestra esta configurada (exit 3).
	ErrNoKey = errors.New("secrets: chave mestra ausente")
	// ErrDecrypt indica texto cifrado invalido ou chave errada.
	ErrDecrypt = errors.New("secrets: falha ao decifrar (chave errada ou dado corrompido)")
)

// Box cifra e decifra com a chave mestra. E seguro para uso concorrente.
type Box struct {
	aead cipher.AEAD
}

// NewBox cria um Box a partir de uma chave de 32 bytes.
func NewBox(key []byte) (*Box, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("secrets: chave com %d bytes, esperado %d", len(key), KeySize)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("secrets: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("secrets: %w", err)
	}
	return &Box{aead: aead}, nil
}

// Encrypt cifra plain com um nonce aleatorio.
func (b *Box) Encrypt(plain string) (string, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("secrets: gerando nonce: %w", err)
	}
	out := b.aead.Seal(nonce, nonce, []byte(plain), nil)
	return base64.StdEncoding.EncodeToString(out), nil
}

// Decrypt reverte Encrypt.
func (b *Box) Decrypt(enc string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return "", fmt.Errorf("%w: base64 invalido", ErrDecrypt)
	}
	n := b.aead.NonceSize()
	if len(raw) < n+b.aead.Overhead() {
		return "", fmt.Errorf("%w: dado curto demais", ErrDecrypt)
	}
	plain, err := b.aead.Open(nil, raw[:n], raw[n:], nil)
	if err != nil {
		return "", ErrDecrypt
	}
	return string(plain), nil
}

// LoadKey le a chave mestra sem a DPAPI: primeiro o arquivo, depois a variavel (o config ja recusou
// a variavel em producao). Quem tem a pasta de dados usa Load com Sources.DPAPIFile.
func LoadKey(keyFile, keyHex string) ([]byte, error) {
	k, _, err := Load(Sources{KeyFile: keyFile, KeyHex: keyHex})
	return k, err
}

// readKeyFile le um arquivo com 64 caracteres hex ou 32 bytes brutos.
func readKeyFile(p string) ([]byte, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("secrets: lendo %s: %w", p, err)
	}
	if len(b) == KeySize {
		return b, nil
	}
	return decodeHex(string(b), p)
}

func decodeHex(s, src string) ([]byte, error) {
	s = strings.TrimSpace(s)
	k, err := hex.DecodeString(s)
	if err != nil || len(k) != KeySize {
		return nil, fmt.Errorf("secrets: %s precisa ter %d caracteres hex", src, KeySize*2)
	}
	return k, nil
}

// GenerateKey cria uma chave mestra nova.
func GenerateKey() ([]byte, error) {
	k := make([]byte, KeySize)
	if _, err := rand.Read(k); err != nil {
		return nil, fmt.Errorf("secrets: gerando chave: %w", err)
	}
	return k, nil
}

const alnum = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

// RandomPassword gera uma senha alfanumerica com CSPRNG (spec §5.4: senha RCon de 24 caracteres).
func RandomPassword(n int) (string, error) {
	out := make([]byte, n)
	buf := make([]byte, 1)
	for i := 0; i < n; {
		if _, err := rand.Read(buf); err != nil {
			return "", fmt.Errorf("secrets: gerando senha: %w", err)
		}
		// rejeicao para evitar vies do modulo: 248 = 62*4
		if buf[0] >= 248 {
			continue
		}
		out[i] = alnum[int(buf[0])%len(alnum)]
		i++
	}
	return string(out), nil
}
