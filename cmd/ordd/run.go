package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/natefinch/lumberjack.v2"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/alerts"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/api"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/backup"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/doctor"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/firewall"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/jobs"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/mods"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/provision"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/service"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/servicecontrol"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/settings"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/steamcmd"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/supervisor"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/updates"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/workshop"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/web"
)

// daemon junta o que o ordd run monta, para o modo console e o modo servico usarem o mesmo codigo.
type daemon struct {
	cfg         *config.Config
	log         *slog.Logger
	st          *store.Store
	policies    *store.OperationalPolicies
	sup         *supervisor.Supervisor
	q           *jobs.Queue
	steamStream *steamcmd.StreamBroker
	prov        *provision.Provisioner
	mods        *mods.Manager
	upd         *updates.Service
	bk          *backup.Service
	set         *settings.Service
	aud         *audit.Logger
	auth        *auth.Service // nil sem ORD_JWT_SECRET: so o pipe local
	al          *alerts.Service
	cs          *content.Service
	pipe        string
	asService   bool
}

func newRun(load loader) *cobra.Command {
	var pipe string
	c := &cobra.Command{
		Use:   "run",
		Short: "Roda o daemon (em primeiro plano ou sob o SCM)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := load(cmd)
			if err != nil {
				return err
			}
			asService, _ := service.IsService()
			console := cmd.ErrOrStderr()
			if asService {
				console = nil // sob o SCM nao ha console; so o arquivo
			}
			d, closeLog, err := openDaemon(cmd.Context(), cfg, console, pipe)
			if err != nil {
				return err
			}
			d.asService = asService
			defer closeLog()
			defer func() { _ = d.st.Close() }()

			if asService {
				return service.RunWithOptions(service.RunOptions{
					Body:        d.body,
					Drain:       d.drain,
					PreShutdown: d.sup.ShutdownAll,
					Timeout:     cfg.ShutdownTimeout + 30*time.Second,
					StopTimeout: service.DefaultStopTimeout,
					OnStopTimeout: func() {
						d.log.Error("timeout ao encerrar daemon graciosamente no Stop/Shutdown; fechando banco e forcando saida",
							"timeout", service.DefaultStopTimeout)
						closed := make(chan struct{})
						go func() {
							_ = d.st.Close()
							close(closed)
						}()
						select {
						case <-closed:
						case <-time.After(4 * time.Second):
							d.log.Error("timeout secundario ao fechar SQLite antes da saida forcada")
						}
						closeLog()
					},
				})
			}
			return d.body(cmd.Context())
		},
	}
	c.Flags().StringVar(&pipe, "pipe", api.DefaultPipe, "nome do Named Pipe da API local")
	_ = c.Flags().MarkHidden("pipe")
	return c
}

