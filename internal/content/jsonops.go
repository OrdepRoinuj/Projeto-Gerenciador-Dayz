package content

import (
	"context"
	"fmt"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content/jsonpatch"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// GameplayFile e o cfggameplay.json: grava-lo no rascunho marca enable_gameplay_file (spec §13.2).
const GameplayFile = "cfggameplay.json"

// JSONView e um arquivo JSON da missao (telas Gameplay e Loadout).
type JSONView struct {
	Path     string `json:"path"`
	Exists   bool   `json:"exists"`
	InDraft  bool   `json:"in_draft"`
	DraftRev int64  `json:"draft_rev"`
	Content  string `json:"content"`
	Error    string `json:"error,omitempty"` // JSON malformado
	// EnableGameplay: o rascunho vai ligar enableCfgGameplayFile na publicacao.
	EnableGameplay bool `json:"enable_gameplay"`
}

// JSONTree devolve o conteudo efetivo (disco com o rascunho por cima) de um arquivo JSON.
func (s *Service) JSONTree(ctx context.Context, id, rel string) (JSONView, error) {
	key, err := CleanRelPath(rel)
	if err != nil {
		return JSONView{}, err
	}
	inst, err := s.instance(ctx, id)
	if err != nil {
		return JSONView{}, err
	}
	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return JSONView{}, err
	}
	v := JSONView{Path: key}
	_, v.InDraft = fs.draft[key]
	if d, err := s.Store.R.GetDraft(ctx, id); err == nil {
		v.DraftRev, v.EnableGameplay = d.DraftRev, d.EnableGameplayFile == 1
	}
	b, ok := fs.read(key)
	if !ok {
		return v, nil
	}
	v.Exists, v.Content = true, string(b)
	if _, err := jsonpatch.Parse(b); err != nil {
		v.Error = err.Error()
	}
	return v, nil
}

// JSONOp e uma operacao sobre o valor no caminho (chaves de objeto ou indices de array).
type JSONOp struct {
	Op    string   `json:"op"` // set, add, remove, append
	Path  []string `json:"path"`
	Key   string   `json:"key,omitempty"`   // add/remove: membro do objeto em Path
	Value string   `json:"value,omitempty"` // JSON do valor novo (set/add/append)
}

// ApplyJSONOps aplica operacoes com edicoes minimas (jsonpatch) e grava no rascunho.
func (s *Service) ApplyJSONOps(ctx context.Context, id, rel string, ops []JSONOp, expectRev int64, by string) (int64, error) {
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
	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return 0, err
	}
	b, ok := fs.read(key)
	if !ok {
		return 0, cli.Codef(cli.ExitUsage, "%s nao existe", key)
	}
	d, err := jsonpatch.Parse(b)
	if err != nil {
		return 0, cli.Codef(cli.ExitUsage, "%s malformado: %v", key, err)
	}
	e := d.Edit()
	for _, op := range ops {
		v := d.At(op.Path...)
		if v == nil {
			return 0, cli.WithCode(cli.ExitConflict, fmt.Errorf("%w: caminho %v nao existe mais; recarregue", ErrTypeNotFound, op.Path))
		}
		switch op.Op {
		case "set":
			err = e.SetRaw(v, op.Value)
		case "add":
			err = e.AddMember(v, op.Key, op.Value)
		case "remove":
			err = e.RemoveMember(v, op.Key)
		case "append":
			err = e.Append(v, op.Value)
		default:
			err = fmt.Errorf("operacao %q desconhecida", op.Op)
		}
		if err != nil {
			return 0, cli.WithCode(cli.ExitUsage, err)
		}
	}
	out, err := e.Apply()
	if err != nil {
		return 0, cli.WithCode(cli.ExitUsage, err)
	}
	return s.Save(ctx, id, key, out, expectRev, by)
}

// markGameplay liga enable_gameplay_file quando o cfggameplay.json entra no rascunho: a chave
// enableCfgGameplayFile = 1 so e gravada no serverDZ.cfg na publicacao (spec §13.2).
func markGameplay(ctx context.Context, q *dbq.Queries, id, key string) error {
	if key != GameplayFile {
		return nil
	}
	return q.SetDraftGameplay(ctx, dbq.SetDraftGameplayParams{EnableGameplayFile: 1, InstanceID: id})
}
