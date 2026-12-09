package api

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
)

// RefreshCookie guarda o refresh token como cookie de sessao (HttpOnly, SameSite=Strict,
// Path=/api/auth, Secure em HTTPS, sem Max-Age/Expires persistente).
const RefreshCookie = "ord_refresh"

// RemoteHandler e a API HTTP [F2]: /api/auth/* (sessao) e /v1/* com autenticacao e RBAC.
// As rotas /v1 sao as mesmas do pipe local.
func (s *Server) RemoteHandler() http.Handler {
	inner := s.mux()
	root := http.NewServeMux()
	root.HandleFunc("POST /api/auth/login", s.login)
	root.HandleFunc("POST /api/auth/refresh", s.refreshSession)
	root.HandleFunc("POST /api/auth/logout", s.logout)
	root.Handle("GET /api/auth/me", s.authenticated(http.HandlerFunc(s.me)))
	root.Handle("POST /api/auth/password", s.authenticated(http.HandlerFunc(s.changeOwnPassword)))
	root.Handle("POST /api/auth/totp", s.authenticated(http.HandlerFunc(s.enrollOwnTOTP)))
	root.Handle("POST /api/auth/totp/confirm", s.authenticated(http.HandlerFunc(s.confirmOwnTOTP)))
	root.HandleFunc("GET /api/events", s.eventsWS)
	root.HandleFunc("GET /api/instances/{id}/console/ws", s.consoleWS)
	root.HandleFunc("GET /api/steamcmd/console/ws", s.steamcmdConsoleWS)
	root.Handle("/v1/", s.guard(inner))
	root.Handle("/", s.spa())
	return s.secure(root)
}

// Cabecalhos e modos de proxy confiavel (ORD_TRUSTED_PROXY).
const (
	CFConnectingIPHeader   = "CF-Connecting-IP"
	XForwardedForHeader    = "X-Forwarded-For"
	TrustedProxyNone       = "none"
	TrustedProxyCloudflare = "cloudflare"
	TrustedProxyXFF        = "xff"
)

// peerAddr extrai o host da conexao direta (r.RemoteAddr) e, quando for um IP valido,
// devolve o endereco normalizado (IPv4-mapped IPv6 desmapeado e sem zona de interface).
func peerAddr(r *http.Request) (netip.Addr, string) {
	if r == nil {
		return netip.Addr{}, ""
	}
	raw := strings.TrimSpace(r.RemoteAddr)
	if raw == "" {
		return netip.Addr{}, ""
	}
	host, _, err := net.SplitHostPort(raw)
	if err != nil {
		host = raw
		if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
			host = host[1 : len(host)-1]
		}
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, host
	}
	clean := addr.Unmap().WithZone("")
	return clean, clean.String()
}

func isLoopbackAddr(addr netip.Addr) bool {
	return addr.IsValid() && addr.IsLoopback()
}

// isLoopbackPeer informa se a conexao TCP veio do proprio host (proxy/tunel local confiavel).
func isLoopbackPeer(r *http.Request) bool {
	addr, _ := peerAddr(r)
	return isLoopbackAddr(addr)
}

func parseStrictIP(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	addr, err := netip.ParseAddr(raw)
	if err != nil || addr.Zone() != "" {
		return "", false
	}
	clean := addr.Unmap()
	if !clean.IsValid() || clean.IsUnspecified() {
		return "", false
	}
	return clean.String(), true
}

// parseCFConnectingIP valida e normaliza CF-Connecting-IP. Rejeita cabecalhos vazios, multiplos
// valores, listas com virgula, portas, zonas IPv6 ou enderecos nao especificados (0.0.0.0 / ::).
func parseCFConnectingIP(h http.Header) (string, bool) {
	if len(h) == 0 {
		return "", false
	}
	var raw string
	count := 0
	for k, vals := range h {
		if !strings.EqualFold(k, CFConnectingIPHeader) {
			continue
		}
		for _, v := range vals {
			count++
			if count > 1 {
				return "", false
			}
			raw = v
		}
	}
	if count != 1 {
		return "", false
	}
	return parseStrictIP(raw)
}