func openDaemon(ctx context.Context, cfg *config.Config, console io.Writer, pipe string) (*daemon, func(), error) {
	logDir := filepath.Join(cfg.DataDir, "logs")
	if err := os.MkdirAll(logDir, 0o750); err != nil {
		return nil, nil, cli.WithCode(cli.ExitConfig, fmt.Errorf("criando %s: %w", logDir, err))
	}
	lj := &lumberjack.Logger{Filename: filepath.Join(logDir, "ordd.log"), MaxSize: 50, MaxBackups: 10, MaxAge: 30}
	var w io.Writer = lj
	if console != nil {
		w = io.MultiWriter(console, lj)
	}
	log := newLogger(cfg, w)
	closeLog := func() { _ = lj.Close() }

	fail := func(code int, err error) (*daemon, func(), error) {
		log.Error("ordd nao iniciou", "err", err)
		closeLog()
		return nil, nil, cli.WithCode(code, err)
	}
	key, _, err := secrets.Load(secrets.SourcesFor(cfg.DataDir, cfg.MasterKeyFile, cfg.MasterKey))
	if err != nil {
		return fail(cli.ExitConfig, err)
	}
	box, err := secrets.NewBox(key)
	if err != nil {
		return fail(cli.ExitConfig, err)
	}
	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return fail(cli.ExitConfig, err)
	}
	pending, err := pendingMigrations(ctx, st)
	if err != nil {
		_ = st.Close()
		return fail(cli.ExitError, err)
	}
	if pending > 0 {
		_ = st.Close()
		return fail(cli.ExitConfig, fmt.Errorf("%d migracao(oes) pendente(s): rode 'ordd migrate up' antes", pending))
	}
	policies := store.NewOperationalPolicies(st, cfg)
	if err := policies.Load(ctx); err != nil {
		_ = st.Close()
		return fail(cli.ExitError, fmt.Errorf("carregando politicas operacionais: %w", err))
	}
	if cfg.DiscordWebhookURL != "" {
		if err := alerts.ValidateWebhook(cfg.DiscordWebhookURL); err != nil {
			_ = st.Close()
			return fail(cli.ExitConfig, err)
		}
	}
	al := &alerts.Service{URL: cfg.DiscordWebhookURL, Store: st, Log: log.With("component", "alerts")}
	aud, err := audit.NewFromMasterKey(st, key)
	if err != nil {
		_ = st.Close()
		return fail(cli.ExitConfig, err)
	}
	// Acontecimentos do supervisor sem mudanca de status (ex.: restart por memoria): auditoria + alerta.
	var cs *content.Service
	var onEventRef func(id, action string, meta map[string]any)
	onEvent := func(id, action string, meta map[string]any) {
		ectx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = aud.Record(ectx, audit.Entry{ActorType: audit.ActorSystem, ActorID: "ordd", InstanceID: id, Action: action, Result: audit.ResultSuccess, Metadata: meta})
		al.Event(id, action, meta)
		if action == "instance.mods_changed" && cs != nil {
			go validateAfterModChange(log, cs, id, onEventRef)
		}
	}
	onEventRef = onEvent
	bk := &backup.Service{Cfg: cfg, Store: st, Policies: policies, Log: log}
	cs = &content.Service{Cfg: cfg, Store: st, OnEvent: onEvent}
	sup := supervisor.New(supervisor.Options{Config: cfg, Store: st, Box: box, Logger: log, AfterBoot: bk.CountBoot, OnEvent: onEvent,
		BeforeBoot: cs.ApplyPending})
	cs.Life = contentLife{sup: sup, st: st}
	bk.Lock = sup
	q := jobs.New(st, log)
	steamStream := steamcmd.NewStreamBroker()
	runner := &steamcmd.Runner{Path: cfg.SteamCMDPath, Retries: cfg.SteamCMDRetries, RetriesFunc: policies.SteamCMDRetries, Stream: steamStream, Log: log.With("component", "steamcmd")}
	prov := &provision.Provisioner{Cfg: cfg, Store: st, Box: box, Queue: q, Runner: runner, Lock: sup, Log: log}
	q.Register("deploy", prov.Deploy)
	mm := &mods.Manager{
		Cfg:      cfg,
		Store:    st,
		Policies: policies,
		Queue:    q,
		Runner:   runner,
		Workshop: workshop.New(),
		Sup:      sup,
		// Relink roda ja dentro de Sup.WithStopped no reparo de mods; usa RelinkLocked para nao
		// readquirir a trava nao reentrante da instancia.
		Relink: func(ctx context.Context, instanceID string) (depot.RelinkResult, error) {
			inst, err := st.R.GetInstance(ctx, instanceID)
			if err != nil {
				return depot.RelinkResult{}, err
			}
			return sup.RelinkLocked(ctx, inst)
		},
		Log: log,
	}
	prov.Mods = mm
	q.Register("download_mod", mm.Download)
	q.RegisterBatch("download_mod", jobs.DefaultMaxBatch, mm.DownloadBatch)
	upd := &updates.Service{Cfg: cfg, Store: st, Policies: policies, Sup: sup, Mods: mm, Prov: prov, Backups: bk, Queue: q, Runner: runner, Workshop: mm.Workshop, Audit: aud, OnEvent: onEvent, Log: log}
	d := &daemon{cfg: cfg, log: log, st: st, policies: policies, sup: sup, q: q, steamStream: steamStream, prov: prov, mods: mm, upd: upd, bk: bk, set: &settings.Service{Cfg: cfg, Store: st, Box: box, Mods: mm, Sup: sup, Log: log}, aud: aud, pipe: pipe, al: al, cs: cs}
	cs.EnableGameplay = func(ctx context.Context, id, by string) error {
		_, err := d.set.Set(ctx, id, []string{"extra.enableCfgGameplayFile=1"}, "conteudo: cfggameplay.json publicado", by)
		return err
	}
	if cfg.JWTSecret != "" {
		authSvc, err := newDaemonAuth(cfg, st, box, aud, al.Event)
		if err != nil {
			_ = st.Close()
			return fail(cli.ExitConfig, err)
		}
		d.auth = authSvc
	}
	return d, closeLog, nil
}

