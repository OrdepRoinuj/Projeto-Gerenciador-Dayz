package content

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// ErrStaleDraft: alguem gravou o rascunho depois da leitura (exit 6 / HTTP 409).
var ErrStaleDraft = errors.New("content: o rascunho mudou desde a leitura; recarregue")

// Service e o Editor de Conteudo de todas as instancias.
type Service struct {
	Cfg   *config.Config
	Store *store.Store
	Life  Lifecycle // supervisor (publicacao)
	Now   func() time.Time
	// OnEvent recebe acontecimentos para auditoria e alertas (conflito, recuperacao, publicacao no boot).
	OnEvent func(id, action string, meta map[string]any)
	// EnableGameplay grava enableCfgGameplayFile = 1 na publicacao (spec 13.2, Gameplay).
	EnableGameplay func(ctx context.Context, id, by string) error

	modTypesCache  modTypesCache
	catalogFlight  flightGroup[[]Item]
	modFilesFlight flightGroup[[]modTypesFile]

	faultAfterSwap func(i int) error      // testes: simula falha entre as trocas
	faultPatchFile func(rel string) error // testes: simula falha de patch em lote no rascunho
	onModXMLParse  func(rel string)       // testes: chamado apenas em cache miss no streaming XML
	onCatalogBuild func(id string)        // testes: chamado apenas quando buildCatalogBase executa
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) enterMutation(id string) (func(), error) {
	leave, ok := s.Store.InstanceLocks().TryEnterMutation(id)
	if !ok {
		return nil, cli.Codef(cli.ExitConflict, "troca de missao em andamento na instancia %s; tente novamente apos a conclusao", id)
	}
	return leave, nil
}

// MissionDir e a pasta da missao da instancia (spec §4.4).
func MissionDir(inst dbq.Instance) string {
	return filepath.Join(inst.RootPath, "server", "mpmissions", inst.MissionFolder)
}

