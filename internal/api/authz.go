package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
)

// OTPHeader traz o codigo TOTP das acoes que exigem MFA (spec §3.4).
const OTPHeader = "X-Ord-OTP"

// Escopo de uma politica.
const (
	scopeAny      = iota // autenticado com algum papel em qualquer escopo
	scopeGlobal          // papel global
	scopeInstance        // papel na instancia do {id} da rota (ou global)
)

// policy e a regra de acesso de uma rota (spec §3.5). Rotas sem politica sao negadas.
type policy struct {
	role  auth.Role
	scope int
	mfa   bool
}

func global(r auth.Role) policy  { return policy{role: r, scope: scopeGlobal} }
func inst(r auth.Role) policy    { return policy{role: r, scope: scopeInstance} }
func (p policy) withMFA() policy { p.mfa = true; return p }

// anyRole libera quem tem qualquer papel em qualquer escopo.
var anyRole = policy{role: auth.RoleViewer, scope: scopeAny}

// policies mapeia o padrao do ServeMux para a regra. A matriz da spec §3.5 vira esta tabela; o
// teste TestEveryRouteHasPolicy garante que nenhuma rota nova fica de fora.
var policies = map[string]policy{
	"GET /v1/health":                                anyRole,
	"GET /v1/instances":                             anyRole, // filtrada por instancia
	"GET /v1/instances/{id}":                        inst(auth.RoleViewer),
	"POST /v1/instances/{id}/start":                 inst(auth.RoleModerator),
	"POST /v1/instances/{id}/stop":                  inst(auth.RoleModerator), // --force pede MFA no handler
	"POST /v1/instances/{id}/restart":               inst(auth.RoleModerator),
	"POST /v1/instances/{id}/relink":                inst(auth.RoleAdmin),
	"GET /v1/audit":                                 global(auth.RoleAdmin),
	"GET /v1/audit/verify":                          global(auth.RoleAdmin),
	"POST /v1/instances":                            global(auth.RoleOwner),
	"POST /v1/instances/migrate/omega/preview":      global(auth.RoleAdmin), // somente leitura da origem
	"POST /v1/instances/migrate/omega":              global(auth.RoleAdmin).withMFA(),
	"POST /v1/instances/{id}/deploy":                inst(auth.RoleAdmin),
	"DELETE /v1/instances/{id}":                     global(auth.RoleOwner).withMFA(),
	"GET /v1/jobs":                                  anyRole,
	"GET /v1/jobs/{id}":                             anyRole,
	"POST /v1/jobs/{id}/cancel":                     global(auth.RoleAdmin),
	"POST /v1/instances/{id}/mods":                  inst(auth.RoleAdmin),
	"PUT /v1/instances/{id}/mods":                   inst(auth.RoleAdmin),
	"DELETE /v1/instances/{id}/mods/{mod}":          inst(auth.RoleAdmin),
	"POST /v1/instances/{id}/mods/reorder":          inst(auth.RoleAdmin),
	"POST /v1/mods/check":                           global(auth.RoleAdmin), // consulta o Workshop sem baixar
	"POST /v1/mods/{mod}/update":                    global(auth.RoleAdmin), // enfileira download_mod sem reiniciar instancias
	"POST /v1/mods/update-pending":                  global(auth.RoleAdmin), // enfileira download_mod para pendentes no deposito
	"POST /v1/mods/{mod}/repair":                    global(auth.RoleAdmin), // revalida via SteamCMD e relinka instancias paradas
	"DELETE /v1/mods/{mod}":                         global(auth.RoleAdmin), // exclui mod sem instancias vinculadas do deposito
	"POST /v1/mods/delete-batch":                    global(auth.RoleAdmin), // exclui mods em lote do deposito (com confirmacao para vinculados)
	"POST /v1/instances/{id}/mods/check":            inst(auth.RoleModerator),
	"POST /v1/instances/{id}/mods/sync":             inst(auth.RoleAdmin), // baixa e reinicia
	"GET /v1/instances/{id}/updates/precheck":       inst(auth.RoleAdmin), // pre-checagem antes de apply_update/deploy
	"GET /v1/updates/schedule":                      anyRole,              // leitura do agendamento na tela Fila SteamCMD
	"PUT /v1/updates/schedule":                      global(auth.RoleAdmin),
	"POST /v1/updates/check":                        global(auth.RoleAdmin),
	"POST /v1/instances/{id}/mods/{mod}/pin":        inst(auth.RoleAdmin),
	"DELETE /v1/instances/{id}/mods/{mod}/pin":      inst(auth.RoleAdmin),
	"GET /v1/mods/{mod}/versions":                   anyRole,
	"POST /v1/mods/local":                           global(auth.RoleAdmin),
	"POST /v1/steam/auth":                           global(auth.RoleOwner),
	"GET /v1/depot":                                 anyRole,
	"GET /v1/workshop/{ref}/collection":             anyRole,
	"POST /v1/depot/gc":                             global(auth.RoleAdmin),
	"POST /v1/instances/{id}/backups":               inst(auth.RoleAdmin),
	"GET /v1/instances/{id}/backups":                inst(auth.RoleViewer),
	"POST /v1/instances/{id}/backups/{bid}/restore": inst(auth.RoleAdmin).withMFA(),
	"POST /v1/instances/{id}/wipe":                  inst(auth.RoleAdmin).withMFA(),
	"POST /v1/instances/{id}/wipe-undo":             inst(auth.RoleAdmin).withMFA(),
	"POST /v1/instances/{id}/cleanup":               inst(auth.RoleAdmin),
	"GET /v1/instances/{id}/wipes":                  inst(auth.RoleViewer),
	"GET /v1/instances/{id}/players":                inst(auth.RoleViewer), // IP e GUID so para Moderator+
	"GET /v1/instances/{id}/config":                 inst(auth.RoleViewer), // senhas sempre mascaradas
	"POST /v1/instances/{id}/config":                inst(auth.RoleAdmin),  // chaves de senha pedem MFA no handler
	"GET /v1/instances/{id}/missions":               inst(auth.RoleViewer),
	"PUT /v1/instances/{id}/config/mission":         inst(auth.RoleAdmin).withMFA(),
	"GET /v1/instances/{id}/config/history":         inst(auth.RoleViewer),
	"GET /v1/instances/{id}/config/diff":            inst(auth.RoleViewer),
	"POST /v1/instances/{id}/config/restore":        inst(auth.RoleAdmin),
	"POST /v1/instances/{id}/rcon":                  inst(auth.RoleModerator),
	"GET /v1/instances/{id}/logs":                   inst(auth.RoleViewer),
	"GET /v1/instances/{id}/logs/files":             inst(auth.RoleViewer),
	// [F3] editor de conteudo (spec §3.5)
	"GET /v1/instances/{id}/content":                                 inst(auth.RoleViewer),
	"DELETE /v1/instances/{id}/content":                              inst(auth.RoleAdmin),
	"GET /v1/instances/{id}/content/file":                            inst(auth.RoleViewer),
	"PUT /v1/instances/{id}/content/file":                            inst(auth.RoleAdmin),
	"DELETE /v1/instances/{id}/content/file":                         inst(auth.RoleAdmin),
	"GET /v1/instances/{id}/content/validate":                        inst(auth.RoleViewer),
	"POST /v1/instances/{id}/content/validate/defer":                 inst(auth.RoleAdmin),
	"POST /v1/instances/{id}/content/validate/undefer":               inst(auth.RoleAdmin),
	"DELETE /v1/instances/{id}/content/validate/defer/{fingerprint}": inst(auth.RoleAdmin),
	"GET /v1/instances/{id}/content/health":                          inst(auth.RoleViewer),
	"GET /v1/instances/{id}/content/definitions":                     inst(auth.RoleViewer),
	"GET /v1/instances/{id}/content/definitions/usages":              inst(auth.RoleViewer),
	"POST /v1/instances/{id}/content/definitions/add":                inst(auth.RoleAdmin),
	"POST /v1/instances/{id}/content/definitions/rename":             inst(auth.RoleAdmin),
	"POST /v1/instances/{id}/content/definitions/delete":             inst(auth.RoleAdmin),
	"GET /v1/instances/{id}/content/economy-core":                    inst(auth.RoleViewer),
	"POST /v1/instances/{id}/content/economy-core/ce":                inst(auth.RoleAdmin),
	"POST /v1/instances/{id}/content/economy-core/rootclasses":       inst(auth.RoleAdmin),
	"POST /v1/instances/{id}/content/economy-core/split":             inst(auth.RoleAdmin),
	"POST /v1/instances/{id}/content/economy-core/mod-types":         inst(auth.RoleAdmin),
	"GET /v1/instances/{id}/content/configs":                         inst(auth.RoleViewer),
	"GET /v1/instances/{id}/content/configs/file":                    inst(auth.RoleViewer),
	"PUT /v1/instances/{id}/content/configs/file":                    inst(auth.RoleAdmin),
	"GET /v1/instances/{id}/content/territories":                     inst(auth.RoleViewer),
	"POST /v1/instances/{id}/content/territories/zone":               inst(auth.RoleAdmin),
	"POST /v1/instances/{id}/content/publish":                        inst(auth.RoleAdmin),
	"GET /v1/instances/{id}/content/diff":                            inst(auth.RoleViewer),
	"GET /v1/instances/{id}/content/history":                         inst(auth.RoleViewer),
	"POST /v1/instances/{id}/content/revert":                         inst(auth.RoleAdmin),
	"POST /v1/instances/{id}/content/fix":                            inst(auth.RoleAdmin),
	"GET /v1/instances/{id}/content/catalog":                         inst(auth.RoleViewer),
	"GET /v1/instances/{id}/content/types":                           inst(auth.RoleViewer),
	"PATCH /v1/instances/{id}/content/types":                         inst(auth.RoleAdmin),
	"GET /v1/instances/{id}/content/xml":                             inst(auth.RoleViewer),
	"POST /v1/instances/{id}/content/xml":                            inst(auth.RoleAdmin),
	"GET /v1/instances/{id}/content/json":                            inst(auth.RoleViewer),
	"POST /v1/instances/{id}/content/json":                           inst(auth.RoleAdmin),
	"GET /v1/instances/{id}/content/map":                             inst(auth.RoleViewer),
	"GET /v1/maps/{map}":                                             anyRole,
	"PUT /v1/maps/{map}":                                             global(auth.RoleAdmin),
	"GET /v1/maps/{map}/image":                                       anyRole,
	"PUT /v1/maps/{map}/image":                                       global(auth.RoleAdmin),
	// identidade e acesso: so Owner
	"GET /v1/auth/users":                 global(auth.RoleOwner),
	"POST /v1/auth/users":                global(auth.RoleOwner).withMFA(),
	"POST /v1/auth/users/{uid}/roles":    global(auth.RoleOwner), // papel >= admin pede MFA no handler
	"POST /v1/auth/users/{uid}/disabled": global(auth.RoleOwner),
	"POST /v1/auth/users/{uid}/password": global(auth.RoleOwner).withMFA(),
	"POST /v1/auth/users/{uid}/totp":     global(auth.RoleOwner).withMFA(),
	"GET /v1/auth/keys":                  global(auth.RoleOwner),
	"POST /v1/auth/keys":                 global(auth.RoleOwner).withMFA(),
	"DELETE /v1/auth/keys/{kid}":         global(auth.RoleOwner),
	// [F2 / CR-001] servico do daemon e subsistemas (spec §3.5, §12.9)
	"GET /v1/service/status":                   global(auth.RoleAdmin),
	"GET /v1/service/config":                   global(auth.RoleAdmin),
	"PUT /v1/service/config":                   global(auth.RoleOwner),
	"POST /v1/service/restart":                 global(auth.RoleOwner).withMFA(),
	"POST /v1/service/stop":                    global(auth.RoleOwner).withMFA(),
	"POST /v1/service/subsystems/{name}/start": global(auth.RoleOwner),
	"POST /v1/service/subsystems/{name}/stop":  global(auth.RoleOwner), // liveness pede MFA no handler
}