// drain entra em modo de drenagem no PRESHUTDOWN antes de ShutdownAll (C1):
// recusa trabalho novo e cancela esperas de ciclo de vida para liberar travas em < 1 s.
func (d *daemon) drain() {
	d.log.Info("PRESHUTDOWN: entrando em modo de drenagem")
	d.sup.Drain()
	d.q.Drain()
	d.upd.Drain()
	d.bk.Drain()
}

// body reconcilia, abre a API e roda ate ctx acabar. Nao para nenhuma instancia.
func (d *daemon) body(ctx context.Context) error {
	ctx, cancelSelf := context.WithCancel(ctx)
	defer cancelSelf()

	d.log.Info("ordd iniciando", "version", version, "data_dir", d.cfg.DataDir, "db", d.cfg.DBPath, "env", d.cfg.Env)
	// §13.3: lotes de conteudo interrompidos por uma queda sao resolvidos antes de qualquer start.
	if err := d.cs.Recover(ctx); err != nil {
		d.log.Error("recuperacao de publicacao de conteudo falhou", "err", err)
	}
	// C5: wipes interrompidos em status='in_progress' sao resolvidos antes de qualquer start.
	if err := d.bk.RecoverWipes(ctx); err != nil {
		d.log.Error("recuperacao de wipes pendentes falhou", "err", err)
	}
	// §3.2.1: reconciliar antes de aceitar comandos.
	if err := d.sup.Reconcile(ctx); err != nil {
		return err
	}
	defer d.sup.Close()

	// CR-004: invalida sessoes e refresh tokens persistidos de execucoes anteriores do daemon
	// antes de abrir os listeners da API, sem tocar em instancias DayZServer_x64.exe.
	if err := d.invalidateSessionsOnBoot(ctx); err != nil {
		return err
	}

	var maintPaused atomic.Bool
	qctx, stopQueue := context.WithCancel(ctx)
	qdone := make(chan struct{})
	go func() { d.q.Run(qctx); close(qdone) }()
	defer func() { stopQueue(); <-qdone }()

	// Ciclo de atualizacao (checagens, rollout por janela, restart_cron) e GC diario do deposito.
	uctx, stopUpd := context.WithCancel(ctx)
	udone := make(chan struct{})
	go func() { d.upd.Run(uctx); close(udone) }()
	bdone := make(chan struct{})
	go func() { d.bk.RunScheduled(uctx, 30*time.Second); close(bdone) }()
	adone := make(chan struct{})
	go func() { d.al.Run(uctx); close(adone) }()
	defer func() { stopUpd(); <-adone }()
	if d.al.Enabled() {
		d.log.Info("alertas do Discord ligados")
	}
	defer func() { stopUpd(); <-bdone }()
	defer func() { stopUpd(); <-udone }()
	go func() {
		t := time.NewTicker(24 * time.Hour)
		defer t.Stop()
		for {
			select {
			case <-uctx.Done():
				return
			case <-t.C:
				if maintPaused.Load() {
					continue
				}
				if d.auth != nil {
					_ = d.auth.Prune(uctx)
				}
				if removed, err := d.mods.GC(uctx, false); err != nil {
					d.log.Warn("GC do deposito falhou", "err", err)
				} else if len(removed) > 0 {
					d.log.Info("GC do deposito", "removidas", len(removed))
				}
				if err := d.st.CheckpointTruncate(uctx); err != nil {
					d.log.Warn("checkpoint WAL diario falhou", "err", err)
				}
			}
		}
	}()

	ln, err := api.Listen(d.pipe)
	if err != nil {
		return cli.WithCode(cli.ExitConflict, fmt.Errorf("abrindo %s (outro ordd rodando?): %w", d.pipe, err))
	}
	srv := &api.Server{Store: d.st, Sup: d.sup, Prov: d.prov, Jobs: d.q, Mods: d.mods, Updates: d.upd, Backups: d.bk, Settings: d.set, Audit: d.aud,
		Auth: d.auth, CORSOrigins: d.cfg.CORSOrigins, TrustedProxy: d.cfg.TrustedProxy, Web: web.Dist(), Content: d.cs, ContentMaxMB: d.cfg.ContentMaxFileMB, SteamStream: d.steamStream, Policies: d.policies, Log: d.log, Version: version}

	httpBind := ""
	if d.auth != nil {
		httpBind = d.cfg.APIBind
	}
	var ctrl *servicecontrol.Controller
	ctrl = servicecontrol.New(servicecontrol.Options{
		Version:           version,
		Commit:            commit,
		DataDir:           d.cfg.DataDir,
		ConfigFile:        d.cfg.ConfigFile,
		NamedPipe:         d.pipe,
		HTTPBind:          httpBind,
		TLSEnabled:        d.cfg.TLSCertFile != "",
		DiscordConfigured: d.al.Enabled(),
		RunningAsService:  d.asService,
		Log:               d.log,
		WSClients:         srv.WSClients,
		CancelConsole:     cancelSelf,
		RunDoctor: func(rctx context.Context) servicecontrol.DoctorSummary {
			fs := doctor.Run(rctx, d.cfg, d.st, doctor.Options{
				PausedSubsystems: func(context.Context) ([]string, error) {
					return ctrl.PausedSubsystems(), nil
				},
			})
			var sum servicecontrol.DoctorSummary
			for _, f := range fs {
				switch f.Level {
				case doctor.OK, doctor.Fixed:
					sum.OK++
				case doctor.Warn:
					sum.Warn++
				case doctor.Error:
					sum.Error++
				}
			}
			sum.CheckedAt = time.Now().UnixMilli()
			return sum
		},
		Subsystems: []servicecontrol.Subsystem{
			{
				ID:          "updates",
				Name:        "Atualizações e Restarts",
				Description: "Checagem periódica de mods/servidor e agendador de restart_cron.",
				SetPaused:   d.upd.SetPaused,
				IsPaused:    d.upd.Paused,
			},
			{
				ID:          "steamcmd_worker",
				Name:        "Fila SteamCMD",
				Description: "Pausa apenas o início de novos downloads/deploys sem cancelar um job já em execução.",
				SetPaused:   d.q.SetPaused,
				IsPaused:    d.q.Paused,
			},
			{
				ID:              "liveness",
				Name:            "Liveness e Memória",
				Description:     "Sondas A2S/RCon de congelamento e restart automático por mem_restart_mb (mantém detecção de crash/saída).",
				RequiresMFAStop: true,
				SetPaused:       d.sup.SetLivenessPaused,
				IsPaused:        d.sup.LivenessPaused,
			},
			{
				ID:          "alerts",
				Name:        "Alertas Discord",
				Description: "Envio de webhooks do Discord e âncora diária da cadeia de auditoria.",
				SetPaused:   d.al.SetPaused,
				IsPaused:    d.al.Paused,
			},
			{
				ID:          "maintenance",
				Name:        "Manutenção e Backups Agendados",
				Description: "Backups agendados (backup_cron), limpeza diária de logs/wipes e GC do depósito. Pausar suspende também novos backups agendados sem cancelar execuções em curso.",
				SetPaused: func(p bool) {
					maintPaused.Store(p)
					d.bk.SetPaused(p)
				},
				IsPaused: maintPaused.Load,
			},
		},
	})
	srv.Service = ctrl
	ctrl.WarmDoctor(ctx)
	// [F2] API HTTP: so com ORD_JWT_SECRET. Escuta em 127.0.0.1 por padrao (spec §3.4).
	rdone := make(chan struct{})
	if d.auth != nil {
		tln, err := net.Listen("tcp", d.cfg.APIBind)
		if err != nil {
			_ = ln.Close()
			return cli.WithCode(cli.ExitConflict, fmt.Errorf("abrindo a API HTTP em %s: %w", d.cfg.APIBind, err))
		}
		d.log.Info("API HTTP pronta", "bind", d.cfg.APIBind, "tls", d.cfg.TLSCertFile != "")
		go func() {
			defer close(rdone)
			if err := srv.ServeRemote(ctx, tln, d.cfg.TLSCertFile, d.cfg.TLSKeyFile); err != nil {
				d.log.Error("API HTTP parou", "err", err)
			}
		}()
	} else {
		close(rdone)
		d.log.Info("API HTTP desligada: defina ORD_JWT_SECRET para habilitar o acesso remoto")
	}
	defer func() { <-rdone }()
	d.log.Info("API local pronta", "pipe", d.pipe)
	err = srv.Serve(ctx, ln)
	d.log.Info("ordd encerrado; as instancias continuam rodando")
	if err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

func newService(load loader) *cobra.Command {
	s := &cobra.Command{Use: "service", Short: "Servico Windows do ordd"}
	s.AddCommand(&cobra.Command{
		Use:   "install",
		Short: "Registra o servico (conta virtual, inicio automatico, PRESHUTDOWN). Requer console elevado",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := load(cmd)
			if err != nil {
				return err
			}
			if !firewall.Elevated() {
				return cli.Codef(cli.ExitPrecondition, "service install registra o servico, ajusta ACLs e cria regras de firewall: rode num console elevado (Administrador)")
			}
			out := cmd.OutOrStdout()
			// antes de registrar: sem chave legivel ou sem acesso a pasta o servico nem sobe
			if err := prepareServiceAccess(cfg, out); err != nil {
				return err
			}
			exe, err := service.Executable()
			if err != nil {
				return err
			}
			args := []string{"run", "--data-dir", cfg.DataDir}
			if cfg.ConfigFile != "" {
				args = append(args, "--config", cfg.ConfigFile)
			}
			pre := cfg.ShutdownTimeout + 30*time.Second
			switch err := service.Install(exe, args, pre); {
			case errors.Is(err, service.ErrAlreadyInstalled):
				// rodar de novo serve de reparo: configuracao do servico, ACLs e firewall reaplicados acima e abaixo
				fmt.Fprintf(out, "servico %s ja instalado: configuracao, permissoes e firewall reaplicados\n", service.Name)
			case err != nil:
				return err
			default:
				fmt.Fprintf(out, "servico %s instalado (conta %s, PRESHUTDOWN %s)\n", service.Name, "NT SERVICE\\"+service.Name, pre)
			}
			n, err := firewallSync(cmd.Context(), cfg, false, out)
			if err != nil {
				return fmt.Errorf("servico instalado, mas as regras de firewall falharam (rode 'ordd firewall sync'): %w", err)
			}
			fmt.Fprintf(out, "regras de firewall de %d instancia(s) aplicadas\n", n)
			return nil
		},
	})
	s.AddCommand(&cobra.Command{
		Use:   "uninstall",
		Short: "Remove o servico (as instancias continuam rodando). Requer console elevado",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := service.Uninstall(); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "servico %s removido\n", service.Name)
			return nil
		},
	})
	s.AddCommand(&cobra.Command{
		Use:   "status",
		Short: "Mostra o estado do servico",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			st, err := service.Query()
			if err != nil {
				return err
			}
			if !st.Installed {
				fmt.Fprintf(cmd.OutOrStdout(), "servico %s nao instalado\n", service.Name)
				return nil
			}
			fmt.Fprintf(cmd.OutOrStdout(), "servico %s: %s\nconta: %s\nbinario: %s\n", service.Name, st.State, st.Account, st.Binary)
			return nil
		},
	})
	s.AddCommand(&cobra.Command{
		Use:   "restart",
		Short: "Reinicia o servico ToxicLoopZDaemon (as instancias DayZ continuam rodando)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := servicecontrol.RunRestartSelf(0); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "servico %s reiniciado (as instancias continuam rodando)\n", service.Name)
			return nil
		},
	})
	var waitPID int
	rs := &cobra.Command{
		Use:    "restart-self",
		Short:  "Helper destacado para reinicio proprio do servico via web",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			err := servicecontrol.RunRestartSelf(waitPID)
			if err != nil {
				logRestartSelfFailure(cmd, load, waitPID, err)
				return err
			}
			return nil
		},
	}
	rs.Flags().IntVar(&waitPID, "wait-pid", 0, "PID do ordd anterior a aguardar encerrar")
	s.AddCommand(rs)
	return s
}