func sha(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// DraftFile e um arquivo no rascunho.
type DraftFile struct {
	Path      string  `json:"path"`
	BaseSHA   *string `json:"base_sha256"` // nil = arquivo novo
	Size      int64   `json:"size"`        // -1 = remocao
	UpdatedBy string  `json:"updated_by"`
	UpdatedAt int64   `json:"updated_at"`
}

// Status e o estado do rascunho de uma instancia.
type Status struct {
	DraftRev  int64       `json:"draft_rev"`
	Status    string      `json:"status"` // editing, pending_publish, conflict
	UpdatedBy *string     `json:"updated_by"`
	UpdatedAt int64       `json:"updated_at"`
	Files     []DraftFile `json:"files"`
}

func (s *Service) instance(ctx context.Context, id string) (dbq.Instance, error) {
	inst, err := s.Store.R.GetInstance(ctx, id)
	if err != nil {
		return dbq.Instance{}, cli.Codef(cli.ExitUsage, "instancia %s nao existe", id)
	}
	return inst, nil
}

// Status devolve o rascunho (vazio se nunca houve edicao).
func (s *Service) Status(ctx context.Context, id string) (Status, error) {
	if _, err := s.instance(ctx, id); err != nil {
		return Status{}, err
	}
	out := Status{Status: "editing", Files: []DraftFile{}}
	d, err := s.Store.R.GetDraft(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return Status{}, err
	}
	out.DraftRev, out.Status, out.UpdatedBy, out.UpdatedAt = d.DraftRev, d.Status, d.UpdatedBy, d.UpdatedAt
	files, err := s.Store.R.ListDraftFiles(ctx, id)
	if err != nil {
		return Status{}, err
	}
	for _, f := range files {
		out.Files = append(out.Files, DraftFile{Path: f.RelPath, BaseSHA: f.BaseSha256, Size: f.Size, UpdatedBy: f.UpdatedBy, UpdatedAt: f.UpdatedAt})
	}
	return out, nil
}

// File e um arquivo visto pelo editor: o conteudo do rascunho, se houver, senao o do disco.
type File struct {
	Path     string  `json:"path"`
	Content  []byte  `json:"-"`
	Exists   bool    `json:"exists"`      // existe em disco
	DiskSHA  *string `json:"disk_sha256"` // nil = nao existe em disco
	InDraft  bool    `json:"in_draft"`
	Removed  bool    `json:"removed"`     // o rascunho remove o arquivo
	BaseSHA  *string `json:"base_sha256"` // do rascunho; nil = arquivo novo ou fora do rascunho
	Conflict bool    `json:"conflict"`    // o disco mudou depois que a edicao comecou
	DraftRev int64   `json:"draft_rev"`
}

func (s *Service) readDisk(inst dbq.Instance, rel string) ([]byte, bool, error) {
	p, err := Resolve(MissionDir(inst), rel)
	if err != nil {
		return nil, false, err
	}
	fi, err := os.Stat(p)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if fi.IsDir() {
		return nil, false, cli.Codef(cli.ExitUsage, "%s e uma pasta", rel)
	}
	if fi.Size() > int64(s.Cfg.ContentMaxFileMB)<<20 {
		return nil, true, cli.Codef(cli.ExitUsage, "%s tem %d MB; o limite e ORD_CONTENT_MAX_FILE_MB=%d", rel, fi.Size()>>20, s.Cfg.ContentMaxFileMB)
	}
	b, err := os.ReadFile(p) // caminho validado por Resolve (dentro da missao, sem links)
	return b, true, err
}

// Read devolve o arquivo como o editor deve mostra-lo.
func (s *Service) Read(ctx context.Context, id, rel string) (File, error) {
	key, err := CleanRelPath(rel)
	if err != nil {
		return File{}, err
	}
	inst, err := s.instance(ctx, id)
	if err != nil {
		return File{}, err
	}
	disk, exists, err := s.readDisk(inst, rel)
	if err != nil {
		return File{}, err
	}
	f := File{Path: key, Exists: exists, Content: disk}
	if exists {
		h := sha(disk)
		f.DiskSHA = &h
	}
	if d, err := s.Store.R.GetDraft(ctx, id); err == nil {
		f.DraftRev = d.DraftRev
	}
	df, err := s.Store.R.GetDraftFile(ctx, dbq.GetDraftFileParams{InstanceID: id, RelPath: key})
	if err == nil {
		f.InDraft, f.BaseSHA = true, df.BaseSha256
		f.Removed = df.NewContent == nil
		if !f.Removed {
			f.Content = df.NewContent
		}
		f.Conflict = !sameSHA(df.BaseSha256, f.DiskSHA)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return File{}, err
	}
	if !f.Exists && !f.InDraft {
		return File{}, cli.Codef(cli.ExitUsage, "%s nao existe na missao nem no rascunho", rel)
	}
	return f, nil
}

func sameSHA(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// allowedContentExts define a allowlist estrita de extensoes editaveis no rascunho de conteudo (C3).
var allowedContentExts = map[string]bool{
	".xml":  true,
	".json": true,
	".c":    true,
	".txt":  true,
}

func validateEditableContent(rel string, data []byte) error {
	ext := strings.ToLower(path.Ext(rel))
	if !allowedContentExts[ext] {
		return cli.Codef(cli.ExitUsage, "extensao %q nao permitida no editor de conteudo (permitidas: .xml, .json, .c, .txt)", ext)
	}
	if !utf8.Valid(data) {
		return cli.Codef(cli.ExitUsage, "conteudo de %s nao e texto UTF-8 valido", rel)
	}
	return nil
}

// Save grava o conteudo novo de um arquivo no rascunho. expectRev e o draft_rev lido: se outra
// pessoa gravou antes, a gravacao e recusada (409). Conteudo igual ao do disco tira o arquivo do
// rascunho. Devolve o draft_rev novo.
func (s *Service) Save(ctx context.Context, id, rel string, content []byte, expectRev int64, by string) (int64, error) {
	if content == nil {
		content = []byte{}
	}
	if len(content) > s.Cfg.ContentMaxFileMB<<20 {
		return 0, cli.Codef(cli.ExitUsage, "conteudo acima de ORD_CONTENT_MAX_FILE_MB=%d", s.Cfg.ContentMaxFileMB)
	}
	key, err := CleanRelPath(rel)
	if err != nil {
		return 0, err
	}
	if err := validateEditableContent(key, content); err != nil {
		return 0, err
	}
	return s.change(ctx, id, rel, expectRev, by, func(q *dbq.Queries, key string, disk []byte, exists bool) error {
		prev, err := q.GetDraftFile(ctx, dbq.GetDraftFileParams{InstanceID: id, RelPath: key})
		inDraft := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if exists && bytes.Equal(content, disk) && (!inDraft || sameSHA(prev.BaseSha256, ptr(sha(disk)))) {
			_, err := q.DeleteDraftFile(ctx, dbq.DeleteDraftFileParams{InstanceID: id, RelPath: key})
			return err
		}
		var base *string
		var baseContent []byte
		switch {
		case inDraft:
			base, baseContent = prev.BaseSha256, prev.BaseContent // o disco de quando a edicao comecou
		case exists:
			base, baseContent = ptr(sha(disk)), gz(disk)
		}
		if err := q.UpsertDraftFile(ctx, dbq.UpsertDraftFileParams{InstanceID: id, RelPath: key, BaseSha256: base, BaseContent: baseContent,
			NewContent: content, UpdatedBy: by, UpdatedAt: s.now().UnixMilli()}); err != nil {
			return err
		}
		return markGameplay(ctx, q, id, key)
	})
}

// Drop tira um arquivo do rascunho (volta a valer o disco).
func (s *Service) Drop(ctx context.Context, id, rel string, expectRev int64, by string) (int64, error) {
	return s.change(ctx, id, rel, expectRev, by, func(q *dbq.Queries, key string, _ []byte, _ bool) error {
		n, err := q.DeleteDraftFile(ctx, dbq.DeleteDraftFileParams{InstanceID: id, RelPath: key})
		if err == nil && n == 0 {
			return cli.Codef(cli.ExitUsage, "%s nao esta no rascunho", rel)
		}
		return err
	})
}

func ptr(s string) *string { return &s }

// change roda fn numa transacao com a concorrencia otimista do rascunho.
func (s *Service) change(ctx context.Context, id, rel string, expectRev int64, by string,
	fn func(q *dbq.Queries, key string, disk []byte, exists bool) error) (int64, error) {
	leave, err := s.enterMutation(id)
	if err != nil {
		return 0, err
	}
	defer leave()

	key, err := CleanRelPath(rel)
	if err != nil {
		return 0, err
	}
	inst, err := s.instance(ctx, id)
	if err != nil {
		return 0, err
	}
	disk, exists, err := s.readDisk(inst, rel)
	if err != nil {
		return 0, err
	}
	var rev int64
	err = s.Store.InTx(ctx, func(q *dbq.Queries) error {
		now := s.now().UnixMilli()
		if err := q.EnsureDraft(ctx, dbq.EnsureDraftParams{InstanceID: id, UpdatedAt: now}); err != nil {
			return err
		}
		n, err := q.BumpDraft(ctx, dbq.BumpDraftParams{UpdatedBy: &by, UpdatedAt: now, InstanceID: id, DraftRev: expectRev})
		if err != nil {
			return err
		}
		if n == 0 {
			return cli.WithCode(cli.ExitConflict, ErrStaleDraft)
		}
		if err := fn(q, key, disk, exists); err != nil {
			return err
		}
		rev = expectRev + 1
		return nil
	})
	if err != nil {
		return 0, err
	}
	return rev, nil
}

// saveBatch grava varios arquivos no rascunho numa unica transacao SQLite com concorrencia
// otimista: ou todos os arquivos do lote sao gravados juntos, ou nenhum muda no rascunho.
func (s *Service) saveBatch(ctx context.Context, id string, files map[string][]byte, expectRev int64, by string) (int64, []string, error) {
	leave, err := s.enterMutation(id)
	if err != nil {
		return 0, nil, err
	}
	defer leave()

	if len(files) == 0 {
		return expectRev, []string{}, nil
	}
	inst, err := s.instance(ctx, id)
	if err != nil {
		return 0, nil, err
	}
	type prepared struct {
		key     string
		content []byte
		disk    []byte
		exists  bool
	}
	paths := make([]string, 0, len(files))
	for rel := range files {
		paths = append(paths, rel)
	}
	sort.Strings(paths)

	items := make([]prepared, 0, len(paths))
	for _, rel := range paths {
		key, err := CleanRelPath(rel)
		if err != nil {
			return 0, nil, err
		}
		data := files[rel]
		if data == nil {
			data = []byte{}
		}
		if len(data) > s.Cfg.ContentMaxFileMB<<20 {
			return 0, nil, cli.Codef(cli.ExitUsage, "%s acima de ORD_CONTENT_MAX_FILE_MB=%d", key, s.Cfg.ContentMaxFileMB)
		}
		if err := validateEditableContent(key, data); err != nil {
			return 0, nil, err
		}
		disk, exists, err := s.readDisk(inst, rel)
		if err != nil {
			return 0, nil, err
		}
		items = append(items, prepared{key: key, content: data, disk: disk, exists: exists})
	}

	var rev int64
	outPaths := make([]string, 0, len(items))
	err = s.Store.InTx(ctx, func(q *dbq.Queries) error {
		now := s.now().UnixMilli()
		if err := q.EnsureDraft(ctx, dbq.EnsureDraftParams{InstanceID: id, UpdatedAt: now}); err != nil {
			return err
		}
		n, err := q.BumpDraft(ctx, dbq.BumpDraftParams{UpdatedBy: &by, UpdatedAt: now, InstanceID: id, DraftRev: expectRev})
		if err != nil {
			return err
		}
		if n == 0 {
			return cli.WithCode(cli.ExitConflict, ErrStaleDraft)
		}
		for _, it := range items {
			prev, err := q.GetDraftFile(ctx, dbq.GetDraftFileParams{InstanceID: id, RelPath: it.key})
			inDraft := err == nil
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if it.exists && bytes.Equal(it.content, it.disk) && (!inDraft || sameSHA(prev.BaseSha256, ptr(sha(it.disk)))) {
				if _, err := q.DeleteDraftFile(ctx, dbq.DeleteDraftFileParams{InstanceID: id, RelPath: it.key}); err != nil {
					return err
				}
			} else {
				var base *string
				var baseContent []byte
				switch {
				case inDraft:
					base, baseContent = prev.BaseSha256, prev.BaseContent
				case it.exists:
					base, baseContent = ptr(sha(it.disk)), gz(it.disk)
				}
				if err := q.UpsertDraftFile(ctx, dbq.UpsertDraftFileParams{
					InstanceID: id, RelPath: it.key, BaseSha256: base, BaseContent: baseContent,
					NewContent: it.content, UpdatedBy: by, UpdatedAt: now,
				}); err != nil {
					return err
				}
				if err := markGameplay(ctx, q, id, it.key); err != nil {
					return err
				}
			}
			outPaths = append(outPaths, it.key)
		}
		rev = expectRev + 1
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	return rev, outPaths, nil
}

// Discard apaga o rascunho inteiro.
func (s *Service) Discard(ctx context.Context, id string) (int64, error) {
	leave, err := s.enterMutation(id)
	if err != nil {
		return 0, err
	}
	defer leave()

	if _, err := s.instance(ctx, id); err != nil {
		return 0, err
	}
	n, err := s.Store.R.CountDraftFiles(ctx, id)
	if err != nil {
		return 0, err
	}
	if err := s.Store.W.DeleteDraft(ctx, id); err != nil {
		return 0, fmt.Errorf("content: descartando rascunho: %w", err)
	}
	return n, nil
}
