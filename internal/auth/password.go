// Package auth implementa a identidade da API remota [F2] (spec §3.4, §3.5): senhas Argon2id,
// JWT de acesso, refresh token rotativo com deteccao de reuso, TOTP com protecao contra replay,
// API keys com escopo e os papeis do RBAC.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
)

// Parametros Argon2id: perfil minimo da OWASP (19 MiB, t=2, p=1). Mantem o pico de memoria de um
// login abaixo da meta de < 40 MB do daemon (spec §2.2).
const (
	argonMemory        = 19 * 1024
	argonTime          = 2
	argonThreads       = 1
	argonKeyLen        = 32
	argonSaltLen       = 16
	argonMaxConcurrent = 2
)

// ErrAuthBusy indica que o semaforo do Argon2id esta saturado (traduzido para HTTP 429).
var ErrAuthBusy = errors.New("auth: muitas autenticacoes simultaneas; tente novamente em instantes")

var argonSem = make(chan struct{}, argonMaxConcurrent)

// MinPasswordLen e o tamanho minimo de senha de usuario.
const MinPasswordLen = 12

var b64 = base64.RawStdEncoding

// HashPassword devolve a string PHC do Argon2id.
func HashPassword(password string) (string, error) {
	if len(password) < MinPasswordLen {
		return "", fmt.Errorf("auth: a senha precisa ter pelo menos %d caracteres", MinPasswordLen)
	}
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemory, argonTime, argonThreads,
		b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// VerifyPassword confere a senha contra a string PHC (comparacao em tempo constante), respeitando
// o semaforo de concorrencia do Argon2id.
func VerifyPassword(phc, password string) (bool, error) {
	return VerifyPasswordContext(context.Background(), phc, password)
}

// VerifyPasswordContext confere a senha contra a string PHC sob semaforo de 2 slots do Argon2id,
// rejeitando imediatamente com ErrAuthBusy (HTTP 429) quando saturado para evitar pico de memoria.
func VerifyPasswordContext(ctx context.Context, phc, password string) (bool, error) {
	parts := strings.Split(phc, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, errors.New("auth: hash de senha em formato desconhecido")
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false, errors.New("auth: versao do argon2 incompativel")
	}
	var mem, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &mem, &t, &p); err != nil {
		return false, errors.New("auth: parametros do argon2 invalidos")
	}
	salt, err := b64.DecodeString(parts[4])
	if err != nil {
		return false, err
	}
	want, err := b64.DecodeString(parts[5])
	if err != nil {
		return false, err
	}
	select {
	case argonSem <- struct{}{}:
	default:
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, cli.WithCode(cli.ExitAuth, ErrAuthBusy)
	}
	defer func() { <-argonSem }()

	got := argon2.IDKey([]byte(password), salt, t, mem, p, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// dummyHash e usado quando o usuario nao existe, para o login levar o mesmo tempo.
var dummyHash = func() string {
	h, _ := HashPassword("usuario-inexistente-000")
	return h
}()
