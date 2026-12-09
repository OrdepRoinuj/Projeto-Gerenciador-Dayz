package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
)

// authEnv abre banco e chave mestra para os comandos offline de identidade (console local,
// mesmo com o daemon rodando: o SQLite em WAL aceita o escritor extra).
type authEnv struct {
	st  *store.Store
	svc *auth.Service
	aud *audit.Logger
	in  *bufio.Reader
}

func openAuth(cmd *cobra.Command, load loader) (*authEnv, error) {
	return openAuthStore(cmd, load, true)
}

func openAuthStore(cmd *cobra.Command, load loader, needBox bool) (*authEnv, error) {
	cfg, err := load(cmd)
	if err != nil {
		return nil, err
	}
	var box *secrets.Box
	var auditKey []byte
	key, _, keyErr := secrets.Load(secrets.SourcesFor(cfg.DataDir, cfg.MasterKeyFile, cfg.MasterKey))
	if needBox {
		if keyErr != nil {
			return nil, cli.WithCode(cli.ExitConfig, keyErr)
		}
		box, err = secrets.NewBox(key)
		if err != nil {
			return nil, cli.WithCode(cli.ExitConfig, err)
		}
	}
	if keyErr == nil {
		auditKey, _ = audit.DeriveKey(key)
	}
	st, err := store.Open(cmd.Context(), cfg.DBPath)
	if err != nil {
		return nil, cli.WithCode(cli.ExitConfig, err)
	}
	n, err := pendingMigrations(cmd.Context(), st)
	if err != nil || n > 0 {
		_ = st.Close()
		return nil, cli.Codef(cli.ExitConfig, "banco com migracoes pendentes: rode 'ordd migrate up'")
	}
	return &authEnv{st: st, svc: newAuth(cfg, st, box), aud: audit.NewWithKey(st, auditKey), in: bufio.NewReader(cmd.InOrStdin())}, nil
}

func (e *authEnv) record(cmd *cobra.Command, action string, meta map[string]any) {
	actor := os.Getenv("USERNAME")
	if actor == "" {
		actor = os.Getenv("USER")
	}
	if actor == "" {
		actor = "console"
	}
	_ = e.aud.Record(cmd.Context(), audit.Entry{ActorType: audit.ActorLocalCLI, ActorID: actor, ActorIP: "local", Action: action,
		Result: audit.ResultSuccess, Metadata: meta})
}

// readPassword le a senha da entrada padrao (--password-stdin) ou do console sem eco, com confirmacao.
func (e *authEnv) readPassword(cmd *cobra.Command, fromStdin bool) (string, error) {
	if fromStdin {
		line, err := e.in.ReadString('\n')
		if err != nil && line == "" {
			return "", cli.Codef(cli.ExitUsage, "--password-stdin: nada lido da entrada")
		}
		return cli.TrimLine(line), nil
	}
	f, ok := cmd.InOrStdin().(*os.File)
	if !ok || !isConsole(f) {
		return "", cli.Codef(cli.ExitUsage, "sem terminal: use --password-stdin")
	}
	out := cmd.ErrOrStderr()
	fmt.Fprintf(out, "Senha (minimo %d caracteres): ", auth.MinPasswordLen)
	a, err := cli.ReadSecret(f)
	fmt.Fprintln(out)
	if err != nil {
		return "", err
	}
	fmt.Fprint(out, "Repita a senha: ")
	b, err := cli.ReadSecret(f)
	fmt.Fprintln(out)
	if err != nil {
		return "", err
	}
	if a != b {
		return "", cli.Codef(cli.ExitUsage, "as senhas nao conferem")
	}
	return a, nil
}

