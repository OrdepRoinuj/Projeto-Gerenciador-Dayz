// Package store abre o ord.db (SQLite em modo WAL) e aplica as migracoes.
//
// Regras da spec (§2.4, §8.1):
//   - driver modernc.org/sqlite (Go puro, sem cgo);
//   - dois *sql.DB: escrita com uma unica conexao e BEGIN IMMEDIATE, leitura com pool;
//   - pragmas SEMPRE na DSN, porque db.Exec("PRAGMA ...") so afeta uma conexao do pool.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite" // registra o driver "sqlite"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// pragmas comuns aplicados em toda conexao nova dos dois pools.
var commonPragmas = []string{
	"foreign_keys(1)",
	"busy_timeout(5000)",
	"journal_mode(WAL)",
}

const readPoolConns = 4

// writerPragmas garante fsync real em cada commit do pool de escrita (C6: diarios content_batches,
// wipes, tupla PID e cadeia de auditoria) e limita o crescimento do arquivo -wal em 64 MiB.
var writerPragmas = []string{
	"synchronous(FULL)",
	"journal_size_limit(67108864)",
}

// readerPragmas mantem o pool de leitura somente leitura e com cache enxuto (~1 MiB por conexao).
var readerPragmas = []string{
	"synchronous(NORMAL)",
	"query_only(1)",
	"cache_size(-1024)",
}

// Store agrupa os dois pools e as queries geradas pelo sqlc.
type Store struct {
	// Write tem uma unica conexao e abre transacoes com BEGIN IMMEDIATE.
	Write *sql.DB
	// Read e um pool para consultas concorrentes.
	Read *sql.DB

	// W executa as queries do sqlc no pool de escrita; R no pool de leitura.
	W *dbq.Queries
	R *dbq.Queries

	locks InstanceLocks
}

// InstanceLocks devolve o coordenador de travas por instancia compartilhado entre settings e content.
func (s *Store) InstanceLocks() *InstanceLocks {
	return &s.locks
}

// DSN monta a string de conexao do modernc.org/sqlite com os pragmas da spec.
// Com writer=true aplica synchronous(FULL) e _txlock=immediate, evitando SQLITE_BUSY imediato
// e garantindo fsync em cada commit; com writer=false mantem leitura otimizada em modo query_only.
func DSN(path string, writer bool) string {
	q := url.Values{}
	for _, p := range commonPragmas {
		q.Add("_pragma", p)
	}
	if writer {
		for _, p := range writerPragmas {
			q.Add("_pragma", p)
		}
		q.Set("_txlock", "immediate")
	} else {
		for _, p := range readerPragmas {
			q.Add("_pragma", p)
		}
	}
	// URI do SQLite: "%", "#" e "?" no caminho precisam de escape, senao "#" vira fragmento e
	// corta o caminho (ex.: C:\Servidores\DayZ #1\ord.db abriria outro arquivo).
	esc := strings.NewReplacer("%", "%25", "#", "%23", "?", "%3F").Replace(filepath.ToSlash(path))
	return "file:" + esc + "?" + q.Encode()
}

// Open abre (criando se preciso) o banco em path e confere a conexao.
// Nao aplica migracoes: isso e feito explicitamente por Migrate (ordd migrate up).
func Open(ctx context.Context, path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("store: caminho do banco vazio")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, fmt.Errorf("store: criando pasta do banco: %w", err)
	}

	w, err := sql.Open("sqlite", DSN(path, true))
	if err != nil {
		return nil, fmt.Errorf("store: abrindo pool de escrita: %w", err)
	}
	w.SetMaxOpenConns(1)
	w.SetMaxIdleConns(1)
	w.SetConnMaxIdleTime(0)
	w.SetConnMaxLifetime(0)

	r, err := sql.Open("sqlite", DSN(path, false))
	if err != nil {
		_ = w.Close()
		return nil, fmt.Errorf("store: abrindo pool de leitura: %w", err)
	}
	r.SetMaxOpenConns(readPoolConns)
	r.SetMaxIdleConns(readPoolConns)
	r.SetConnMaxIdleTime(5 * time.Minute)

	s := &Store{Write: w, Read: r, W: dbq.New(w), R: dbq.New(r)}
	// A escrita precisa ser verificada primeiro: e ela que cria o arquivo e liga o WAL.
	if err := w.PingContext(ctx); err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("store: conectando (escrita): %w", err)
	}
	if err := r.PingContext(ctx); err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("store: conectando (leitura): %w", err)
	}
	return s, nil
}