func logRestartSelfFailure(cmd *cobra.Command, load loader, waitPID int, runErr error) {
	dataDir := ""
	var cfg *config.Config
	if c, err := load(cmd); err == nil {
		cfg = c
		dataDir = c.DataDir
	} else if f := cmd.Flags().Lookup("data-dir"); f != nil && f.Value.String() != "" {
		dataDir = f.Value.String()
	}
	if dataDir == "" {
		return
	}
	logDir := filepath.Join(dataDir, "logs")
	if err := os.MkdirAll(logDir, 0o750); err != nil {
		return
	}
	lj := &lumberjack.Logger{Filename: filepath.Join(logDir, "ordd.log"), MaxSize: 50, MaxBackups: 10, MaxAge: 30}
	defer func() { _ = lj.Close() }()
	var log *slog.Logger
	if cfg != nil {
		log = newLogger(cfg, lj)
	} else {
		log = slog.New(slog.NewJSONHandler(lj, nil))
	}
	log.Error("helper restart-self falhou", "component", "servicecontrol", "wait_pid", waitPID, "err", runErr)
}

// invalidateSessionsOnBoot revoga todos os refresh tokens ativos de execucoes anteriores
// em ord.db antes de aceitar requisicoes externas, sem afetar instancias DayZServer_x64.exe.
func (d *daemon) invalidateSessionsOnBoot(ctx context.Context) error {
	n, err := d.st.RevokeActiveRefreshTokens(ctx, time.Now())
	if err != nil {
		return fmt.Errorf("invalidando sessoes anteriores no boot: %w", err)
	}
	if n == 0 {
		return nil
	}
	d.log.Info("sessoes anteriores invalidadas no boot", "revoked_count", n)
	if d.aud != nil {
		if err := d.aud.Record(ctx, audit.Entry{
			ActorType: audit.ActorSystem,
			ActorID:   "ordd",
			ActorIP:   "local",
			Action:    "auth.sessions_revoked_on_boot",
			Result:    audit.ResultSuccess,
			Metadata:  map[string]any{"revoked_count": n, "reason": "daemon_boot"},
		}); err != nil {
			d.log.Error("falha ao auditar invalidacao de sessoes no boot", "err", err)
		}
	}
	return nil
}

