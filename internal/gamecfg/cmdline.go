package gamecfg

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// MaxCommandLine e o limite do CreateProcessW, em caracteres.
const MaxCommandLine = 32767

// ErrCommandLineTooLong e devolvido quando a linha passa de MaxCommandLine (exit 6).
var ErrCommandLineTooLong = errors.New("gamecfg: linha de comando longa demais")

// structuralFlags so podem ser definidos pelos campos da instancia, nunca por extra_cli_flags_json.
// "-mission" tambem e bloqueado: ele poe o servidor num modo de teste que encerra sozinho
// (observado nos spikes da v3.3); a missao vem sempre do template no serverDZ.cfg.
var structuralFlags = []string{
	"config", "port", "profiles", "bepath", "mod", "servermod", "cpucount", "limitfps", "par", "mission",
}

var (
	flagRe   = regexp.MustCompile(`^-([A-Za-z][A-Za-z0-9]*)(=(.*))?$`)
	modDirRe = regexp.MustCompile(`^@[A-Za-z0-9_.\-]+$`)
)

// Launch reune o que entra na linha de comando de uma instancia (spec §4.5).
type Launch struct {
	Root       string   // <root> da instancia
	GamePort   int      // -port
	CPUCount   int      // -cpuCount
	LimitFPS   int      // -limitFPS
	Mods       []string // pastas de mods de cliente em load_order, ex.: "@1559212036"
	ServerMods []string // pastas de server mods em load_order
	ExtraFlags []string // extra_cli_flags_json: vao para o arquivo do -par=
}

// Command e o resultado pronto para o CreateProcessW.
type Command struct {
	Exe         string // <root>\server\DayZServer_x64.exe
	Dir         string // working directory: <root>\server
	CommandLine string // linha completa, ja com o executavel entre aspas
	ParPath     string // <root>\configs\launch_params.txt; vazio se nao houver flags extras
	ParContent  []byte // conteudo do arquivo do -par=, um argumento por linha
}

// ValidateExtraFlags aplica as regras de extra_cli_flags_json: so flags auxiliares,
// sem nome estrutural e sem "=" com caminho ou porta.
func ValidateExtraFlags(flags []string) error {
	var errs []error
	for _, f := range flags {
		m := flagRe.FindStringSubmatch(f)
		if m == nil {
			errs = append(errs, fmt.Errorf("%w: flag %q mal formada (esperado -nome ou -nome=valor)", ErrInvalid, f))
			continue
		}
		name := strings.ToLower(m[1])
		if slices.Contains(structuralFlags, name) {
			errs = append(errs, fmt.Errorf("%w: %q e um parametro estrutural e so pode ser definido pelos campos da instancia", ErrInvalid, f))
			continue
		}
		if m[2] != "" {
			v := m[3]
			if strings.ContainsAny(v, `\/:`) {
				errs = append(errs, fmt.Errorf("%w: %q contem um caminho", ErrInvalid, f))
			} else if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 65535 && len(v) >= 4 {
				errs = append(errs, fmt.Errorf("%w: %q parece uma porta", ErrInvalid, f))
			}
		}
	}
	return errors.Join(errs...)
}

// Build monta a linha de comando na ordem fixa da spec e o arquivo do -par=.
func (l Launch) Build() (Command, error) {
	if err := l.validate(); err != nil {
		return Command{}, err
	}
	server := filepath.Join(l.Root, "server")
	cmd := Command{
		Exe: filepath.Join(server, "DayZServer_x64.exe"),
		Dir: server,
	}

	args := []string{
		quoteArg(cmd.Exe),
		quoteArg("-config=" + filepath.Join(l.Root, "configs", "serverDZ.cfg")),
		"-port=" + strconv.Itoa(l.GamePort),
		quoteArg("-profiles=" + filepath.Join(l.Root, "profiles")),
		quoteArg("-BEpath=" + filepath.Join(l.Root, "battleye")),
		"-cpuCount=" + strconv.Itoa(l.CPUCount),
		"-limitFPS=" + strconv.Itoa(l.LimitFPS),
	}
	if len(l.Mods) > 0 {
		args = append(args, quoteArg("-mod="+strings.Join(l.Mods, ";")))
	}
	if len(l.ServerMods) > 0 {
		args = append(args, quoteArg("-serverMod="+strings.Join(l.ServerMods, ";")))
	}
	if len(l.ExtraFlags) > 0 {
		cmd.ParPath = filepath.Join(l.Root, "configs", "launch_params.txt")
		cmd.ParContent = []byte(strings.Join(l.ExtraFlags, eol) + eol)
		args = append(args, quoteArg("-par="+cmd.ParPath))
	}
	cmd.CommandLine = strings.Join(args, " ")
	if n := len([]rune(cmd.CommandLine)); n > MaxCommandLine {
		return Command{}, fmt.Errorf("%w: %d caracteres (limite %d)", ErrCommandLineTooLong, n, MaxCommandLine)
	}
	return cmd, nil
}

func (l Launch) validate() error {
	var errs []error
	bad := func(format string, a ...any) {
		errs = append(errs, fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, a...)...))
	}
	if !filepath.IsAbs(l.Root) {
		bad("raiz da instancia %q precisa ser absoluta (junctions so aceitam alvo absoluto)", l.Root)
	}
	if strings.ContainsAny(l.Root, `"`+"\x00") {
		bad("raiz da instancia contem aspas ou NUL")
	}
	if l.GamePort < 1 || l.GamePort > 65535-engineSpan {
		bad("porta do jogo %d invalida", l.GamePort)
	}
	if l.CPUCount < 1 || l.CPUCount > 64 {
		bad("cpuCount %d fora de 1..64", l.CPUCount)
	}
	if l.LimitFPS < 1 || l.LimitFPS > 1000 {
		bad("limitFPS %d fora de 1..1000", l.LimitFPS)
	}
	seen := map[string]bool{}
	for _, m := range slices.Concat(l.Mods, l.ServerMods) {
		if !modDirRe.MatchString(m) {
			bad("pasta de mod %q invalida (esperado @<id>)", m)
		}
		key := strings.ToLower(m)
		if seen[key] {
			bad("mod %q repetido", m)
		}
		seen[key] = true
	}
	if err := ValidateExtraFlags(l.ExtraFlags); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// quoteArg poe o argumento entre aspas seguindo as regras do CommandLineToArgvW.
// Como aspas internas ja foram recusadas, so as barras invertidas finais precisam ser dobradas
// (senao "C:\" fecharia escapando a aspa).
func quoteArg(s string) string {
	trail := len(s) - len(strings.TrimRight(s, `\`))
	return `"` + s + strings.Repeat(`\`, trail) + `"`
}
