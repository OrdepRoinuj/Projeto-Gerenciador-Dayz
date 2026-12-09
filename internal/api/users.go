package api

import (
	"net/http"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
)

// UserView e um usuario na listagem (sem hash nem segredo TOTP).
type UserView struct {
	ID          string     `json:"id"`
	Username    string     `json:"username"`
	Disabled    bool       `json:"disabled"`
	HasTOTP     bool       `json:"has_totp"`
	CreatedAt   int64      `json:"created_at"`
	LastLoginAt *int64     `json:"last_login_at"`
	Roles       []RoleView `json:"roles"`
}

// RoleView e um papel num escopo (instance_id vazio = global).
type RoleView struct {
	InstanceID string `json:"instance_id,omitempty"`
	Role       string `json:"role"`
}

// UserCreate e o corpo de POST /v1/auth/users.
type UserCreate struct {
	Username string `json:"username"`
	Password string `json:"password"`
	TOTP     bool   `json:"totp"`
}

// UserCreated devolve o usuario e, com TOTP, o segredo (mostrado uma unica vez).
type UserCreated struct {
	User       UserView         `json:"user"`
	Enrollment *auth.Enrollment `json:"totp,omitempty"`
}

// RoleSet e o corpo de POST /v1/auth/users/{uid}/roles. Role "none" remove o papel.
type RoleSet struct {
	InstanceID string `json:"instance_id"`
	Role       string `json:"role"`
}

// DisabledSet e o corpo de POST /v1/auth/users/{uid}/disabled.
type DisabledSet struct {
	Disabled bool `json:"disabled"`
}

// KeyCreate e o corpo de POST /v1/auth/keys.
type KeyCreate struct {
	Name       string `json:"name"`
	Role       string `json:"role"`
	InstanceID string `json:"instance_id"`
	ExpiresIn  string `json:"expires_in"` // ex.: 90d, 720h; vazio = sem validade
}

// KeyView e uma API key na listagem (sem o hash).
type KeyView struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Prefix     string  `json:"prefix"`
	Role       string  `json:"role"`
	InstanceID *string `json:"instance_id"`
	CreatedBy  string  `json:"created_by"`
	CreatedAt  int64   `json:"created_at"`
	ExpiresAt  *int64  `json:"expires_at"`
	RevokedAt  *int64  `json:"revoked_at"`
	LastUsedAt *int64  `json:"last_used_at"`
}

func (s *Server) routesUsers(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/auth/users", s.listUsers)
	mux.HandleFunc("POST /v1/auth/users", s.createUser)
	mux.HandleFunc("POST /v1/auth/users/{uid}/roles", s.setUserRole)
	mux.HandleFunc("POST /v1/auth/users/{uid}/disabled", s.setUserDisabled)
	mux.HandleFunc("POST /v1/auth/users/{uid}/password", s.resetUserPassword)
	mux.HandleFunc("POST /v1/auth/users/{uid}/totp", s.resetUserTOTP)
	mux.HandleFunc("GET /v1/auth/keys", s.listKeys)
	mux.HandleFunc("POST /v1/auth/keys", s.createKey)
	mux.HandleFunc("DELETE /v1/auth/keys/{kid}", s.revokeKey)
}

func (s *Server) authOrErr(w http.ResponseWriter) bool {
	if s.Auth == nil {
		writeErr(w, cli.Codef(cli.ExitError, "autenticacao indisponivel (ORD_JWT_SECRET)"))
		return false
	}
	return true
}

