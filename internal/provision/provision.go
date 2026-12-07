// Package provision cria instancias e executa o deploy pelo SteamCMD (spec §4.1, §4.4, §5.4).
package provision

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/acl"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/jobs"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/platform"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/steamcmd"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// AppIDs dos branches suportados (spec §5.1).
const (
	AppStable       = 223350
	AppExperimental = 1042420
)

var (
	slugRe = regexp.MustCompile(`^[a-z0-9_]{3,40}$`)
	mapRe  = regexp.MustCompile(`^[a-z0-9_]{2,40}$`)
	tplRe  = regexp.MustCompile(`^[A-Za-z0-9_\-]+\.[a-z0-9_]+$`)
)

// Subpastas da instancia (spec §4.1).
var instanceDirs = []string{"server", "profiles", "battleye", "configs", "keys_extra", "backups", "wipes"}

// Provisioner cria e implanta instancias.
type Provisioner struct {
	Cfg    *config.Config
	Store  *store.Store
	Box    *secrets.Box
	Queue  *jobs.Queue
	Runner *steamcmd.Runner
	Lock   Locker   // necessario para Delete
	Mods   ModDepot // opcional: mods locais e downloads da migracao do Omega Manager
	Log    *slog.Logger
	Now    func() time.Time

	importMu sync.Mutex // serializa importacoes (Omega Manager)
}

func (p *Provisioner) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p *Provisioner) log() *slog.Logger {
	if p.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return p.Log.With("component", "provision")
}

// CreateRequest e a entrada de "ord instance create".
type CreateRequest struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Map           string `json:"map"`      // ex.: chernarusplus
	Template      string `json:"template"` // padrao: dayzOffline.<map>
	Branch        string `json:"branch"`   // stable (padrao) ou experimental
	MaxPlayers    int    `json:"max_players"`
	AdminPassword string `json:"admin_password,omitempty"` // entrada; nunca e devolvida
	RequestedBy   string `json:"-"`
}

// Created e o resultado de Create.
type Created struct {
	ID    string `json:"id"`
	JobID string `json:"job_id"`
}

type deployPayload struct {
	AppID int `json:"app_id"`
}

func usage(format string, a ...any) error { return cli.Codef(cli.ExitUsage, format, a...) }

// normalize valida a requisicao e preenche os padroes.
func (r *CreateRequest) normalize() (appID int, missionFolder string, err error) {
	if !slugRe.MatchString(r.ID) {
		return 0, "", usage("slug %q invalido (use ^[a-z0-9_]{3,40}$)", r.ID)
	}
	if strings.TrimSpace(r.Name) == "" || len(r.Name) > 80 {
		return 0, "", usage("nome obrigatorio, ate 80 caracteres")
	}
	if r.Template == "" {
		if r.Map == "" {
			return 0, "", usage("informe --map (ex.: chernarusplus) ou --template")
		}
		r.Template = "dayzOffline." + r.Map
	}
	if !tplRe.MatchString(r.Template) {
		return 0, "", usage("template %q invalido (esperado <prefixo>.<mapa>)", r.Template)
	}
	if r.Map == "" {
		r.Map = r.Template[strings.LastIndex(r.Template, ".")+1:]
	}
	if !mapRe.MatchString(r.Map) {
		return 0, "", usage("mapa %q invalido", r.Map)
	}
	switch r.Branch {
	case "", "stable":
		r.Branch, appID = "stable", AppStable
	case "experimental":
		appID = AppExperimental
	default:
		return 0, "", usage("branch %q invalido (stable ou experimental)", r.Branch)
	}
	if r.MaxPlayers == 0 {
		r.MaxPlayers = 60
	}
	if r.MaxPlayers < 1 || r.MaxPlayers > 127 {
		return 0, "", usage("max-players %d fora de 1..127", r.MaxPlayers)
	}
	if strings.ContainsAny(r.AdminPassword, "\"\r\n") {
		return 0, "", usage("a senha de admin nao pode ter aspas nem quebras de linha")
	}
	return appID, "ord." + r.Map, nil
}

// Create registra a instancia, reserva o slot de portas, cria a arvore e enfileira o deploy.
// checkSteamUser: o DayZ Server so baixa com uma conta que tenha o jogo (spec 5.1, corrigido no W4).
func (p *Provisioner) checkSteamUser() error {
	if p.Cfg.SteamUser == "" {
		return cli.Codef(cli.ExitPrecondition, "ORD_STEAM_USER nao configurado: o DayZ Server so baixa com uma conta Steam que tenha o jogo; defina steam_user no ord.toml e rode 'ord steam auth'")
	}
	return nil
}