// CheckpointTruncate executa PRAGMA wal_checkpoint(TRUNCATE) no pool de escrita para
// incorporar paginas do WAL e truncar o arquivo -wal.
func (s *Store) CheckpointTruncate(ctx context.Context) error {
	if s == nil || s.Write == nil {
		return errors.New("store: pool de escrita indisponivel")
	}
	var busy, logPages, checkpointed int
	if err := s.Write.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE);").Scan(&busy, &logPages, &checkpointed); err != nil {
		return fmt.Errorf("store: wal_checkpoint(TRUNCATE): %w", err)
	}
	return nil
}

// Close executa PRAGMA optimize (best-effort) no pool de escrita e fecha os dois pools.
func (s *Store) Close() error {
	var werr, rerr error
	if s.Write != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_, _ = s.Write.ExecContext(ctx, "PRAGMA optimize;")
		cancel()
		werr = s.Write.Close()
	}
	if s.Read != nil {
		rerr = s.Read.Close()
	}
	return errors.Join(werr, rerr)
}

// RevokeActiveRefreshTokens revoga todos os refresh tokens ainda ativos (revoked_at IS NULL)
// em ord.db e devolve quantas sessoes foram invalidadas.
func (s *Store) RevokeActiveRefreshTokens(ctx context.Context, at time.Time) (int64, error) {
	if at.IsZero() {
		at = time.Now()
	}
	ms := at.UnixMilli()
	n, err := s.W.RevokeAllRefreshTokens(ctx, &ms)
	if err != nil {
		return 0, fmt.Errorf("store: revogando refresh tokens ativos: %w", err)
	}
	return n, nil
}

// InTx executa fn numa transacao do pool de escrita (BEGIN IMMEDIATE).
// Faz rollback se fn retornar erro ou entrar em panico.
func (s *Store) InTx(ctx context.Context, fn func(q *dbq.Queries) error) (err error) {
	tx, err := s.Write.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: iniciando transacao: %w", err)
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	if err = fn(s.W.WithTx(tx)); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: commit: %w", err)
	}
	return nil
}

// MigrationResult resume uma migracao aplicada.
type MigrationResult struct {
	Version  int64
	Source   string
	Duration time.Duration
}

func (s *Store) provider() (*goose.Provider, error) {
	sub, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		return nil, fmt.Errorf("store: lendo migracoes embarcadas: %w", err)
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, s.Write, sub)
	if err != nil {
		return nil, fmt.Errorf("store: criando provider do goose: %w", err)
	}
	return p, nil
}

// Migrate aplica todas as migracoes pendentes e devolve as que rodaram.
func (s *Store) Migrate(ctx context.Context) ([]MigrationResult, error) {
	p, err := s.provider()
	if err != nil {
		return nil, err
	}
	res, err := p.Up(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: aplicando migracoes: %w", err)
	}
	out := make([]MigrationResult, 0, len(res))
	for _, r := range res {
		out = append(out, MigrationResult{Version: r.Source.Version, Source: filepath.Base(r.Source.Path), Duration: r.Duration})
	}
	return out, nil
}

// MigrationStatus descreve uma migracao conhecida e se ja foi aplicada.
type MigrationStatus struct {
	Version   int64
	Source    string
	Applied   bool
	AppliedAt time.Time
}

// Status lista as migracoes embarcadas e o estado de cada uma.
func (s *Store) Status(ctx context.Context) ([]MigrationStatus, error) {
	p, err := s.provider()
	if err != nil {
		return nil, err
	}
	st, err := p.Status(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: lendo estado das migracoes: %w", err)
	}
	out := make([]MigrationStatus, 0, len(st))
	for _, m := range st {
		out = append(out, MigrationStatus{
			Version:   m.Source.Version,
			Source:    filepath.Base(m.Source.Path),
			Applied:   m.State == goose.StateApplied,
			AppliedAt: m.AppliedAt,
		})
	}
	return out, nil
}
