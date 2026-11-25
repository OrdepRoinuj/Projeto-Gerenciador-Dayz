// Package netcheck testa portas antes do boot e confere as portas reais abertas por uma instancia
// (spec §4.2).
package netcheck

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
)

// Endpoint e um socket UDP local de um processo.
type Endpoint struct {
	Addr netip.Addr
	Port int
	PID  int
}

// PortInUseError descreve uma porta ocupada e, quando possivel, o processo dono (diagnostico port_in_use).
type PortInUseError struct {
	Port int
	PID  int    // 0 se desconhecido
	Exe  string // vazio se desconhecido
}

func (e *PortInUseError) Error() string {
	if e.PID == 0 {
		return fmt.Sprintf("porta UDP %d ocupada", e.Port)
	}
	if e.Exe == "" {
		return fmt.Sprintf("porta UDP %d ocupada pelo PID %d", e.Port, e.PID)
	}
	return fmt.Sprintf("porta UDP %d ocupada pelo PID %d (%s)", e.Port, e.PID, e.Exe)
}

// CheckFree testa bind UDP em 0.0.0.0 em cada porta e devolve todas as ocupadas.
func CheckFree(ports []int) error {
	var errs []error
	for _, p := range ports {
		c, err := net.ListenUDP("udp4", &net.UDPAddr{Port: p})
		if err == nil {
			_ = c.Close()
			continue
		}
		pe := &PortInUseError{Port: p}
		if eps, terr := UDPEndpoints(); terr == nil {
			for _, ep := range eps {
				if ep.Port == p {
					pe.PID = ep.PID
					pe.Exe = ownerExe(ep.PID)
					break
				}
			}
		}
		errs = append(errs, pe)
	}
	return errors.Join(errs...)
}

// PortsOf filtra os endpoints de um PID.
func PortsOf(eps []Endpoint, pid int) []Endpoint {
	var out []Endpoint
	for _, e := range eps {
		if e.PID == pid {
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b Endpoint) int { return a.Port - b.Port })
	return out
}

// Alert e um alerta gerado pela verificacao de portas apos o boot.
type Alert struct {
	Code    string // rcon_exposed (critico) ou unexpected_port
	Port    int
	Addr    netip.Addr
	Message string
}

// Audit compara os sockets de uma instancia com as portas do slot.
//   - rcon_exposed: a porta RCon aberta em qualquer endereco que nao seja 127.0.0.1;
//   - unexpected_port: porta fora de {faixa do motor, query, rcon}.
func Audit(eps []Endpoint, slot config.SlotPorts) []Alert {
	var out []Alert
	loop := netip.MustParseAddr("127.0.0.1")
	for _, e := range eps {
		switch {
		case e.Port == slot.RCon:
			if e.Addr != loop {
				out = append(out, Alert{Code: "rcon_exposed", Port: e.Port, Addr: e.Addr,
					Message: fmt.Sprintf("RCon %d aberto em %s; deveria estar so em 127.0.0.1 (RConIP)", e.Port, e.Addr)})
			}
		case e.Port == slot.Query, e.Port >= slot.Game && e.Port <= slot.Game+config.EngineSpan:
		default:
			out = append(out, Alert{Code: "unexpected_port", Port: e.Port, Addr: e.Addr,
				Message: fmt.Sprintf("porta %d em %s fora das portas do slot (%d-%d, %d, %d)",
					e.Port, e.Addr, slot.Game, slot.Game+config.EngineSpan, slot.Query, slot.RCon)})
		}
	}
	return out
}

// Describe formata endpoints para log.
func Describe(eps []Endpoint) string {
	parts := make([]string, 0, len(eps))
	for _, e := range eps {
		parts = append(parts, fmt.Sprintf("%s:%d", e.Addr, e.Port))
	}
	return strings.Join(parts, " ")
}