func (p *Provisioner) Create(ctx context.Context, req CreateRequest) (Created, error) {
	appID, missionFolder, err := req.normalize()
	if err != nil {
		return Created{}, err
	}
	if err := p.checkSteamUser(); err != nil {
		return Created{}, err
	}
	root := filepath.Join(p.Cfg.InstancesDir, req.ID)
	if entries, err := os.ReadDir(root); err == nil && len(entries) > 0 {
		return Created{}, cli.Codef(cli.ExitConflict, "a pasta %s ja existe e nao esta vazia", root)
	}
	rconPw, err := secrets.RandomPassword(24)
	if err != nil {
		return Created{}, err
	}
	adminPw := req.AdminPassword
	if adminPw == "" {
		if adminPw, err = secrets.RandomPassword(16); err != nil {
			return Created{}, err
		}
	}
	rconEnc, err := p.Box.Encrypt(rconPw)
	if err != nil {
		return Created{}, err
	}
	adminEnc, err := p.Box.Encrypt(adminPw)
	if err != nil {
		return Created{}, err
	}

	now := p.now().UnixMilli()
	err = p.Store.InTx(ctx, func(q *dbq.Queries) error {
		used, err := q.UsedPortSlots(ctx)
		if err != nil {
			return err
		}
		slot := -1
		for s := range p.Cfg.Ports.MaxSlots {
			if !slices.Contains(used, int64(s)) {
				slot = s
				break
			}
		}
		if slot < 0 {
			return cli.Codef(cli.ExitConflict, "todos os %d slots de porta estao ocupados (ORD_PORT_MAX_SLOTS)", p.Cfg.Ports.MaxSlots)
		}
		ports := p.Cfg.Ports.ForSlot(slot)
		if err := q.InsertInstance(ctx, dbq.InsertInstanceParams{
			ID: req.ID, Name: req.Name, ServerAppID: int64(appID), RootPath: root, MissionTemplate: req.Template,
			MissionFolder: missionFolder, PortSlot: int64(slot), GamePort: int64(ports.Game), QueryPort: int64(ports.Query),
			RconPort: int64(ports.RCon), RconPasswordEnc: rconEnc, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				return cli.Codef(cli.ExitConflict, "instancia %s ja existe", req.ID)
			}
			return err
		}
		return q.CreateServerCfg(ctx, dbq.CreateServerCfgParams{
			InstanceID: req.ID, Hostname: req.Name, AdminPasswordEnc: adminEnc, MaxPlayers: int64(req.MaxPlayers),
		})
	})
	if err != nil {
		return Created{}, err
	}
	for _, d := range instanceDirs {
		if err := os.MkdirAll(filepath.Join(root, d), 0o750); err != nil {
			return Created{}, fmt.Errorf("provision: criando %s: %w", d, err)
		}
	}
	// §3.6: configs/ e battleye/ vao guardar senhas em texto puro.
	for _, d := range []string{"configs", "battleye"} {
		if err := acl.Restrict(filepath.Join(root, d)); err != nil {
			return Created{}, err
		}
	}
	jobID, err := p.Queue.Add(ctx, jobs.Enqueue{JobType: "deploy", InstanceID: req.ID, Payload: deployPayload{AppID: appID}, RequestedBy: req.RequestedBy})
	if err != nil {
		return Created{}, err
	}
	p.log().Info("instancia criada; deploy enfileirado", "instance", req.ID, "job", jobID, "root", root)
	return Created{ID: req.ID, JobID: jobID}, nil
}

// Redeploy reenfileira o app_update validate de uma instancia parada (deploy que falhou ou reparo).
func (p *Provisioner) Redeploy(ctx context.Context, id, requestedBy string) (string, error) {
	if err := p.checkSteamUser(); err != nil {
		return "", err
	}
	inst, err := p.Store.R.GetInstance(ctx, id)
	if err != nil {
		return "", usage("instancia %s nao existe", id)
	}
	n, err := p.Store.W.BeginRedeploy(ctx, dbq.BeginRedeployParams{UpdatedAt: p.now().UnixMilli(), ID: id})
	if err != nil {
		return "", err
	}
	if n == 0 {
		return "", cli.Codef(cli.ExitPrecondition, "instancia %s precisa estar parada (status %s)", id, inst.Status)
	}
	// Urgente: a instancia esta parada esperando o servidor (spec §3.3).
	return p.Queue.Add(ctx, jobs.Enqueue{JobType: "deploy", InstanceID: id, Urgent: true,
		Payload: deployPayload{AppID: int(inst.ServerAppID)}, RequestedBy: requestedBy})
}

