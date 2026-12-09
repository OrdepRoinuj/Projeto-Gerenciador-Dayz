package api

import (
	"sync"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
)

// Limites padrao de conexoes WebSocket e streams de log (follow=1) simultaneos.
const (
	DefaultMaxWSPerPrincipal        = 8
	DefaultMaxWSPerInstance         = 16
	DefaultMaxLogFollowPerPrincipal = 4
	DefaultMaxLogFollowPerInstance  = 8
)

type streamLimiter struct {
	mu          sync.Mutex
	byPrincipal map[string]int
	byInstance  map[string]int
}

func (l *streamLimiter) instanceFull(instanceID string, maxI int) bool {
	if instanceID == "" {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.byInstance[instanceID] >= maxI
}

func (l *streamLimiter) acquire(pk, instanceID string, maxP, maxI int, instMsg, princMsg string) (func(), string, bool) {
	l.mu.Lock()
	if l.byPrincipal == nil {
		l.byPrincipal = map[string]int{}
	}
	if l.byInstance == nil {
		l.byInstance = map[string]int{}
	}
	if instanceID != "" && l.byInstance[instanceID] >= maxI {
		l.mu.Unlock()
		return nil, instMsg, false
	}
	if l.byPrincipal[pk] >= maxP {
		l.mu.Unlock()
		return nil, princMsg, false
	}
	l.byPrincipal[pk]++
	if instanceID != "" {
		l.byInstance[instanceID]++
	}
	l.mu.Unlock()

	var once sync.Once
	release := func() {
		once.Do(func() {
			l.mu.Lock()
			if l.byPrincipal[pk] <= 1 {
				delete(l.byPrincipal, pk)
			} else {
				l.byPrincipal[pk]--
			}
			if instanceID != "" {
				if l.byInstance[instanceID] <= 1 {
					delete(l.byInstance, instanceID)
				} else {
					l.byInstance[instanceID]--
				}
			}
			l.mu.Unlock()
		})
	}
	return release, "", true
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

func (s *Server) maxLogFollowPerPrincipal() int {
	if s.MaxLogFollowPerPrincipal > 0 {
		return s.MaxLogFollowPerPrincipal
	}
	return DefaultMaxLogFollowPerPrincipal
}

func (s *Server) maxLogFollowPerInstance() int {
	if s.MaxLogFollowPerInstance > 0 {
		return s.MaxLogFollowPerInstance
	}
	return DefaultMaxLogFollowPerInstance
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
	return s.wsLim.instanceFull(instanceID, s.maxWSPerInstance())
}

// acquireWS reserva um slot de conexao WebSocket para o principal (somando console, events e
// steamcmd/console/ws) e, quando instanceID != "", tambem para a instancia.
// A funcao release devolvida e idempotente e deve ser chamada em defer.
func (s *Server) acquireWS(p auth.Principal, instanceID string) (func(), string, bool) {
	return s.wsLim.acquire(
		wsPrincipalKey(p),
		instanceID,
		s.maxWSPerPrincipal(),
		s.maxWSPerInstance(),
		"limite de conexoes WebSocket da instancia atingido (429)",
		"limite de conexoes WebSocket por principal atingido (429)",
	)
}

// acquireLogFollow reserva um slot de stream GET /v1/instances/{id}/logs?follow=1 por principal
// e por instancia. A funcao release devolvida e idempotente e deve ser chamada em defer.
func (s *Server) acquireLogFollow(p auth.Principal, instanceID string) (func(), string, bool) {
	return s.followLim.acquire(
		wsPrincipalKey(p),
		instanceID,
		s.maxLogFollowPerPrincipal(),
		s.maxLogFollowPerInstance(),
		"limite de streams de log (follow=1) da instancia atingido",
		"limite de streams de log (follow=1) por principal atingido",
	)
}
