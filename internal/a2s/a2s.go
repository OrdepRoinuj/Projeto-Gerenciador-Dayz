// Package a2s implementa as consultas Steam A2S (INFO, PLAYER, RULES) usadas no health check.
//
// O DayZ exige challenge em todas as consultas: a primeira resposta e 0x41 + 4 bytes,
// e a consulta e repetida com esse valor. Respostas grandes (RULES traz a lista de mods)
// chegam divididas em varios pacotes no formato Source (cabecalho -2).
package a2s

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"time"
)

const (
	headerSingle int32 = -1
	headerSplit  int32 = -2

	reqInfo    byte = 'T'
	reqPlayer  byte = 'U'
	reqRules   byte = 'V'
	respChal   byte = 'A'
	respInfo   byte = 'I'
	respPlayer byte = 'D'
	respRules  byte = 'E'

	maxPacket       = 1400 * 32
	maxChallenges   = 4
	defaultDeadline = 3 * time.Second
)

// Erros reconheciveis.
var (
	ErrMalformed  = errors.New("a2s: resposta malformada")
	ErrCompressed = errors.New("a2s: resposta comprimida (bzip2) nao suportada")
)

// ServerInfo e a resposta do A2S_INFO.
type ServerInfo struct {
	Protocol    byte
	Name        string
	Map         string
	Folder      string
	Game        string
	AppID       uint16
	Players     int
	MaxPlayers  int
	Bots        int
	ServerType  byte // 'd' dedicado, 'l' local, 'p' proxy
	Environment byte // 'w' Windows, 'l' Linux, 'm'/'o' macOS
	Password    bool
	VAC         bool
	Version     string

	// Campos opcionais (Extra Data Flag).
	Port     uint16
	SteamID  uint64
	Keywords string
	GameID   uint64
}

// Player e uma entrada do A2S_PLAYER.
type Player struct {
	Name     string
	Score    int32
	Duration time.Duration
}

// Rule e um par do A2S_RULES. No DayZ alguns valores sao binarios (lista de mods), por isso string bruta.
type Rule struct {
	Name, Value string
}

// Info consulta A2S_INFO em addr (host:steamQueryPort).
func Info(ctx context.Context, addr string) (*ServerInfo, error) {
	payload, err := query(ctx, addr, respInfo, func(ch []byte) []byte {
		b := append([]byte{0xFF, 0xFF, 0xFF, 0xFF, reqInfo}, "Source Engine Query\x00"...)
		return append(b, ch...)
	})
	if err != nil {
		return nil, err
	}
	return parseInfo(payload)
}

// Players consulta A2S_PLAYER.
func Players(ctx context.Context, addr string) ([]Player, error) {
	payload, err := query(ctx, addr, respPlayer, challengeRequest(reqPlayer))
	if err != nil {
		return nil, err
	}
	return parsePlayers(payload)
}

// Rules consulta A2S_RULES.
func Rules(ctx context.Context, addr string) ([]Rule, error) {
	payload, err := query(ctx, addr, respRules, challengeRequest(reqRules))
	if err != nil {
		return nil, err
	}
	return parseRules(payload)
}

func challengeRequest(kind byte) func([]byte) []byte {
	return func(ch []byte) []byte {
		if ch == nil {
			ch = []byte{0xFF, 0xFF, 0xFF, 0xFF}
		}
		return append([]byte{0xFF, 0xFF, 0xFF, 0xFF, kind}, ch...)
	}
}

// query envia a consulta, responde aos challenges e devolve a carga apos o byte de tipo.
func query(ctx context.Context, addr string, want byte, build func(challenge []byte) []byte) ([]byte, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "udp", addr)
	if err != nil {
		return nil, fmt.Errorf("a2s: abrindo socket: %w", err)
	}
	defer func() { _ = conn.Close() }()

	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(defaultDeadline)
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return nil, fmt.Errorf("a2s: definindo prazo: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()

	var challenge []byte
	for range maxChallenges {
		if _, err := conn.Write(build(challenge)); err != nil {
			return nil, fmt.Errorf("a2s: enviando consulta: %w", err)
		}
		resp, err := readResponse(conn)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, err
		}
		if len(resp) < 1 {
			return nil, ErrMalformed
		}
		switch resp[0] {
		case respChal:
			if len(resp) < 5 {
				return nil, fmt.Errorf("%w: challenge curto", ErrMalformed)
			}
			challenge = append([]byte{}, resp[1:5]...)
		case want:
			return resp[1:], nil
		default:
			return nil, fmt.Errorf("%w: tipo 0x%02X, esperado 0x%02X", ErrMalformed, resp[0], want)
		}
	}
	return nil, fmt.Errorf("a2s: servidor repetiu o challenge %d vezes", maxChallenges)
}