func isConsole(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

func printEnrollment(w io.Writer, asJSON bool, v any, enr auth.Enrollment) {
	if asJSON {
		_ = json.NewEncoder(w).Encode(v)
		return
	}
	fmt.Fprintln(w, "Cadastre o TOTP no app autenticador (mostrado so agora):")
	fmt.Fprintf(w, "  segredo: %s\n  url:     %s\n", enr.Secret, enr.URL)
}

func newAuthCmd(load loader, asJSON *bool) *cobra.Command {
	a := &cobra.Command{Use: "auth", Short: "Usuarios, papeis e API keys da API remota [F2]"}

	var username string
	var pwStdin bool
	initOwner := &cobra.Command{
		Use:   "init-owner",
		Short: "Cria o primeiro Owner (banco sem usuarios) com segredo TOTP",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if username == "" {
				return cli.Codef(cli.ExitUsage, "--username obrigatorio")
			}
			e, err := openAuth(cmd, load)
			if err != nil {
				return err
			}
			defer func() { _ = e.st.Close() }()
			pw, err := e.readPassword(cmd, pwStdin)
			if err != nil {
				return err
			}
			u, enr, err := e.svc.InitOwner(cmd.Context(), username, pw)
			if err != nil {
				return err
			}
			e.record(cmd, "user.init_owner", map[string]any{"username": u.Username})
			out := cmd.OutOrStdout()
			if !*asJSON {
				fmt.Fprintf(out, "Owner %s criado.\n", u.Username)
			}
			printEnrollment(out, *asJSON, map[string]any{"user_id": u.ID, "username": u.Username, "totp": enr}, enr)
			return nil
		},
	}
	initOwner.Flags().StringVar(&username, "username", "", "nome do usuario (a-z, 0-9, _ . -)")
	initOwner.Flags().BoolVar(&pwStdin, "password-stdin", false, "le a senha da primeira linha da entrada")

	var addUser string
	var addStdin, addTOTP bool
	userAdd := &cobra.Command{
		Use:   "user-add",
		Short: "Cria um usuario (sem papel; use 'ordd auth role')",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if addUser == "" {
				return cli.Codef(cli.ExitUsage, "--username obrigatorio")
			}
			e, err := openAuth(cmd, load)
			if err != nil {
				return err
			}
			defer func() { _ = e.st.Close() }()
			pw, err := e.readPassword(cmd, addStdin)
			if err != nil {
				return err
			}
			u, enr, err := e.svc.CreateUser(cmd.Context(), addUser, pw, addTOTP)
			if err != nil {
				return err
			}
			e.record(cmd, "user.create", map[string]any{"username": u.Username, "totp": addTOTP})
			out := cmd.OutOrStdout()
			if !*asJSON {
				fmt.Fprintf(out, "usuario %s criado (id %s)\n", u.Username, u.ID)
			}
			if addTOTP {
				printEnrollment(out, *asJSON, map[string]any{"user_id": u.ID, "username": u.Username, "totp": enr}, enr)
			} else if *asJSON {
				_ = json.NewEncoder(out).Encode(map[string]any{"user_id": u.ID, "username": u.Username})
			}
			return nil
		},
	}
	userAdd.Flags().StringVar(&addUser, "username", "", "nome do usuario")
	userAdd.Flags().BoolVar(&addStdin, "password-stdin", false, "le a senha da primeira linha da entrada")
	userAdd.Flags().BoolVar(&addTOTP, "totp", true, "gera o segredo TOTP (exigido nas acoes com MFA)")

	userList := &cobra.Command{
		Use:   "user-list",
		Short: "Lista os usuarios cadastrados no banco (sem hashes nem segredos)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := openAuthStore(cmd, load, false)
			if err != nil {
				return err
			}
			defer func() { _ = e.st.Close() }()
			users, err := e.st.R.ListUsers(cmd.Context())
			if err != nil {
				return err
			}
			rows := make([]authUserRow, 0, len(users))
			for _, u := range users {
				binds, err := e.st.R.ListRoleBindings(cmd.Context(), u.ID)
				if err != nil {
					return err
				}
				globalRole := auth.RoleNone.String()
				instRoles := map[string]string{}
				for _, b := range binds {
					if b.InstanceID == nil {
						globalRole = b.Role
					} else {
						instRoles[*b.InstanceID] = b.Role
					}
				}
				hasTOTP := u.TotpSecretEnc != nil
				totpStatus := "inativo"
				if hasTOTP {
					totpStatus = "ativo"
				}
				rows = append(rows, authUserRow{
					ID:            u.ID,
					Username:      u.Username,
					GlobalRole:    globalRole,
					InstanceRoles: instRoles,
					TOTP:          totpStatus,
					HasTOTP:       hasTOTP,
					Disabled:      u.Disabled == 1,
					CreatedAt:     time.UnixMilli(u.CreatedAt).UTC().Format(time.RFC3339),
				})
			}
			out := cmd.OutOrStdout()
			if *asJSON {
				return json.NewEncoder(out).Encode(rows)
			}
			tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "USUARIO\tPAPEL_GLOBAL\tINSTANCIAS\tTOTP\tCRIADO_EM")
			for _, row := range rows {
				created := row.CreatedAt
				if ts, err := time.Parse(time.RFC3339, row.CreatedAt); err == nil {
					created = ts.Local().Format(time.DateTime)
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", row.Username, row.GlobalRole, formatInstanceRoles(row.InstanceRoles), row.TOTP, created)
			}
			return tw.Flush()
		},
	}

	var resetPwStdin bool
	resetPassword := &cobra.Command{
		Use:   "reset-password <username>",
		Short: "Redefine a senha de um usuario existente",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := openAuthStore(cmd, load, false)
			if err != nil {
				return err
			}
			defer func() { _ = e.st.Close() }()
			target := strings.ToLower(strings.TrimSpace(args[0]))
			u, err := e.st.R.GetUserByName(cmd.Context(), target)
			if err != nil {
				return cli.Codef(cli.ExitUsage, "usuario %s nao existe", args[0])
			}
			pw, err := e.readPassword(cmd, resetPwStdin)
			if err != nil {
				return err
			}
			if err := e.svc.SetPassword(cmd.Context(), u.ID, pw); err != nil {
				return err
			}
			e.record(cmd, "user.password_reset", map[string]any{"user_id": u.ID, "username": u.Username})
			out := cmd.OutOrStdout()
			if *asJSON {
				return json.NewEncoder(out).Encode(map[string]any{"user_id": u.ID, "username": u.Username, "reset": true})
			}
			fmt.Fprintf(out, "senha de %s redefinida\n", u.Username)
			return nil
		},
	}
	resetPassword.Flags().BoolVar(&resetPwStdin, "password-stdin", false, "le a senha da primeira linha da entrada")

	resetTOTP := &cobra.Command{
		Use:   "reset-totp <username>",
		Short: "Gera um novo segredo TOTP para um usuario existente",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := openAuth(cmd, load)
			if err != nil {
				return err
			}
			defer func() { _ = e.st.Close() }()
			target := strings.ToLower(strings.TrimSpace(args[0]))
			u, err := e.st.R.GetUserByName(cmd.Context(), target)
			if err != nil {
				return cli.Codef(cli.ExitUsage, "usuario %s nao existe", args[0])
			}
			enr, err := e.svc.ResetTOTP(cmd.Context(), u.ID)
			if err != nil {
				return err
			}
			e.record(cmd, "user.totp_reset", map[string]any{"user_id": u.ID, "username": u.Username})
			out := cmd.OutOrStdout()
			if !*asJSON {
				fmt.Fprintf(out, "TOTP de %s redefinido.\n", u.Username)
			}
			printEnrollment(out, *asJSON, map[string]any{"user_id": u.ID, "username": u.Username, "totp": enr}, enr)
			return nil
		},
	}

	var roleInstance string
	role := &cobra.Command{
		Use:   "role <username> <owner|admin|moderator|viewer|none>",
		Short: "Define o papel do usuario (global ou com --instance)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			r := auth.RoleNone
			if args[1] != "none" {
				var err error
				if r, err = auth.ParseRole(args[1]); err != nil {
					return cli.WithCode(cli.ExitUsage, err)
				}
			}
			e, err := openAuth(cmd, load)
			if err != nil {
				return err
			}
			defer func() { _ = e.st.Close() }()
			u, err := e.st.R.GetUserByName(cmd.Context(), strings.ToLower(args[0]))
			if err != nil {
				return cli.Codef(cli.ExitUsage, "usuario %s nao existe", args[0])
			}
			if err := e.svc.SetRole(cmd.Context(), u.ID, roleInstance, r); err != nil {
				return err
			}
			e.record(cmd, "user.role", map[string]any{"user_id": u.ID, "role": r.String(), "instance": roleInstance})
			scope := "global"
			if roleInstance != "" {
				scope = roleInstance
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s: %s (%s)\n", u.Username, r, scope)
			return nil
		},
	}
	role.Flags().StringVar(&roleInstance, "instance", "", "slug da instancia (vazio = global)")

	var keyName, keyRole, keyInstance, keyExpires string
	createKey := &cobra.Command{
		Use:   "create-key",
		Short: "Cria uma API key (ord_sk_...). A key so aparece agora",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r, err := auth.ParseRole(keyRole)
			if err != nil {
				return cli.WithCode(cli.ExitUsage, err)
			}
			var ttl time.Duration
			if keyExpires != "" {
				if d, ok := strings.CutSuffix(keyExpires, "d"); ok {
					var n int
					if _, err := fmt.Sscanf(d, "%d", &n); err != nil || n <= 0 {
						return cli.Codef(cli.ExitUsage, "--expires invalido (ex.: 90d, 720h)")
					}
					ttl = time.Duration(n) * 24 * time.Hour
				} else if ttl, err = time.ParseDuration(keyExpires); err != nil || ttl <= 0 {
					return cli.Codef(cli.ExitUsage, "--expires invalido (ex.: 90d, 720h)")
				}
			}
			e, err := openAuth(cmd, load)
			if err != nil {
				return err
			}
			defer func() { _ = e.st.Close() }()
			owner, err := firstOwner(cmd, e)
			if err != nil {
				return err
			}
			k, err := e.svc.CreateAPIKey(cmd.Context(), owner, keyName, r, keyInstance, ttl)
			if err != nil {
				return err
			}
			e.record(cmd, "auth.create_key", map[string]any{"name": keyName, "role": keyRole, "prefix": k.Prefix, "instance": keyInstance, "expires": keyExpires})
			out := cmd.OutOrStdout()
			if *asJSON {
				return json.NewEncoder(out).Encode(k)
			}
			fmt.Fprintf(out, "API key %s (%s) criada. Guarde agora; ela nao sera mostrada de novo:\n%s\n", keyName, k.Role, k.Plain)
			return nil
		},
	}
	createKey.Flags().StringVar(&keyName, "name", "", "nome da key (ex.: ci)")
	createKey.Flags().StringVar(&keyRole, "role", "viewer", "admin, moderator ou viewer")
	createKey.Flags().StringVar(&keyInstance, "instance", "", "restringe a key a uma instancia")
	createKey.Flags().StringVar(&keyExpires, "expires", "", "validade (ex.: 90d); vazio = sem validade")

	a.AddCommand(initOwner, userAdd, userList, role, resetPassword, resetTOTP, createKey)
	return a
}