// newBootJWTSecret deriva uma chave HS256 efemera por boot a partir de ORD_JWT_SECRET e de
// entropia fresca, garantindo que JWTs de execucoes anteriores do daemon falhem com 401
// sem invalidar API keys persistidas em ord.db.
func newBootJWTSecret(baseSecret string) ([]byte, error) {
	if len(baseSecret) < 32 {
		return nil, errors.New("ORD_JWT_SECRET precisa ter pelo menos 32 bytes")
	}
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, fmt.Errorf("gerando entropia de sessao no boot: %w", err)
	}
	mac := hmac.New(sha256.New, []byte(baseSecret))
	mac.Write(nonce[:])
	return mac.Sum(nil), nil
}

func newDaemonAuth(cfg *config.Config, st *store.Store, box *secrets.Box, aud *audit.Logger, onEvent func(id, action string, meta map[string]any)) (*auth.Service, error) {
	secret, err := newBootJWTSecret(cfg.JWTSecret)
	if err != nil {
		return nil, err
	}
	return &auth.Service{Store: st, Box: box, Secret: secret, AccessTTL: cfg.JWTAccessTTL, RefreshTTL: cfg.JWTRefreshTTL, Audit: aud, OnEvent: onEvent}, nil
}

func newAuth(cfg *config.Config, st *store.Store, box *secrets.Box) *auth.Service {
	return &auth.Service{Store: st, Box: box, Secret: []byte(cfg.JWTSecret), AccessTTL: cfg.JWTAccessTTL, RefreshTTL: cfg.JWTRefreshTTL}
}