type principalKey struct{}

func withPrincipal(ctx context.Context, p auth.Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// principalOf devolve quem fez a requisicao. Sem principal no contexto (pipe local), e o Owner
// local identificado pelo X-Ord-Actor (spec §3.4).
func principalOf(r *http.Request) auth.Principal {
	if p, ok := r.Context().Value(principalKey{}).(auth.Principal); ok {
		return p
	}
	actor := r.Header.Get(ActorHeader)
	if actor == "" {
		actor = "desconhecido"
	}
	return auth.Local(actor)
}

// instanceFromPath extrai o {id} de /v1/instances/{id}/... (o ServeMux so preenche PathValue
// depois de despachar, e a autorizacao acontece antes).
func instanceFromPath(pattern, path string) string {
	_, pat, _ := strings.Cut(pattern, " ")
	if !strings.HasPrefix(pat, "/v1/instances/{id}") {
		return ""
	}
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(parts) < 3 {
		return ""
	}
	return parts[2]
}

// authorize aplica a politica da rota ao principal. Devolve o erro a responder (nil = liberado).
func (s *Server) authorize(r *http.Request, p auth.Principal, pattern string) error {
	pol, ok := policies[pattern]
	if !ok {
		return cli.WithCode(cli.ExitAuth, errors.New("rota sem politica de acesso"))
	}
	var have auth.Role
	switch pol.scope {
	case scopeAny:
		have = p.MaxRole()
	case scopeGlobal:
		have = p.Global
	case scopeInstance:
		have = p.RoleFor(instanceFromPath(pattern, r.URL.Path))
	}
	if have < pol.role {
		return cli.Codef(cli.ExitAuth, "permissao insuficiente: exige %s", pol.role)
	}
	if pol.mfa {
		return s.stepUp(r, p)
	}
	return nil
}

// stepUp exige o codigo TOTP em acesso remoto. O pipe local (Owner do SO) nao pede MFA; API keys
// nao tem TOTP e por isso nunca executam acoes com MFA.
func (s *Server) stepUp(r *http.Request, p auth.Principal) error {
	switch p.Kind {
	case auth.KindLocal:
		return nil
	case auth.KindAPIKey:
		return cli.Codef(cli.ExitAuth, "esta acao exige MFA e nao pode ser feita com API key")
	}
	if !p.HasTOTP {
		return cli.Codef(cli.ExitAuth, "esta acao exige MFA: configure o TOTP do usuario")
	}
	code := r.Header.Get(OTPHeader)
	if code == "" {
		return cli.WithCode(cli.ExitAuth, auth.ErrMFARequired)
	}
	return s.Auth.VerifyOTP(r.Context(), p.ID, code)
}
