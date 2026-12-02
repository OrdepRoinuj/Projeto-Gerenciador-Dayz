// Package audit grava o log de auditoria append-only com cadeia de hash (spec §8.1).
//
// hash = SHA-256(prev_hash || JSON canonico), onde o JSON canonico e o objeto
// {"created_at","actor_type","actor_id","actor_ip","instance_id","action","result","metadata"}
// nessa ordem, com metadata ja serializado (chaves em ordem alfabetica, como o encoding/json faz
// com mapas). A primeira linha usa prev_hash = 64 zeros.
package audit

import (
	"context"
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
	now func() time.Time
}

// New cria o Logger.
func New(st *store.Store) *Logger { return &Logger{st: st, now: time.Now} }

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

// Hash calcula o hash de uma linha a partir do hash anterior.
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
		h, err := Hash(prev, at, e.ActorType, e.ActorID, e.ActorIP, inst, e.Action, e.Result, string(meta))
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

// Verify percorre a cadeia inteira (usado pelo doctor). Devolve o numero de linhas conferidas.
func Verify(ctx context.Context, st *store.Store) (int, error) {
	rows, err := st.R.ListAuditChain(ctx)
	if err != nil {
		return 0, fmt.Errorf("audit: lendo cadeia: %w", err)
	}
	prev := ZeroHash
	for i, r := range rows {
		if r.PrevHash != prev {
			return i, fmt.Errorf("%w na linha id=%d: prev_hash nao confere", ErrBrokenChain, r.ID)
		}
		h, err := Hash(r.PrevHash, r.CreatedAt, r.ActorType, r.ActorID, r.ActorIp, r.InstanceID, r.Action, r.Result, r.MetadataJson)
		if err != nil {
			return i, err
		}
		if h != r.Hash {
			return i, fmt.Errorf("%w na linha id=%d: conteudo alterado", ErrBrokenChain, r.ID)
		}
		prev = r.Hash
	}
	return len(rows), nil
}