// contentLife adapta o supervisor ao que a publicacao de conteudo precisa.
type contentLife struct {
	sup *supervisor.Supervisor
	st  *store.Store
}

func (c contentLife) WithStopped(ctx context.Context, id string, fn func(dbq.Instance) error) error {
	return c.sup.WithStopped(ctx, id, fn)
}

func (c contentLife) RestartBefore(ctx context.Context, id, reason string, before func(context.Context) error) error {
	var warn []int
	if inst, err := c.st.R.GetInstance(ctx, id); err == nil {
		_ = json.Unmarshal([]byte(inst.ShutdownWarnMinsJson), &warn)
	}
	return c.sup.Restart(ctx, id, supervisor.RestartOptions{WarnMins: warn, Reason: reason, BeforeStart: before})
}

// validateAfterModChange roda o validador depois que um boot trocou a versao de algum mod e
// alerta se houver problemas (spec §13.5).
func validateAfterModChange(log *slog.Logger, cs *content.Service, id string, emit func(id, action string, meta map[string]any)) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	ps, err := cs.Validate(ctx, id)
	if err != nil {
		log.Warn("validacao apos troca de mod falhou", "instance", id, "err", err)
		return
	}
	errs, warns := 0, 0
	for _, p := range ps {
		if p.Severity == "error" {
			errs++
		} else {
			warns++
		}
	}
	if errs+warns > 0 && emit != nil {
		emit(id, "content.validation_after_update", map[string]any{"errors": errs, "warnings": warns})
	}
}