// parseXForwardedFor extrai o primeiro IP valido de X-Forwarded-For (validacao estrita via
// netip.ParseAddr, sem zona e sem enderecos nao especificados).
func parseXForwardedFor(h http.Header) (string, bool) {
	if len(h) == 0 {
		return "", false
	}
	// Prioriza a chave canonica (ordem deterministica), depois chaves nao canonicas em testes.
	var vals []string
	if canon, ok := h[XForwardedForHeader]; ok {
		vals = append(vals, canon...)
	}
	for k, vs := range h {
		if k != XForwardedForHeader && strings.EqualFold(k, XForwardedForHeader) {
			vals = append(vals, vs...)
		}
	}
	for _, v := range vals {
		for _, part := range strings.Split(v, ",") {
			if ip, ok := parseStrictIP(part); ok {
				return ip, true
			}
		}
	}
	return "", false
}

// isHTTPS informa se a requisicao chegou por HTTPS (TLS direto ou atras de proxy/tunel local
// confiavel anunciando X-Forwarded-Proto: https).
func isHTTPS(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	if !isLoopbackPeer(r) {
		return false
	}
	if xfp := r.Header.Get("X-Forwarded-Proto"); xfp != "" {
		parts := strings.Split(xfp, ",")
		return strings.EqualFold(strings.TrimSpace(parts[len(parts)-1]), "https")
	}
	return false
}

// ClientIPWithProxy resolve o IP real do cliente segundo o modo configurado em ORD_TRUSTED_PROXY:
//   - "none" (padrao): ignora cabecalhos de proxy e usa sempre r.RemoteAddr;
//   - "cloudflare": aceita CF-Connecting-IP apenas quando r.RemoteAddr e loopback (127.0.0.1 / ::1);
//   - "xff": aceita o primeiro IP valido de X-Forwarded-For apenas quando r.RemoteAddr e loopback.
func ClientIPWithProxy(r *http.Request, mode string) string {
	peer, host := peerAddr(r)
	if !isLoopbackAddr(peer) {
		return host
	}
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case TrustedProxyCloudflare:
		if cf, ok := parseCFConnectingIP(r.Header); ok {
			return cf
		}
	case TrustedProxyXFF:
		if xff, ok := parseXForwardedFor(r.Header); ok {
			return xff
		}
	}
	return host
}

// ClientIP resolve o IP real do cliente no modo seguro padrao ("none"), usando r.RemoteAddr.
func ClientIP(r *http.Request) string {
	return ClientIPWithProxy(r, TrustedProxyNone)
}

func (s *Server) trustedProxyMode() string {
	switch strings.ToLower(strings.TrimSpace(s.TrustedProxy)) {
	case TrustedProxyCloudflare:
		return TrustedProxyCloudflare
	case TrustedProxyXFF:
		return TrustedProxyXFF
	default:
		return TrustedProxyNone
	}
}

func (s *Server) clientIP(r *http.Request) string {
	return ClientIPWithProxy(r, s.trustedProxyMode())
}

// secure acrescenta cabecalhos de seguranca e o CORS de desenvolvimento (ORD_CORS_ORIGINS).
func (s *Server) secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/v1/") {
			h.Set("Cache-Control", "no-store")
		}
		if r.TLS != nil {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		if origin := r.Header.Get("Origin"); origin != "" && slices.Contains(s.CORSOrigins, origin) {
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Access-Control-Allow-Credentials", "true")
			h.Set("Vary", "Origin")
			if r.Method == http.MethodOptions {
				h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE")
				h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, If-Match, "+OTPHeader)
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// sameOrigin protege os endpoints de cookie: com Origin presente, ele precisa ser o proprio host
// (ou uma origem de desenvolvimento permitida).
func (s *Server) sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	if slices.Contains(s.CORSOrigins, origin) {
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && u.Host == r.Host
}

// authenticated exige um Bearer valido e poe o principal no contexto.
func (s *Server) authenticated(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.Auth == nil {
			writeErr(w, cli.Codef(cli.ExitError, "autenticacao indisponivel"))
			return
		}
		p, err := s.Auth.Authenticate(r.Context(), r.Header.Get("Authorization"), s.clientIP(r))
		if err != nil {
			writeErr(w, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(withPrincipal(r.Context(), p)))
	})
}

// guard autentica, resolve a rota e aplica a politica antes de despachar.
func (s *Server) guard(inner *http.ServeMux) http.Handler {
	return s.authenticated(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := principalOf(r)
		_, pattern := inner.Handler(r)
		if pattern != "" {
			if err := s.authorize(r, p, pattern); err != nil {
				s.recordDenied(r, instanceFromPath(pattern, r.URL.Path), pattern, err)
				writeErr(w, err)
				return
			}
		}
		inner.ServeHTTP(w, r)
	}))
}