// readResponse le um datagrama e, se for dividido, junta todas as partes.
// Devolve a mensagem a partir do byte de tipo (sem o cabecalho -1).
func readResponse(conn net.Conn) ([]byte, error) {
	buf := make([]byte, maxPacket)
	var parts [][]byte
	var id int32
	got := 0
	for {
		n, err := conn.Read(buf)
		if err != nil {
			return nil, fmt.Errorf("a2s: lendo resposta: %w", err)
		}
		pkt := buf[:n]
		if n < 4 {
			return nil, ErrMalformed
		}
		switch int32(binary.LittleEndian.Uint32(pkt)) {
		case headerSingle:
			return append([]byte{}, pkt[4:]...), nil
		case headerSplit:
			// int32 -2 | int32 id | byte total | byte numero | int16 tamanho | dados
			if n < 12 {
				return nil, fmt.Errorf("%w: parte curta", ErrMalformed)
			}
			pid := int32(binary.LittleEndian.Uint32(pkt[4:]))
			if uint32(pid)&0x80000000 != 0 {
				return nil, ErrCompressed
			}
			total, num := int(pkt[8]), int(pkt[9])
			if total == 0 || num >= total {
				return nil, fmt.Errorf("%w: parte %d/%d", ErrMalformed, num, total)
			}
			if parts == nil {
				parts, id = make([][]byte, total), pid
			}
			if pid != id || total != len(parts) {
				continue // parte de outra resposta
			}
			if parts[num] == nil {
				parts[num] = append([]byte{}, pkt[12:]...)
				got++
			}
			if got == total {
				full := bytes.Join(parts, nil)
				if len(full) < 4 || int32(binary.LittleEndian.Uint32(full)) != headerSingle {
					return nil, fmt.Errorf("%w: mensagem remontada sem cabecalho", ErrMalformed)
				}
				return full[4:], nil
			}
		default:
			return nil, fmt.Errorf("%w: cabecalho desconhecido", ErrMalformed)
		}
	}
}

type reader struct {
	b   []byte
	err error
}

func (r *reader) need(n int) bool {
	if r.err != nil {
		return false
	}
	if len(r.b) < n {
		r.err = ErrMalformed
		return false
	}
	return true
}

func (r *reader) byte() byte {
	if !r.need(1) {
		return 0
	}
	v := r.b[0]
	r.b = r.b[1:]
	return v
}

func (r *reader) u16() uint16 {
	if !r.need(2) {
		return 0
	}
	v := binary.LittleEndian.Uint16(r.b)
	r.b = r.b[2:]
	return v
}

func (r *reader) u32() uint32 {
	if !r.need(4) {
		return 0
	}
	v := binary.LittleEndian.Uint32(r.b)
	r.b = r.b[4:]
	return v
}

func (r *reader) u64() uint64 {
	if !r.need(8) {
		return 0
	}
	v := binary.LittleEndian.Uint64(r.b)
	r.b = r.b[8:]
	return v
}

func (r *reader) str() string {
	if r.err != nil {
		return ""
	}
	i := bytes.IndexByte(r.b, 0)
	if i < 0 {
		r.err = ErrMalformed
		return ""
	}
	s := string(r.b[:i])
	r.b = r.b[i+1:]
	return s
}

func parseInfo(p []byte) (*ServerInfo, error) {
	r := &reader{b: p}
	in := &ServerInfo{
		Protocol: r.byte(), Name: r.str(), Map: r.str(), Folder: r.str(), Game: r.str(),
		AppID: r.u16(), Players: int(r.byte()), MaxPlayers: int(r.byte()), Bots: int(r.byte()),
		ServerType: r.byte(), Environment: r.byte(), Password: r.byte() == 1, VAC: r.byte() == 1,
		Version: r.str(),
	}
	if r.err != nil {
		return nil, fmt.Errorf("a2s: A2S_INFO: %w", r.err)
	}
	if len(r.b) == 0 {
		return in, nil
	}
	edf := r.byte()
	if edf&0x80 != 0 {
		in.Port = r.u16()
	}
	if edf&0x10 != 0 {
		in.SteamID = r.u64()
	}
	if edf&0x40 != 0 { // SourceTV: porta + nome, ignorados
		r.u16()
		r.str()
	}
	if edf&0x20 != 0 {
		in.Keywords = r.str()
	}
	if edf&0x01 != 0 {
		in.GameID = r.u64()
	}
	if r.err != nil {
		return nil, fmt.Errorf("a2s: A2S_INFO (dados extras): %w", r.err)
	}
	return in, nil
}

func parsePlayers(p []byte) ([]Player, error) {
	r := &reader{b: p}
	n := int(r.byte())
	out := make([]Player, 0, n)
	for range n {
		r.byte() // indice, sempre 0 no DayZ
		name := r.str()
		score := int32(r.u32())
		secs := math.Float32frombits(r.u32())
		if r.err != nil {
			return nil, fmt.Errorf("a2s: A2S_PLAYER: %w", r.err)
		}
		out = append(out, Player{Name: name, Score: score, Duration: time.Duration(float64(secs) * float64(time.Second))})
	}
	return out, nil
}

func parseRules(p []byte) ([]Rule, error) {
	r := &reader{b: p}
	n := int(r.u16())
	out := make([]Rule, 0, n)
	for range n {
		k, v := r.str(), r.str()
		if r.err != nil {
			return nil, fmt.Errorf("a2s: A2S_RULES: %w", r.err)
		}
		out = append(out, Rule{Name: k, Value: v})
	}
	return out, nil
}
