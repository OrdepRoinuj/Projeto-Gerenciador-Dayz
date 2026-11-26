package auth

import "fmt"

// Role e um papel do RBAC (spec §3.5), em ordem crescente de poder.
type Role int

// Papeis.
const (
	RoleNone Role = iota
	RoleViewer
	RoleModerator
	RoleAdmin
	RoleOwner
)

func (r Role) String() string {
	switch r {
	case RoleViewer:
		return "viewer"
	case RoleModerator:
		return "moderator"
	case RoleAdmin:
		return "admin"
	case RoleOwner:
		return "owner"
	}
	return "none"
}

// ParseRole le o nome gravado no banco.
func ParseRole(s string) (Role, error) {
	switch s {
	case "viewer":
		return RoleViewer, nil
	case "moderator":
		return RoleModerator, nil
	case "admin":
		return RoleAdmin, nil
	case "owner":
		return RoleOwner, nil
	}
	return RoleNone, fmt.Errorf("auth: papel %q desconhecido (owner, admin, moderator, viewer)", s)
}

// Tipos de principal.
const (
	KindLocal  = "local"   // pipe local: Owner (spec §3.4)
	KindUser   = "user"    // sessao JWT
	KindAPIKey = "api_key" // ord_sk_...
)

// Principal e quem fez a requisicao, com os papeis ja resolvidos.
type Principal struct {
	Kind     string
	ID       string // id do usuario ou da API key
	Name     string // username ou prefixo da key (vai para a auditoria)
	IP       string
	HasTOTP  bool
	Global   Role
	Instance map[string]Role // papeis por instancia
}

// Local e o principal do pipe: Owner global.
func Local(osUser string) Principal {
	return Principal{Kind: KindLocal, ID: osUser, Name: osUser, IP: "local", Global: RoleOwner}
}

// RoleFor e o maior papel do principal na instancia (global ou da instancia).
func (p Principal) RoleFor(instance string) Role {
	r := p.Global
	if instance != "" {
		if ir, ok := p.Instance[instance]; ok && ir > r {
			r = ir
		}
	}
	return r
}

// CanSee diz se o principal enxerga a instancia (qualquer papel).
func (p Principal) CanSee(instance string) bool { return p.RoleFor(instance) >= RoleViewer }

// MaxRole e o maior papel em qualquer escopo (decide o que o menu mostra).
func (p Principal) MaxRole() Role {
	r := p.Global
	for _, ir := range p.Instance {
		if ir > r {
			r = ir
		}
	}
	return r
}