// Deploy e o handler do job "deploy": app_update validate, clone da missao e verificacoes.
func (p *Provisioner) Deploy(ctx context.Context, job dbq.Job, progress func(int)) error {
	if job.InstanceID == nil {
		return errors.New("deploy sem instancia")
	}
	id := *job.InstanceID
	var pl deployPayload
	if err := json.Unmarshal([]byte(job.PayloadJson), &pl); err != nil || pl.AppID == 0 {
		return fmt.Errorf("payload de deploy invalido: %s", job.PayloadJson)
	}
	inst, err := p.Store.R.GetInstance(ctx, id)
	if err != nil {
		return err
	}
	fail := func(err error) error {
		if ctx.Err() == nil {
			_ = p.Store.W.FinishDeploy(context.WithoutCancel(ctx), dbq.FinishDeployParams{
				Status: "stopped", ServerBuildID: inst.ServerBuildID, MissionTemplateHash: inst.MissionTemplateHash,
				UpdatedAt: p.now().UnixMilli(), ID: id})
		}
		return err
	}

	server := filepath.Join(inst.RootPath, "server")
	appID := fmt.Sprint(pl.AppID)
	if err := p.checkSteamUser(); err != nil {
		return fail(err)
	}
	op := job.JobType
	if op == "" {
		op = "deploy"
	}
	runCtx := steamcmd.WithRunMeta(ctx, steamcmd.RunMeta{JobID: job.ID, Operation: op})
	_, err = p.Runner.Run(runCtx, steamcmd.AppUpdateArgs(server, appID, p.Cfg.SteamUser, true), func(l steamcmd.Line) {
		if l.Progress >= 0 {
			progress(int(l.Progress))
		}
	})
	if err != nil {
		return fail(err)
	}

	var buildID *string
	if f, err := os.Open(filepath.Join(server, "steamapps", "appmanifest_"+appID+".acf")); err == nil {
		if m, err := steamcmd.ParseAppManifest(f); err == nil && m.BuildID != "" {
			buildID = &m.BuildID
		}
		_ = f.Close()
	}

	// §4.6: so verificar; o DayZ copia a DLL para o -BEpath no boot.
	if _, err := os.Stat(filepath.Join(server, "battleye", platform.BattlEyeLib)); err != nil {
		return fail(fmt.Errorf("deploy concluido, mas server/battleye/%s nao existe", platform.BattlEyeLib))
	}

	// §4.4: clona a missao uma unica vez; depois disso ela pertence a instancia e nunca e sobrescrita.
	tpl := filepath.Join(server, "mpmissions", inst.MissionTemplate)
	dst := filepath.Join(server, "mpmissions", inst.MissionFolder)
	hash, err := TreeHash(tpl)
	if err != nil {
		// Instancia migrada (Omega Manager): a missao ja foi copiada para a pasta da instancia e o
		// template (ex.: empty.deerisle) pode nao existir no servidor vanilla. Nada a clonar.
		if _, statErr := os.Stat(dst); statErr == nil && errors.Is(err, fs.ErrNotExist) {
			p.log().Warn("template de missao ausente no servidor; mantendo a missao ja existente da instancia",
				"instance", id, "template", inst.MissionTemplate, "mission", inst.MissionFolder)
			if err := p.Store.W.FinishDeploy(ctx, dbq.FinishDeployParams{Status: "stopped", ServerBuildID: buildID,
				MissionTemplateHash: inst.MissionTemplateHash, UpdatedAt: p.now().UnixMilli(), ID: id}); err != nil {
				return err
			}
			progress(100)
			return nil
		}
		return fail(fmt.Errorf("template de missao %s ausente ou ilegivel: %w", inst.MissionTemplate, err))
	}
	if _, err := os.Stat(dst); errors.Is(err, fs.ErrNotExist) {
		if err := os.CopyFS(dst, os.DirFS(tpl)); err != nil {
			return fail(fmt.Errorf("clonando a missao: %w", err))
		}
		p.log().Info("missao clonada", "instance", id, "from", inst.MissionTemplate, "to", inst.MissionFolder)
	} else if inst.MissionTemplateHash != nil && *inst.MissionTemplateHash != hash {
		p.log().Warn("ALERTA mission_template_changed: o template vanilla mudou; compare com a missao da instancia (sem merge automatico)",
			"alert", "mission_template_changed", "instance", id, "template", inst.MissionTemplate)
	}

	if err := p.Store.W.FinishDeploy(ctx, dbq.FinishDeployParams{Status: "stopped", ServerBuildID: buildID,
		MissionTemplateHash: &hash, UpdatedAt: p.now().UnixMilli(), ID: id}); err != nil {
		return err
	}
	progress(100)
	return nil
}

// TreeHash e o hash de conteudo de uma pasta (usado para detectar mudancas no template de missao).
func TreeHash(dir string) (string, error) { return depot.TreeHash(dir) }
