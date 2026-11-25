// Package bootdiag classifica falhas de boot a partir dos logs do servidor (spec §5.5.1).
// A classificacao e heuristica: o diagnostico sempre leva as linhas brutas que a originaram.
package bootdiag

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Codigos da tabela da spec §5.5.1.
const (
	MissingAddon    = "missing_addon"
	UnsignedPBO     = "unsigned_pbo"
	PortInUse       = "port_in_use"
	ServerCfgSyntax = "server_cfg_syntax"
	EconomyLoad     = "economy_load"
	ScriptCompile   = "script_compile"
	BattlEyeInit    = "battleye_init"
	BiKeyConflict   = "bikey_conflict"
	Unknown         = "unknown"
)

// MaxLines e o limite de linhas brutas guardadas no diagnostico.
const MaxLines = 20

// Diagnosis e gravado em instances.last_boot_failure_json.
type Diagnosis struct {
	Code     string   `json:"code"`
	Message  string   `json:"message"`
	Hint     string   `json:"hint,omitempty"`
	LogLines []string `json:"log_lines"`
	At       int64    `json:"at"`
}

type rule struct {
	code string
	re   *regexp.Regexp
	hint string
}

// rules em ordem de prioridade: a primeira que casar define o codigo.
var rules = []rule{
	{MissingAddon, regexp.MustCompile(`(?i)missing addon|requires addon`), "Verifique -mod=, a ordem de carga e dependencias (ex.: CF)."},
	{ScriptCompile, regexp.MustCompile(`(?i)can't compile|cannot compile|compile error|SCRIPT\s+\(E\)`), "Erro de script: veja o mod/arquivo citado no script_*.log."},
	{UnsignedPBO, regexp.MustCompile(`(?i)(bisign|signature).*(invalid|wrong|not found|missing)|(invalid|wrong).*(bisign|signature)`), "Verifique a .bikey do mod e verifySignatures."},
	{EconomyLoad, regexp.MustCompile(`(?i)(types|events|cfgeconomycore|cfgspawnabletypes|globals)\.xml.*(error|fail|unexpected)|(error|fail).*(types|events|cfgeconomycore|cfgspawnabletypes|globals)\.xml`), "XML da economia central invalido: veja o arquivo citado."},
	{ServerCfgSyntax, regexp.MustCompile(`(?i)serverdz\.cfg.*(error|syntax|unexpected)|config:.*(error|unexpected)`), "Erro de sintaxe no serverDZ.cfg gerado."},
	{PortInUse, regexp.MustCompile(`(?i)(bind|port).*(in use|failed|already)|server creation failed`), "Porta ocupada: veja o processo dono com o netcheck."},
	{BattlEyeInit, regexp.MustCompile(`(?i)battleye.*(fail|error|not (initialized|loaded))|BEServer.*(fail|not found)`), "Verifique server/battleye/BEServer_x64.dll (app_update validate) e o -BEpath."},
}

// Classify devolve o codigo e as linhas que casaram (no maximo MaxLines).
func Classify(lines []string) (code, hint string, matched []string) {
	for _, r := range rules {
		var hits []string
		for _, l := range lines {
			if r.re.MatchString(l) {
				hits = append(hits, strings.TrimSpace(l))
			}
		}
		if len(hits) > 0 {
			if len(hits) > MaxLines {
				hits = hits[len(hits)-MaxLines:]
			}
			return r.code, r.hint, hits
		}
	}
	return Unknown, "", nil
}

// TailNewest le as ultimas linhas do arquivo mais recente que casa com pattern em dir.
func TailNewest(dir, pattern string, maxBytes int64) []string {
	files, _ := filepath.Glob(filepath.Join(dir, pattern))
	if len(files) == 0 {
		return nil
	}
	slices.SortFunc(files, func(a, b string) int {
		ia, _ := os.Stat(a)
		ib, _ := os.Stat(b)
		if ia == nil || ib == nil {
			return 0
		}
		return ia.ModTime().Compare(ib.ModTime())
	})
	return tail(files[len(files)-1], maxBytes)
}

func tail(path string, maxBytes int64) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil
	}
	off := max(st.Size()-maxBytes, 0)
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return nil
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil
	}
	if off > 0 { // descarta a linha cortada no inicio
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			data = data[i+1:]
		}
	}
	var out []string
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		out = append(out, sc.Text())
	}
	return out
}

// Collect junta as ultimas linhas do .RPT, do script_*.log e do crash_*.log de profiles/.
func Collect(profilesDir string) []string {
	var lines []string
	for _, p := range []string{"*.RPT", "script_*.log", "crash_*.log"} {
		lines = append(lines, TailNewest(profilesDir, p, 128*1024)...)
	}
	return lines
}

// GracefulEnd informa se o .RPT mais recente termina com a marca de encerramento limpo do motor.
// Usado para classificar saidas, ja que o codigo de saida e -1 mesmo na parada graciosa (spec §5.5).
func GracefulEnd(profilesDir string) bool {
	lines := TailNewest(profilesDir, "*.RPT", 4096)
	for i := len(lines) - 1; i >= 0 && i >= len(lines)-10; i-- {
		if strings.Contains(lines[i], "Termination successfully completed") {
			return true
		}
	}
	return false
}
