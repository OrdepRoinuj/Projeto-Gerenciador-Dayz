package proc

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Parsers do /proc do Linux (spec 14.1). Ficam sem build tag para os testes rodarem em qualquer
// plataforma; so proc_linux.go os usa de verdade.

// clkTck e o USER_HZ do kernel: 100 em todas as arquiteturas suportadas pelo DayZ Server (x86_64).
const clkTck = 100

// procStat sao os campos de /proc/<pid>/stat usados pelo supervisor.
type procStat struct {
	State     byte   // campo 3: R, S, D, Z, T...
	UTime     uint64 // campo 14, em ticks
	STime     uint64 // campo 15, em ticks
	StartTime uint64 // campo 22, ticks desde o boot
}

// parseStat le /proc/<pid>/stat. O nome do processo (campo 2) fica entre parenteses e pode ter
// espacos e parenteses, por isso a leitura comeca depois do ULTIMO ")".
func parseStat(data []byte) (procStat, error) {
	end := bytes.LastIndexByte(data, ')')
	if end < 0 {
		return procStat{}, errors.New("proc: /proc/<pid>/stat sem nome do processo")
	}
	f := strings.Fields(string(data[end+1:]))
	// f[0] e o campo 3; o campo N fica em f[N-3]
	if len(f) < 20 {
		return procStat{}, fmt.Errorf("proc: /proc/<pid>/stat com %d campos depois do nome", len(f))
	}
	num := func(i int) (uint64, error) { return strconv.ParseUint(f[i], 10, 64) }
	var s procStat
	var err error
	if len(f[0]) != 1 {
		return procStat{}, fmt.Errorf("proc: estado invalido %q", f[0])
	}
	s.State = f[0][0]
	if s.UTime, err = num(14 - 3); err != nil {
		return procStat{}, err
	}
	if s.STime, err = num(15 - 3); err != nil {
		return procStat{}, err
	}
	if s.StartTime, err = num(22 - 3); err != nil {
		return procStat{}, err
	}
	return s, nil
}

// parseBootTime le a linha "btime" de /proc/stat (segundos epoch do boot).
func parseBootTime(data []byte) (int64, error) {
	for line := range strings.SplitSeq(string(data), "\n") {
		if v, ok := strings.CutPrefix(line, "btime "); ok {
			return strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		}
	}
	return 0, errors.New("proc: /proc/stat sem btime")
}

// startedAtMs converte o starttime (ticks desde o boot) em epoch ms. O valor e deterministico
// para o mesmo processo, o que basta para Identity.Matches.
func startedAtMs(bootSec int64, startTicks uint64) int64 {
	return bootSec*1000 + int64(startTicks)*1000/clkTck
}

// parseRssAnon le RssAnon de /proc/<pid>/status, em bytes (spec §5.5.2: memoria propria do
// processo, sem o cache compartilhado dos .pbo).
func parseRssAnon(data []byte) (uint64, error) {
	for line := range strings.SplitSeq(string(data), "\n") {
		if v, ok := strings.CutPrefix(line, "RssAnon:"); ok {
			f := strings.Fields(v)
			if len(f) == 0 {
				break
			}
			kb, err := strconv.ParseUint(f[0], 10, 64)
			if err != nil {
				return 0, err
			}
			return kb * 1024, nil
		}
	}
	return 0, errors.New("proc: /proc/<pid>/status sem RssAnon")
}

// cleanExe tira o sufixo que o kernel poe quando o binario foi apagado ou trocado depois do exec
// (ex.: update do servidor com a instancia rodando): o caminho continua sendo o da instancia.
func cleanExe(link string) string { return strings.TrimSuffix(link, " (deleted)") }
