// Package gamecfg gera os arquivos lidos pelo DayZ e pelo BattlEye e a linha de comando do servidor
// (spec §4.5, §4.6 e §8.1). Tudo aqui e puro: nada toca disco nem processo.
package gamecfg

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ErrInvalid marca entradas rejeitadas pela validacao (exit 2 na CLI).
var ErrInvalid = errors.New("gamecfg: valor invalido")

// eol e o fim de linha dos arquivos gerados (F1 e Windows).
const eol = "\r\n"

// managedKeys sao as chaves que o gerador emite a partir de colunas proprias e que,
// por isso, nao podem aparecer em extra_json (comparacao sem diferenciar maiusculas).
var managedKeys = []string{
	"steamQueryPort", "instanceId", "maxPlayers", "hostname", "password", "passwordAdmin",
	"verifySignatures", "disable3rdPerson", "disableCrosshair", "serverTime",
	"serverTimeAcceleration", "serverNightTimeAcceleration",
}

var keyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ServerDZ reune os campos de instance_server_cfg e da instancia usados no serverDZ.cfg.
type ServerDZ struct {
	Hostname         string
	Password         string // vazio = servidor sem senha
	AdminPassword    string
	MaxPlayers       int
	InstanceID       int // instanceId -> storage_<n>
	VerifySignatures int
	Disable3rdPerson bool
	DisableCrosshair bool
	ServerTime       string // "SystemTime" ou "AAAA/MM/DD/HH/MM"
	TimeAccel        float64
	NightAccel       float64
	SteamQueryPort   int
	MissionFolder    string // ex.: "ord.chernarusplus"
	ExtraJSON        string // demais chaves, so escalares; "" equivale a "{}"
}

type extraEntry struct {
	key   string
	value string // ja formatado para o cfg
}

// ParseExtra valida extra_json e devolve as entradas em ordem alfabetica (saida deterministica).
func ParseExtra(raw string) ([]extraEntry, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("%w: extra_json nao e um objeto JSON: %w", ErrInvalid, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: extra_json tem conteudo apos o objeto", ErrInvalid)
	}
	out := make([]extraEntry, 0, len(m))
	for k, v := range m {
		if !keyRe.MatchString(k) {
			return nil, fmt.Errorf("%w: chave %q em extra_json nao e um identificador", ErrInvalid, k)
		}
		if slices.ContainsFunc(managedKeys, func(mk string) bool { return strings.EqualFold(mk, k) }) {
			return nil, fmt.Errorf("%w: chave %q e gerenciada pelo ToxicLoopZ e nao pode ir em extra_json", ErrInvalid, k)
		}
		if strings.EqualFold(k, "class") || strings.EqualFold(k, "Missions") {
			return nil, fmt.Errorf("%w: blocos class nao sao permitidos em extra_json", ErrInvalid)
		}
		var val string
		switch x := v.(type) {
		case string:
			s, err := quote(x)
			if err != nil {
				return nil, fmt.Errorf("extra_json[%s]: %w", k, err)
			}
			val = s
		case json.Number:
			if _, err := strconv.ParseFloat(x.String(), 64); err != nil {
				return nil, fmt.Errorf("%w: extra_json[%s]: numero invalido", ErrInvalid, k)
			}
			val = x.String()
		case bool:
			val = boolInt(x)
		default:
			return nil, fmt.Errorf("%w: extra_json[%s] precisa ser string, numero ou booleano", ErrInvalid, k)
		}
		out = append(out, extraEntry{key: k, value: val})
	}
	slices.SortFunc(out, func(a, b extraEntry) int { return strings.Compare(strings.ToLower(a.key), strings.ToLower(b.key)) })
	return out, nil
}

// Render gera o serverDZ.cfg completo.
func (c ServerDZ) Render() ([]byte, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	extra, err := ParseExtra(c.ExtraJSON)
	if err != nil {
		return nil, err
	}

	var b bytes.Buffer
	line := func(format string, a ...any) { fmt.Fprintf(&b, format+eol, a...) }
	str := func(key, v string) error {
		q, err := quote(v)
		if err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
		line("%s = %s;", key, q)
		return nil
	}

	line("// Gerado pelo ToxicLoopZ. Alteracoes manuais sao sobrescritas no proximo boot.")
	if err := str("hostname", c.Hostname); err != nil {
		return nil, err
	}
	if err := str("password", c.Password); err != nil {
		return nil, err
	}
	if err := str("passwordAdmin", c.AdminPassword); err != nil {
		return nil, err
	}
	line("maxPlayers = %d;", c.MaxPlayers)
	line("verifySignatures = %d;", c.VerifySignatures)
	line("disable3rdPerson = %s;", boolInt(c.Disable3rdPerson))
	line("disableCrosshair = %s;", boolInt(c.DisableCrosshair))
	if err := str("serverTime", c.ServerTime); err != nil {
		return nil, err
	}
	line("serverTimeAcceleration = %s;", num(c.TimeAccel))
	line("serverNightTimeAcceleration = %s;", num(c.NightAccel))
	line("steamQueryPort = %d;", c.SteamQueryPort)
	line("instanceId = %d;", c.InstanceID)
	for _, e := range extra {
		line("%s = %s;", e.key, e.value)
	}
	line("")
	line("class Missions")
	line("{")
	line("\tclass DayZ")
	line("\t{")
	tpl, _ := quote(c.MissionFolder) // validado em validate
	line("\t\ttemplate = %s;", tpl)
	line("\t};")
	line("};")
	return b.Bytes(), nil
}

var missionRe = regexp.MustCompile(`^[A-Za-z0-9_\-]+\.[A-Za-z0-9_\-]+$`)

func (c ServerDZ) validate() error {
	var errs []error
	bad := func(format string, a ...any) {
		errs = append(errs, fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, a...)...))
	}
	if strings.TrimSpace(c.Hostname) == "" {
		bad("hostname vazio")
	}
	if c.AdminPassword == "" {
		bad("passwordAdmin vazio")
	}
	if c.MaxPlayers < 1 || c.MaxPlayers > 127 {
		bad("maxPlayers %d fora de 1..127", c.MaxPlayers)
	}
	if c.InstanceID < 1 {
		bad("instanceId %d precisa ser >= 1", c.InstanceID)
	}
	if c.VerifySignatures < 0 || c.VerifySignatures > 2 {
		bad("verifySignatures %d fora de 0..2", c.VerifySignatures)
	}
	if c.ServerTime == "" {
		bad("serverTime vazio")
	}
	if c.TimeAccel <= 0 || c.TimeAccel > 24 || c.NightAccel <= 0 || c.NightAccel > 64 {
		bad("aceleracao de tempo fora da faixa (dia 0..24, noite 0..64)")
	}
	if c.SteamQueryPort < 1 || c.SteamQueryPort > 65535 {
		bad("steamQueryPort %d invalida", c.SteamQueryPort)
	}
	if !missionRe.MatchString(c.MissionFolder) {
		bad("pasta de missao %q invalida (esperado <prefixo>.<mapa>)", c.MissionFolder)
	}
	return errors.Join(errs...)
}

// quote formata uma string do cfg do DayZ: aspas internas sao dobradas, quebras de linha recusadas.
func quote(s string) (string, error) {
	for _, r := range s {
		if r < 0x20 || r == 0x7F {
			return "", fmt.Errorf("%w: caractere de controle na string", ErrInvalid)
		}
	}
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`, nil
}

func boolInt(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func num(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }
