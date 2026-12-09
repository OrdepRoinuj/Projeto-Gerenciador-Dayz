// Package audit grava o log de auditoria append-only com cadeia de hash (spec §8.1).
//
// Registros novos assinados com subchave derivada da chave mestra (HKDF-SHA256) usam:
//
//	hash = "hmac-sha256:" || hex(HMAC-SHA256(key, prev_hash || JSON canonico))
//
// Registros historicos legados (sem prefixo) usam SHA-256(prev_hash || JSON canonico), onde o
// JSON canonico e o objeto {"created_at","actor_type","actor_id","actor_ip","instance_id",
// "action","result","metadata"} nessa ordem. A primeira linha usa prev_hash = 64 zeros.
package audit

import (
	"bytes"
	"context"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

const (
	// HMACPrefix identifica registros de audit_logs assinados com HMAC-SHA256.
	HMACPrefix = "hmac-sha256:"
	hkdfInfo   = "toxicloopz-audit-chain-hmac-v1"
)

// ZeroHash e o prev_hash da primeira linha.
var ZeroHash = strings.Repeat("0", 64)

// Tipos de ator.
const (
	ActorUser     = "user"
	ActorAPIKey   = "api_key"
	ActorLocalCLI = "local_cli"
	ActorSystem   = "system"
)

// Resultados.
const (
	ResultSuccess = "success"
	ResultFailure = "failure"
	ResultDenied  = "denied"
)

// Entry e um evento a registrar.
type Entry struct {
	ActorType  string
	ActorID    string
	ActorIP    string // "local" para pipe/socket
	InstanceID string // vazio = evento global
	Action     string // ex.: "instance.start"
	Result     string
	Metadata   map[string]any // NUNCA segredos; chaves suspeitas sao removidas
}

// sensitive sao trechos de chave que nunca entram em metadata_json.
var sensitive = []string{"password", "passwd", "secret", "token", "key", "otp", "guard", "cookie", "authorization", "jwt", "bearer"}

// Logger grava eventos. E seguro para uso concorrente (a escrita passa pelo pool de conexao unica).
type Logger struct {
	st  *store.Store
	key []byte // subchave HMAC derivada da chave mestra (vazia = SHA-256 legado)
	now func() time.Time
}

// DeriveKey deriva uma subchave dedicada de 32 bytes para assinatura HMAC da cadeia de auditoria
// a partir da chave mestra usando HKDF-SHA256.
func DeriveKey(masterKey []byte) ([]byte, error) {
	if len(masterKey) == 0 {
		return nil, errors.New("audit: chave mestra vazia")
	}
	k, err := hkdf.Key(sha256.New, masterKey, nil, hkdfInfo, 32)
	if err != nil {
		return nil, fmt.Errorf("audit: derivando subchave HMAC: %w", err)
	}
	return k, nil
}

// New cria o Logger sem chave HMAC (modo SHA-256 legado, usado em testes sem master_key).
func New(st *store.Store) *Logger { return &Logger{st: st, now: time.Now} }

// NewWithKey cria o Logger assinando novos registros com HMAC-SHA256 usando hmacKey
// (derivada via DeriveKey). Se hmacKey for vazia, opera no modo SHA-256 legado.
func NewWithKey(st *store.Store, hmacKey []byte) *Logger {
	return &Logger{st: st, key: bytes.Clone(hmacKey), now: time.Now}
}

// NewFromMasterKey deriva a subchave HMAC via HKDF-SHA256 a partir de masterKey e cria o Logger.
func NewFromMasterKey(st *store.Store, masterKey []byte) (*Logger, error) {
	k, err := DeriveKey(masterKey)
	if err != nil {
		return nil, err
	}
	return NewWithKey(st, k), nil
}

// Verify percorre e valida a cadeia inteira usando a subchave configurada no Logger.
func (l *Logger) Verify(ctx context.Context) (int, error) {
	if len(l.key) > 0 {
		return Verify(ctx, l.st, l.key)
	}
	return Verify(ctx, l.st)
}

type canonical struct {
	CreatedAt  int64           `json:"created_at"`
	ActorType  string          `json:"actor_type"`
	ActorID    string          `json:"actor_id"`
	ActorIP    string          `json:"actor_ip"`
	InstanceID *string         `json:"instance_id"`
	Action     string          `json:"action"`
	Result     string          `json:"result"`
	Metadata   json.RawMessage `json:"metadata"`
}

// Hash calcula o hash SHA-256 legado de uma linha a partir do hash anterior.
func Hash(prev string, createdAt int64, actorType, actorID, actorIP string, instanceID *string, action, result, metadata string) (string, error) {
	b, err := json.Marshal(canonical{createdAt, actorType, actorID, actorIP, instanceID, action, result, json.RawMessage(metadata)})
	if err != nil {
		return "", fmt.Errorf("audit: serializando: %w", err)
	}
	h := sha256.New()
	h.Write([]byte(prev))
	h.Write(b)
	return hex.EncodeToString(h.Sum(nil)), nil
}

// HashHMAC calcula a assinatura HMAC-SHA256 prefixada ("hmac-sha256:<hex>") de uma linha.
func HashHMAC(key []byte, prev string, createdAt int64, actorType, actorID, actorIP string, instanceID *string, action, result, metadata string) (string, error) {
	if len(key) == 0 {
		return "", errors.New("audit: chave HMAC ausente")
	}
	b, err := json.Marshal(canonical{createdAt, actorType, actorID, actorIP, instanceID, action, result, json.RawMessage(metadata)})
	if err != nil {
		return "", fmt.Errorf("audit: serializando: %w", err)
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(prev))
	mac.Write(b)
	return HMACPrefix + hex.EncodeToString(mac.Sum(nil)), nil
}

func scrub(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		lk := strings.ToLower(k)
		drop := false
		for _, s := range sensitive {
			if strings.Contains(lk, s) {
				drop = true
				break
			}
		}
		if !drop {
			out[k] = v
		}
	}
	return out
}

