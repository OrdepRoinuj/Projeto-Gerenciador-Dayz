package rcon_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/rcon"
)

func TestParsePlayers(t *testing.T) {
	out := "Players on server:\n[#] [IP Address]:[Port] [Ping] [GUID] [Name]\n--------------------------------------------------\n" +
		"0   192.168.1.10:2304     47   0123456789abcdef0123456789abcdef(OK) Fulano de Tal\n" +
		"1   10.0.0.2:2304         -1   fedcba9876543210fedcba9876543210(?) Beltrano (Lobby)\n" +
		"(2 players in total)"
	ps := rcon.ParsePlayers(out)
	require.Len(t, ps, 2)
	assert.Equal(t, rcon.Player{Number: 0, IP: "192.168.1.10", Port: 2304, Ping: 47, GUID: "0123456789abcdef0123456789abcdef", Verified: true, Name: "Fulano de Tal"}, ps[0])
	assert.Equal(t, 1, ps[1].Number)
	assert.Equal(t, -1, ps[1].Ping)
	assert.False(t, ps[1].Verified)
	assert.True(t, ps[1].Lobby)
	assert.Equal(t, "Beltrano", ps[1].Name)
	assert.Empty(t, rcon.ParsePlayers("Players on server:\n(0 players in total)"))
}
