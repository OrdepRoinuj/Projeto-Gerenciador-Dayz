package rcon

import (
	"regexp"
	"strconv"
	"strings"
)

// Player e uma linha da resposta do comando "players" do BattlEye.
type Player struct {
	Number   int    `json:"number"` // usado em kick/ban
	IP       string `json:"ip"`
	Port     int    `json:"port"`
	Ping     int    `json:"ping"`
	GUID     string `json:"guid"`
	Verified bool   `json:"verified"` // GUID "(OK)"
	Name     string `json:"name"`
	Lobby    bool   `json:"lobby"`
}

// Exemplo de linha: "0   192.168.1.10:2304     47   0123456789abcdef0123456789abcdef(OK) Fulano (Lobby)"
var playerLine = regexp.MustCompile(`^(\d+)\s+([0-9a-fA-F.:\[\]]+):(\d+)\s+(-?\d+)\s+(\S+?)(?:\((\w+)\))?\s+(.+)$`)

// ParsePlayers le a tabela devolvida por "players". Linhas fora do formato sao ignoradas.
func ParsePlayers(out string) []Player {
	players := []Player{}
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		m := playerLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[1])
		port, _ := strconv.Atoi(m[3])
		ping, _ := strconv.Atoi(m[4])
		name := strings.TrimSpace(m[7])
		lobby := false
		if strings.HasSuffix(name, "(Lobby)") {
			lobby = true
			name = strings.TrimSpace(strings.TrimSuffix(name, "(Lobby)"))
		}
		players = append(players, Player{Number: n, IP: m[2], Port: port, Ping: ping, GUID: m[5], Verified: m[6] == "OK", Name: name, Lobby: lobby})
	}
	return players
}