// authUserRow e o resumo seguro de usuario para 'ordd auth user-list' (sem hash nem segredo TOTP).
type authUserRow struct {
	ID            string            `json:"id"`
	Username      string            `json:"username"`
	GlobalRole    string            `json:"global_role"`
	InstanceRoles map[string]string `json:"instance_roles"`
	TOTP          string            `json:"totp"`
	HasTOTP       bool              `json:"has_totp"`
	Disabled      bool              `json:"disabled"`
	CreatedAt     string            `json:"created_at"`
}

func formatInstanceRoles(m map[string]string) string {
	if len(m) == 0 {
		return "-"
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%s", k, m[k]))
	}
	return strings.Join(parts, ", ")
}

// firstOwner e o usuario gravado em api_keys.created_by quando a key nasce no console local.
func firstOwner(cmd *cobra.Command, e *authEnv) (string, error) {
	users, err := e.st.R.ListUsers(cmd.Context())
	if err != nil {
		return "", err
	}
	for _, u := range users {
		if u.Disabled == 1 {
			continue
		}
		binds, _ := e.st.R.ListRoleBindings(cmd.Context(), u.ID)
		for _, b := range binds {
			if b.InstanceID == nil && b.Role == "owner" {
				return u.ID, nil
			}
		}
	}
	return "", cli.Codef(cli.ExitPrecondition, "nenhum Owner cadastrado: rode 'ordd auth init-owner' antes")
}