func (s *Server) recordDenied(r *http.Request, id, what string, err error) {
	s.recordResult(r, id, "access.denied", audit.ResultDenied, map[string]any{"route": what, "error": err.Error()})
}

// ---------- sessao ----------

// LoginRequest e o corpo de POST /api/auth/login.
type LoginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *Server) setRefreshCookie(w http.ResponseWriter, r *http.Request, value string) {
	//nolint:gosec // G124: Secure segue isHTTPS(r) (TLS direto ou X-Forwarded-Proto: https de proxy local confiavel)
	c := &http.Cookie{
		Name:     RefreshCookie,
		Value:    value,
		Path:     "/api/auth",
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteStrictMode,
	}
	if value == "" {
		c.MaxAge = -1
		c.Expires = time.Unix(0, 0).UTC()
	}
	http.SetCookie(w, c)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if s.Auth == nil {
		writeErr(w, cli.Codef(cli.ExitError, "autenticacao indisponivel"))
		return
	}
	var req LoginRequest
	if !decode(w, r, &req) {
		return
	}
	ip := s.clientIP(r)
	sess, err := s.Auth.Login(r.Context(), req.Username, req.Password, ip)
	actor := auth.Principal{Kind: auth.KindUser, ID: sess.UserID, Name: strings.ToLower(strings.TrimSpace(req.Username)), IP: ip}
	r = r.WithContext(withPrincipal(r.Context(), actor))
	if err != nil {
		s.recordResult(r, "", "auth.login", audit.ResultFailure, nil)
		writeErr(w, err)
		return
	}
	s.record(r, "", "auth.login", nil, nil)
	s.setRefreshCookie(w, r, sess.RefreshToken)
	writeJSON(w, http.StatusOK, sess)
}

func (s *Server) refreshSession(w http.ResponseWriter, r *http.Request) {
	if s.Auth == nil || !s.sameOrigin(r) {
		writeErr(w, cli.Codef(cli.ExitAuth, "origem nao permitida"))
		return
	}
	c, err := r.Cookie(RefreshCookie)
	token := ""
	if err == nil {
		token = c.Value
	}
	sess, err := s.Auth.Refresh(r.Context(), token)
	if err != nil {
		s.setRefreshCookie(w, r, "")
		writeErr(w, err)
		return
	}
	s.setRefreshCookie(w, r, sess.RefreshToken)
	writeJSON(w, http.StatusOK, sess)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if s.Auth == nil || !s.sameOrigin(r) {
		writeErr(w, cli.Codef(cli.ExitAuth, "origem nao permitida"))
		return
	}
	if c, err := r.Cookie(RefreshCookie); err == nil && c.Value != "" {
		if err := s.Auth.Logout(r.Context(), c.Value); err != nil {
			s.setRefreshCookie(w, r, "")
			writeErr(w, err)
			return
		}
	}
	s.setRefreshCookie(w, r, "")
	w.WriteHeader(http.StatusNoContent)
}

// Me descreve o usuario logado e seus papeis (o menu da web usa para esconder telas).
type Me struct {
	Kind      string            `json:"kind"`
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	HasTOTP   bool              `json:"has_totp"`
	Global    string            `json:"global_role"`
	MaxRole   string            `json:"max_role"`
	Instances map[string]string `json:"instance_roles"`
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	p := principalOf(r)
	out := Me{Kind: p.Kind, ID: p.ID, Name: p.Name, HasTOTP: p.HasTOTP, Global: p.Global.String(), MaxRole: p.MaxRole().String(), Instances: map[string]string{}}
	for id, role := range p.Instance {
		out.Instances[id] = role.String()
	}
	writeJSON(w, http.StatusOK, out)
}

