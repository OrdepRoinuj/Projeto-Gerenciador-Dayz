package api

import (
	"sync"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
)

// Limites padrao de conexoes WebSocket simultaneas.
const (
	DefaultMaxWSPerPrincipal = 8
	DefaultMaxWSPerInstance  = 16
)

type wsLimiter struct {
	mu          sync.Mutex
	byPrincipal map[string]int
	byInstance  map[string]int
}

func (s *Server) maxWSPerPrincipal() int {
	if s.MaxWSPerPrincipal > 0 {
		return s.MaxWSPerPrincipal
	}
	return DefaultMaxWSPerPrincipal
}

func (s *Server) maxWSPerInstance() int {
	if s.MaxWSPerInstance > 0 {
		return s.MaxWSPerInstance
	}
	return DefaultMaxWSPerInstance
}

func wsPrincipalKey(p auth.Principal) string {
	if p.ID != "" {
		return p.Kind + ":" + p.ID
	}
	return p.Kind + ":" + p.Name
}

// wsInstanceFull informa se a instancia ja atingiu o teto de conexoes WebSocket simultaneas
// (usada antes do upgrade para responder HTTP 429 Too Many Requests).
func (s *Server) wsInstanceFull(instanceID string) bool {
	if instanceID == "" {
		return false
	}
	s.wsLim.mu.Lock()
	defer s.wsLim.mu.Unlock()
	return s.wsLim.byInstance[instanceID] >= s.maxWSPerInstance()
}

// acquireWS reserva um slot de conexao WebSocket para o principal (somando console, events e
// steamcmd/console/ws) e, quando instanceID != "", tambem para a instancia.
// A funcao release devolvida e idempotente e deve ser chamada em defer.
func (s *Server) acquireWS(p auth.Principal, instanceID string) (func(), string, bool) {
	pk := wsPrincipalKey(p)
	maxP := s.maxWSPerPrincipal()
	maxI := s.maxWSPerInstance()

	s.wsLim.mu.Lock()
	if s.wsLim.byPrincipal == nil {
		s.wsLim.byPrincipal = map[string]int{}
	}
	if s.wsLim.byInstance == nil {
		s.wsLim.byInstance = map[string]int{}
	}
	if instanceID != "" && s.wsLim.byInstance[instanceID] >= maxI {
		s.wsLim.mu.Unlock()
		return nil, "limite de conexoes WebSocket da instancia atingido (429)", false
	}
	if s.wsLim.byPrincipal[pk] >= maxP {
		s.wsLim.mu.Unlock()
		return nil, "limite de conexoes WebSocket por principal atingido (429)", false
	}
	s.wsLim.byPrincipal[pk]++
	if instanceID != "" {
		s.wsLim.byInstance[instanceID]++
	}
	s.wsLim.mu.Unlock()

	var once sync.Once
	release := func() {
		once.Do(func() {
			s.wsLim.mu.Lock()
			if s.wsLim.byPrincipal[pk] <= 1 {
				delete(s.wsLim.byPrincipal, pk)
			} else {
				s.wsLim.byPrincipal[pk]--
			}
			if instanceID != "" {
				if s.wsLim.byInstance[instanceID] <= 1 {
					delete(s.wsLim.byInstance, instanceID)
				} else {
					s.wsLim.byInstance[instanceID]--
				}
			}
			s.wsLim.mu.Unlock()
		})
	}
	return release, "", true
}