// Record grava o evento numa transacao, encadeado ao ultimo hash.
func (l *Logger) Record(ctx context.Context, e Entry) error {
	if e.ActorType == "" || e.ActorID == "" || e.Action == "" || e.Result == "" {
		return errors.New("audit: ator, acao e resultado sao obrigatorios")
	}
	if e.ActorIP == "" {
		e.ActorIP = "local"
	}
	meta, err := json.Marshal(scrub(e.Metadata))
	if err != nil {
		return fmt.Errorf("audit: metadata: %w", err)
	}
	var inst *string
	if e.InstanceID != "" {
		inst = &e.InstanceID
	}
	return l.st.InTx(ctx, func(q *dbq.Queries) error {
		prev, err := q.LastAuditHash(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			prev = ZeroHash
		} else if err != nil {
			return fmt.Errorf("audit: ultimo hash: %w", err)
		}
		at := l.now().UnixMilli()
		var h string
		if len(l.key) > 0 {
			h, err = HashHMAC(l.key, prev, at, e.ActorType, e.ActorID, e.ActorIP, inst, e.Action, e.Result, string(meta))
		} else {
			h, err = Hash(prev, at, e.ActorType, e.ActorID, e.ActorIP, inst, e.Action, e.Result, string(meta))
		}
		if err != nil {
			return err
		}
		_, err = q.InsertAudit(ctx, dbq.InsertAuditParams{
			CreatedAt: at, ActorType: e.ActorType, ActorID: e.ActorID, ActorIp: e.ActorIP, InstanceID: inst,
			Action: e.Action, Result: e.Result, MetadataJson: string(meta), PrevHash: prev, Hash: h,
		})
		if err != nil {
			return fmt.Errorf("audit: gravando: %w", err)
		}
		return nil
	})
}

// ErrBrokenChain indica adulteracao ou corrupcao do log.
var ErrBrokenChain = errors.New("audit: cadeia de hash quebrada")

// Verify percorre a cadeia inteira (usado pelo doctor e pela API). Devolve o numero de linhas conferidas.
// Validacao hibrida:
//   - registros com prefixo "hmac-sha256:" exigem assinatura HMAC-SHA256 valida com hmacKey;
//   - registros historicos sem prefixo continuam validados pelo encadeamento SHA-256 legado;
//   - apos o primeiro registro HMAC, rebaixamento para SHA-256 legado e rejeitado.
func Verify(ctx context.Context, st *store.Store, hmacKey ...[]byte) (int, error) {
	var key []byte
	if len(hmacKey) > 0 && len(hmacKey[0]) > 0 {
		key = hmacKey[0]
	}
	rows, err := st.R.ListAuditChain(ctx)
	if err != nil {
		return 0, fmt.Errorf("audit: lendo cadeia: %w", err)
	}
	prev := ZeroHash
	seenHMAC := false
	for i, r := range rows {
		if r.PrevHash != prev {
			return i, fmt.Errorf("%w na linha id=%d: prev_hash nao confere", ErrBrokenChain, r.ID)
		}
		if strings.HasPrefix(r.Hash, HMACPrefix) {
			if len(key) == 0 {
				return i, fmt.Errorf("%w na linha id=%d: registro HMAC requer chave de auditoria", ErrBrokenChain, r.ID)
			}
			want, err := HashHMAC(key, r.PrevHash, r.CreatedAt, r.ActorType, r.ActorID, r.ActorIp, r.InstanceID, r.Action, r.Result, r.MetadataJson)
			if err != nil {
				return i, err
			}
			if !hmac.Equal([]byte(want), []byte(r.Hash)) {
				return i, fmt.Errorf("%w na linha id=%d: assinatura HMAC invalida", ErrBrokenChain, r.ID)
			}
			seenHMAC = true
		} else {
			if seenHMAC {
				return i, fmt.Errorf("%w na linha id=%d: rebaixamento de HMAC para SHA-256 legado", ErrBrokenChain, r.ID)
			}
			want, err := Hash(r.PrevHash, r.CreatedAt, r.ActorType, r.ActorID, r.ActorIp, r.InstanceID, r.Action, r.Result, r.MetadataJson)
			if err != nil {
				return i, err
			}
			if want != r.Hash {
				return i, fmt.Errorf("%w na linha id=%d: conteudo alterado", ErrBrokenChain, r.ID)
			}
		}
		prev = r.Hash
	}
	return len(rows), nil
}
