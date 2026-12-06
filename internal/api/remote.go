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
	root.HandleFunc("GET /api/events", s.eventsWS)
	root.HandleFunc("GET /api/instances/{id}/console/ws", s.consoleWS)
	root.HandleFunc("GET /api/steamcmd/console/ws", s.steamcmdConsoleWS)
	root.Handle("/v1/", s.guard(inner))
	root.Handle("/", s.spa())
	return s.secure(root)
}

// CFConnectingIPHeader e o cabecalho enviado pelo Cloudflare Tunnel com o IP real do cliente.
const CFConnectingIPHeader = "CF-Connecting-IP"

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

// ClientIP resolve o IP real do cliente. Somente quando a conexao direta (r.RemoteAddr) vem de
// loopback confiavel (127.0.0.1 / ::1) e CF-Connecting-IP contem um IP valido devolve esse IP
// normalizado; caso contrario, faz fallback seguro para o host de r.RemoteAddr.
func ClientIP(r *http.Request) string {
	peer, host := peerAddr(r)
	if isLoopbackAddr(peer) {
		if cf, ok := parseCFConnectingIP(r.Header); ok {
			return cf
		}
	}
	return host
}

func clientIP(r *http.Request) string {
	return ClientIP(r)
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
				h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, "+OTPHeader)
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
		p, err := s.Auth.Authenticate(r.Context(), r.Header.Get("Authorization"), clientIP(r))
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
	ip := clientIP(r)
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

// enrollOwnTOTP cria o TOTP do proprio usuario. Trocar um TOTP existente exige o codigo atual.
func (s *Server) enrollOwnTOTP(w http.ResponseWriter, r *http.Request) {
	p := principalOf(r)
	if p.Kind != auth.KindUser {
		writeErr(w, cli.Codef(cli.ExitAuth, "so usuarios tem TOTP"))
		return
	}
	if p.HasTOTP {
		if err := s.stepUp(r, p); err != nil {
			writeErr(w, err)
			return
		}
	}
	enr, err := s.Auth.EnrollTOTP(r.Context(), p.ID)
	s.record(r, "", "auth.totp_enroll", err, nil)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, enr)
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
