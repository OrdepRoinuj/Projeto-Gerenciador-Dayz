package gamecfg

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// engineSpan e a faixa reservada do motor a partir da porta do jogo: P..P+4 (spec §4.2).
const engineSpan = 4

// BattlEye descreve o BEServer_x64.cfg (spec §4.6).
type BattlEye struct {
	RConPassword string
	RConPort     int
	GamePort     int // usada so para validar o RConPort
}

// Render gera o BEServer_x64.cfg. RConIP e sempre 127.0.0.1 e RConPort e sempre explicito:
// sem ele o BattlEye do DayZ pode escolher uma porta aleatoria (S-2d).
func (c BattlEye) Render() ([]byte, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	var b strings.Builder
	b.WriteString("RConPassword " + c.RConPassword + eol)
	b.WriteString("RConIP 127.0.0.1" + eol)
	fmt.Fprintf(&b, "RConPort %d%s", c.RConPort, eol)
	b.WriteString("RestrictRCon 0" + eol)
	return []byte(b.String()), nil
}

func (c BattlEye) validate() error {
	var errs []error
	if c.RConPassword == "" {
		errs = append(errs, fmt.Errorf("%w: senha RCon vazia", ErrInvalid))
	}
	if strings.ContainsFunc(c.RConPassword, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		errs = append(errs, fmt.Errorf("%w: senha RCon com espaco ou caractere de controle (o BattlEye separa por espaco)", ErrInvalid))
	}
	if c.RConPort < 1 || c.RConPort > 65535 {
		errs = append(errs, fmt.Errorf("%w: RConPort %d invalida", ErrInvalid, c.RConPort))
	}
	if c.GamePort > 0 && c.RConPort >= c.GamePort && c.RConPort <= c.GamePort+engineSpan {
		errs = append(errs, fmt.Errorf("%w: RConPort %d cai na faixa do motor %d-%d (o BattlEye recusa a porta do jogo)",
			ErrInvalid, c.RConPort, c.GamePort, c.GamePort+engineSpan))
	}
	return errors.Join(errs...)
}