// PasswordChange e o corpo da troca de senha.
type PasswordChange struct {
	Current  string `json:"current_password,omitempty"`
	Password string `json:"password"`
}

func (s *Server) changeOwnPassword(w http.ResponseWriter, r *http.Request) {
	p := principalOf(r)
	if p.Kind != auth.KindUser {
		writeErr(w, cli.Codef(cli.ExitAuth, "so usuarios trocam a propria senha"))
		return
	}
	var req PasswordChange
	if !decode(w, r, &req) {
		return
	}
	if _, err := s.Auth.CheckPassword(r.Context(), p.Name, req.Current, p.IP); err != nil {
		if errors.Is(err, auth.ErrRateLimited) || errors.Is(err, auth.ErrAuthBusy) {
			writeErr(w, err)
			return
		}
		writeErr(w, cli.Codef(cli.ExitAuth, "senha atual incorreta"))
		return
	}
	err := s.Auth.SetPassword(r.Context(), p.ID, req.Password)
	s.record(r, "", "auth.password_change", err, nil)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.setRefreshCookie(w, r, "")
	w.WriteHeader(http.StatusNoContent)
}

// TOTPEnrollRequest inicia o enrolamento TOTP em duas etapas (exige senha atual).
type TOTPEnrollRequest struct {
	CurrentPassword string `json:"current_password"`
}

// TOTPConfirmRequest confirma o enrolamento TOTP pendente com 1 codigo valido.
type TOTPConfirmRequest struct {
	Code string `json:"code"`
}

// enrollOwnTOTP inicia o enrolamento TOTP do proprio usuario (etapa 1: exige senha atual e gera
// segredo pendente sem ativar). Trocar um TOTP ja ativo exige tambem o codigo TOTP atual.
func (s *Server) enrollOwnTOTP(w http.ResponseWriter, r *http.Request) {
	p := principalOf(r)
	if p.Kind != auth.KindUser {
		writeErr(w, cli.Codef(cli.ExitAuth, "so usuarios tem TOTP"))
		return
	}
	var req TOTPEnrollRequest
	if !decode(w, r, &req) {
		return
	}
	if req.CurrentPassword == "" {
		writeErr(w, cli.Codef(cli.ExitUsage, "senha atual obrigatoria"))
		return
	}
	if p.HasTOTP {
		if err := s.stepUp(r, p); err != nil {
			writeErr(w, err)
			return
		}
	}
	enr, err := s.Auth.EnrollTOTP(r.Context(), p.ID, req.CurrentPassword, p.IP)
	s.record(r, "", "auth.totp_enroll", err, nil)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, enr)
}

// confirmOwnTOTP conclui o enrolamento TOTP do proprio usuario (etapa 2: ativa o segredo pendente
// somente apos validar 1 codigo TOTP gerado por ele).
func (s *Server) confirmOwnTOTP(w http.ResponseWriter, r *http.Request) {
	p := principalOf(r)
	if p.Kind != auth.KindUser {
		writeErr(w, cli.Codef(cli.ExitAuth, "so usuarios tem TOTP"))
		return
	}
	var req TOTPConfirmRequest
	if !decode(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Code) == "" {
		writeErr(w, cli.Codef(cli.ExitUsage, "codigo TOTP obrigatorio"))
		return
	}
	err := s.Auth.ConfirmTOTP(r.Context(), p.ID, req.Code)
	s.record(r, "", "auth.totp_confirm", err, nil)
	if err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// parseTTL aceita duracoes do Go e dias ("90d").
func parseTTL(s string) (time.Duration, error) {
	if s == "" {
		return 0, nil
	}
	if d, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(d)
		if err != nil || n <= 0 {
			return 0, errors.New("validade invalida")
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, errors.New("validade invalida")
	}
	return d, nil
}
