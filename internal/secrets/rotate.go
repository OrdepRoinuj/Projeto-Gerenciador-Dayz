package secrets

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
)

// encColumn e uma coluna cifrada com a chave mestra (spec 3.6). config_revisions nunca guarda
// segredos (spec 4.8), entao nao entra aqui e restaurar uma revisao antiga depois da rotacao
// continua funcionando (T-30).
type encColumn struct{ table, key, col string }

var encColumns = []encColumn{
	{"instances", "id", "rcon_password_enc"},
	{"instance_server_cfg", "instance_id", "password_enc"},
	{"instance_server_cfg", "instance_id", "admin_password_enc"},
	{"users", "id", "totp_secret_enc"},
}

type encValue struct {
	c   encColumn
	key string
	enc string
}

func encValues(ctx context.Context, q interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}) ([]encValue, error) {
	var out []encValue
	for _, c := range encColumns {
		// nomes vem da lista fixa acima, nunca de entrada externa
		rows, err := q.QueryContext(ctx, "SELECT "+c.key+", "+c.col+" FROM "+c.table+" WHERE "+c.col+" IS NOT NULL AND "+c.col+" <> ''")
		if err != nil {
			return nil, fmt.Errorf("secrets: lendo %s.%s: %w", c.table, c.col, err)
		}
		for rows.Next() {
			v := encValue{c: c}
			if err := rows.Scan(&v.key, &v.enc); err != nil {
				_ = rows.Close()
				return nil, err
			}
			out = append(out, v)
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// CountEncrypted conta os segredos cifrados no banco.
func CountEncrypted(ctx context.Context, db *sql.DB) (int, error) {
	v, err := encValues(ctx, db)
	return len(v), err
}

// Opens informa se a chave abre todos os segredos do banco (n = quantos ha).
func Opens(ctx context.Context, db *sql.DB, key []byte) (ok bool, n int, err error) {
	box, err := NewBox(key)
	if err != nil {
		return false, 0, err
	}
	vals, err := encValues(ctx, db)
	if err != nil {
		return false, 0, err
	}
	for _, v := range vals {
		if _, err := box.Decrypt(v.enc); err != nil {
			return false, len(vals), nil
		}
	}
	return true, len(vals), nil
}

// Reencrypt recifra todas as colunas *_enc com a chave nova numa unica transacao. Qualquer valor
// que nao abra com a chave atual cancela tudo.
func Reencrypt(ctx context.Context, db *sql.DB, oldKey, newKey []byte) (int, error) {
	oldBox, err := NewBox(oldKey)
	if err != nil {
		return 0, err
	}
	newBox, err := NewBox(newKey)
	if err != nil {
		return 0, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("secrets: iniciando transacao: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	vals, err := encValues(ctx, tx)
	if err != nil {
		return 0, err
	}
	for _, v := range vals {
		plain, err := oldBox.Decrypt(v.enc)
		if err != nil {
			return 0, fmt.Errorf("secrets: %s.%s de %q nao abre com a chave atual; nada foi alterado: %w", v.c.table, v.c.col, v.key, err)
		}
		enc, err := newBox.Encrypt(plain)
		if err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE "+v.c.table+" SET "+v.c.col+" = ? WHERE "+v.c.key+" = ?", enc, v.key); err != nil { //nolint:gosec // identificadores fixos
			return 0, fmt.Errorf("secrets: gravando %s.%s: %w", v.c.table, v.c.col, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("secrets: confirmando a recifragem: %w", err)
	}
	return len(vals), nil
}

// Rotate troca a chave mestra (spec 3.6, T-30) sem janela de perda:
//  1. grava a chave nova ao lado da fonte (<fonte>.new, ja com a ACL restrita);
//  2. recifra o banco numa transacao;
//  3. troca o arquivo da fonte pelo .new.
//
// Se o processo cair entre 2 e 3, Load recusa abrir (ErrRotationPending) e ResumeRotation decide
// pela chave que abre o banco. O daemon precisa estar parado: ele guarda a chave antiga na memoria.
func Rotate(ctx context.Context, db *sql.DB, src Source, oldKey []byte) (int, error) {
	if src.Kind != SourceDPAPI && src.Kind != SourceFile {
		return 0, fmt.Errorf("secrets: a chave vem de %q; so DPAPI ou arquivo podem ser rotacionados (migre com 'ordd secrets init')", src.Kind)
	}
	newKey, err := GenerateKey()
	if err != nil {
		return 0, err
	}
	pending := Source{Kind: src.Kind, Path: src.Path + PendingSuffix}
	if err := WriteKey(pending, newKey); err != nil {
		return 0, err
	}
	n, err := Reencrypt(ctx, db, oldKey, newKey)
	if err != nil {
		_ = os.Remove(pending.Path)
		return 0, err
	}
	if err := os.Rename(pending.Path, src.Path); err != nil {
		return n, fmt.Errorf("secrets: banco ja recifrado, mas a troca do arquivo falhou (rode 'ordd secrets rotate-master-key --resume'): %w", err)
	}
	return n, nil
}

// readSource le a chave de um arquivo de fonte (DPAPI ou hex).
func readSource(src Source) ([]byte, error) {
	if src.Kind == SourceDPAPI {
		return ReadDPAPIKey(src.Path)
	}
	return readKeyFile(src.Path)
}

// ResumeRotation conclui ou desfaz uma rotacao interrompida, conforme a chave que abre o banco.
func ResumeRotation(ctx context.Context, db *sql.DB, src Source) (string, error) {
	pending := Source{Kind: src.Kind, Path: src.Path + PendingSuffix}
	if !exists(pending.Path) {
		return "", errors.New("secrets: nao ha rotacao interrompida")
	}
	newKey, err := readSource(pending)
	if err != nil {
		return "", err
	}
	if ok, n, err := Opens(ctx, db, newKey); err != nil {
		return "", err
	} else if ok && n > 0 {
		if err := os.Rename(pending.Path, src.Path); err != nil {
			return "", err
		}
		return "concluida: o banco ja estava com a chave nova", nil
	}
	oldKey, err := readSource(src)
	if err != nil {
		return "", err
	}
	if ok, _, err := Opens(ctx, db, oldKey); err != nil {
		return "", err
	} else if !ok {
		return "", errors.New("secrets: nem a chave atual nem a nova abrem o banco; nada foi alterado")
	}
	if err := os.Remove(pending.Path); err != nil {
		return "", err
	}
	return "desfeita: o banco continua com a chave atual", nil
}
