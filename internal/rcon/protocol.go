// Package rcon implementa o cliente do BattlEye RCon (protocolo UDP v2) usado pelo DayZ.
//
// Formato de todo pacote:
//
//	'B' 'E' | CRC32 (4 bytes, little-endian, de tudo a partir do 0xFF) | 0xFF | tipo | carga
//
// Tipos:
//
//	0x00 login     cliente: senha            servidor: 0x01 aceito | 0x00 recusado
//	0x01 comando   cliente: seq + comando    servidor: seq + resposta
//	                                          ou, em varias partes: seq 0x00 total indice dados
//	0x02 mensagem  servidor: seq + texto     cliente: seq (ACK obrigatorio, senao o servidor reenvia)
//
// O comando vazio serve de keep-alive: o servidor derruba em silencio sessoes sem comandos por ~45 s.
package rcon

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
)

// Tipos de pacote.
const (
	TypeLogin   byte = 0x00
	TypeCommand byte = 0x01
	TypeMessage byte = 0x02
)

const headerLen = 7 // 'B' 'E' + CRC32 + 0xFF

// maxPacket e o maior datagrama aceito; o BattlEye fica bem abaixo disso.
const maxPacket = 64 * 1024

var (
	errShortPacket = errors.New("rcon: pacote curto demais")
	errBadMagic    = errors.New("rcon: cabecalho BE ausente")
	errBadCRC      = errors.New("rcon: CRC32 invalido")
)

// Encode monta um pacote completo do tipo t com a carga payload.
func Encode(t byte, payload []byte) []byte {
	body := make([]byte, 0, 2+len(payload))
	body = append(body, 0xFF, t)
	body = append(body, payload...)

	pkt := make([]byte, 6, 6+len(body))
	pkt[0], pkt[1] = 'B', 'E'
	binary.LittleEndian.PutUint32(pkt[2:6], crc32.ChecksumIEEE(body))
	return append(pkt, body...)
}

// Decode valida cabecalho e CRC e devolve o tipo e a carga do pacote.
func Decode(pkt []byte) (byte, []byte, error) {
	if len(pkt) < headerLen+1 {
		return 0, nil, errShortPacket
	}
	if pkt[0] != 'B' || pkt[1] != 'E' {
		return 0, nil, errBadMagic
	}
	body := pkt[6:]
	if body[0] != 0xFF {
		return 0, nil, errBadMagic
	}
	if binary.LittleEndian.Uint32(pkt[2:6]) != crc32.ChecksumIEEE(body) {
		return 0, nil, errBadCRC
	}
	return body[1], body[2:], nil
}

// part e um pedaco de uma resposta de comando dividida em varios pacotes.
type part struct {
	total, index byte
	data         []byte
}

// parseCommandResponse separa seq e dados; multi indica resposta em varias partes.
func parseCommandResponse(payload []byte) (seq byte, data []byte, p part, multi bool, err error) {
	if len(payload) < 1 {
		return 0, nil, part{}, false, fmt.Errorf("rcon: resposta de comando sem seq: %w", errShortPacket)
	}
	seq = payload[0]
	rest := payload[1:]
	if len(rest) >= 3 && rest[0] == 0x00 {
		p = part{total: rest[1], index: rest[2], data: rest[3:]}
		if p.total == 0 || p.index >= p.total {
			return 0, nil, part{}, false, fmt.Errorf("rcon: parte %d/%d invalida", p.index, p.total)
		}
		return seq, nil, p, true, nil
	}
	return seq, rest, part{}, false, nil
}

// assembler junta as partes de uma resposta multi-pacote, em qualquer ordem.
type assembler struct {
	parts [][]byte
	got   int
}

func (a *assembler) add(p part) (complete bool, data []byte, err error) {
	if a.parts == nil {
		a.parts = make([][]byte, p.total)
	}
	if int(p.total) != len(a.parts) {
		return false, nil, fmt.Errorf("rcon: total de partes mudou (%d -> %d)", len(a.parts), p.total)
	}
	if a.parts[p.index] == nil {
		a.parts[p.index] = append([]byte{}, p.data...)
		a.got++
	}
	if a.got < len(a.parts) {
		return false, nil, nil
	}
	n := 0
	for _, b := range a.parts {
		n += len(b)
	}
	out := make([]byte, 0, n)
	for _, b := range a.parts {
		out = append(out, b...)
	}
	return true, out, nil
}