func (s *Server) userView(r *http.Request, id string) (UserView, error) {
	u, err := s.Store.R.GetUser(r.Context(), id)
	if err != nil {
		return UserView{}, cli.Codef(cli.ExitUsage, "usuario %s nao existe", id)
	}
	binds, err := s.Store.R.ListRoleBindings(r.Context(), id)
	if err != nil {
		return UserView{}, err
	}
	v := UserView{ID: u.ID, Username: u.Username, Disabled: u.Disabled == 1, HasTOTP: u.TotpSecretEnc != nil,
		CreatedAt: u.CreatedAt, LastLoginAt: u.LastLoginAt, Roles: []RoleView{}}
	for _, b := range binds {
		rv := RoleView{Role: b.Role}
		if b.InstanceID != nil {
			rv.InstanceID = *b.InstanceID
		}
		v.Roles = append(v.Roles, rv)
	}
	return v, nil
}

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.Store.R.ListUsers(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	out := make([]UserView, 0, len(users))
	for _, u := range users {
		v, err := s.userView(r, u.ID)
		if err != nil {
			writeErr(w, err)
			return
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request) {
	var req UserCreate
	if !s.authOrErr(w) || !decode(w, r, &req) {
		return
	}
	u, enr, err := s.Auth.CreateUser(s.opCtx(), req.Username, req.Password, req.TOTP)
	s.record(r, "", "user.create", err, map[string]any{"username": req.Username, "totp": req.TOTP})
	if err != nil {
		writeErr(w, err)
		return
	}
	v, _ := s.userView(r, u.ID)
	out := UserCreated{User: v}
	if req.TOTP {
		out.Enrollment = &enr
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) setUserRole(w http.ResponseWriter, r *http.Request) {
	var req RoleSet
	if !s.authOrErr(w) || !decode(w, r, &req) {
		return
	}
	uid := r.PathValue("uid")
	role := auth.RoleNone
	if req.Role != "none" && req.Role != "" {
		var err error
		if role, err = auth.ParseRole(req.Role); err != nil {
			writeErr(w, cli.WithCode(cli.ExitUsage, err))
			return
		}
	}
	if role >= auth.RoleAdmin {
		if err := s.stepUp(r, principalOf(r)); err != nil {
			s.recordDenied(r, req.InstanceID, "POST /v1/auth/users/{uid}/roles", err)
			writeErr(w, err)
			return
		}
	}
	err := s.Auth.SetRole(s.opCtx(), uid, req.InstanceID, role)
	s.record(r, req.InstanceID, "user.role", err, map[string]any{"user_id": uid, "role": role.String()})
	if err != nil {
		writeErr(w, err)
		return
	}
	v, _ := s.userView(r, uid)
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) setUserDisabled(w http.ResponseWriter, r *http.Request) {
	var req DisabledSet
	if !s.authOrErr(w) || !decode(w, r, &req) {
		return
	}
	uid := r.PathValue("uid")
	err := s.Auth.SetDisabled(s.opCtx(), uid, req.Disabled)
	s.record(r, "", "user.disabled", err, map[string]any{"user_id": uid, "disabled": req.Disabled})
	if err != nil {
		writeErr(w, err)
		return
	}
	v, _ := s.userView(r, uid)
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) resetUserPassword(w http.ResponseWriter, r *http.Request) {
	var req PasswordChange
	if !s.authOrErr(w) || !decode(w, r, &req) {
		return
	}
	uid := r.PathValue("uid")
	err := s.Auth.SetPassword(s.opCtx(), uid, req.Password)
	s.record(r, "", "user.password_reset", err, map[string]any{"user_id": uid})
	if err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) resetUserTOTP(w http.ResponseWriter, r *http.Request) {
	if !s.authOrErr(w) {
		return
	}
	uid := r.PathValue("uid")
	enr, err := s.Auth.ResetTOTP(s.opCtx(), uid)
	s.record(r, "", "user.totp_reset", err, map[string]any{"user_id": uid})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, enr)
}

func (s *Server) listKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := s.Store.R.ListAPIKeys(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	out := make([]KeyView, 0, len(keys))
	for _, k := range keys {
		out = append(out, KeyView{ID: k.ID, Name: k.Name, Prefix: "ord_sk_" + k.KeyPrefix, Role: k.Role, InstanceID: k.InstanceID,
			CreatedBy: k.CreatedBy, CreatedAt: k.CreatedAt, ExpiresAt: k.ExpiresAt, RevokedAt: k.RevokedAt, LastUsedAt: k.LastUsedAt})
	}
	writeJSON(w, http.StatusOK, out)
}

// keyCreator e o usuario gravado em api_keys.created_by. No pipe local nao ha usuario: usa o
// primeiro Owner global ativo.
func (s *Server) keyCreator(r *http.Request) (string, error) {
	p := principalOf(r)
	if p.Kind == auth.KindUser {
		return p.ID, nil
	}
	users, err := s.Store.R.ListUsers(r.Context())
	if err != nil {
		return "", err
	}
	for _, u := range users {
		if u.Disabled == 1 {
			continue
		}
		binds, _ := s.Store.R.ListRoleBindings(r.Context(), u.ID)
		for _, b := range binds {
			if b.InstanceID == nil && b.Role == "owner" {
				return u.ID, nil
			}
		}
	}
	return "", cli.Codef(cli.ExitPrecondition, "nenhum Owner cadastrado: rode 'ordd auth init-owner'")
}

func (s *Server) createKey(w http.ResponseWriter, r *http.Request) {
	var req KeyCreate
	if !s.authOrErr(w) || !decode(w, r, &req) {
		return
	}
	role, err := auth.ParseRole(req.Role)
	if err != nil {
		writeErr(w, cli.WithCode(cli.ExitUsage, err))
		return
	}
	ttl, err := parseTTL(req.ExpiresIn)
	if err != nil {
		writeErr(w, cli.WithCode(cli.ExitUsage, err))
		return
	}
	creator, err := s.keyCreator(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	k, err := s.Auth.CreateAPIKey(s.opCtx(), creator, req.Name, role, req.InstanceID, ttl)
	s.record(r, req.InstanceID, "auth.create_key", err, map[string]any{"name": req.Name, "role": req.Role, "prefix": k.Prefix, "expires_in": req.ExpiresIn})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, k)
}

func (s *Server) revokeKey(w http.ResponseWriter, r *http.Request) {
	if !s.authOrErr(w) {
		return
	}
	id := r.PathValue("kid")
	err := s.Auth.RevokeAPIKey(s.opCtx(), id)
	s.record(r, "", "auth.revoke_key", err, map[string]any{"key_id": id})
	if err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
