package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/logtail"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/rcon"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/settings"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// SettingsControl e o que a API usa do servico de configuracao.
type SettingsControl interface {
	Current(ctx context.Context, id string) (settings.Snapshot, dbq.Instance, error)
	Set(ctx context.Context, id string, assignments []string, reason, by string) (settings.Result, error)
	ListMissions(ctx context.Context, id string) (settings.MissionsView, error)
	SetMission(ctx context.Context, id, mission, by string) (settings.MissionResult, error)
	Record(ctx context.Context, id, reason, by string) (int64, error)
	History(ctx context.Context, id string) ([]dbq.ConfigRevision, error)
	Diff(ctx context.Context, id string, a, b int64) (string, error)
	Restore(ctx context.Context, id string, rev int64, by string) (settings.Result, error)
}

// ConfigView e a resposta de GET /v1/instances/{id}/config.
type ConfigView struct {
	Snapshot       settings.Snapshot `json:"snapshot"`
	PendingRestart bool              `json:"pending_restart"`
	Keys           []string          `json:"keys"`
}

// ConfigSet e o corpo de POST /v1/instances/{id}/config.
type ConfigSet struct {
	Set    []string `json:"set"`
	Reason string   `json:"reason,omitempty"`
}

// MissionSet e o corpo exclusivo de PUT /v1/instances/{id}/config/mission.
type MissionSet struct {
	Mission string `json:"mission"`
}

// ConfigRestore e o corpo de POST .../config/restore.
type ConfigRestore struct {
	Rev int64 `json:"rev"`
}

// Revision e uma linha de "config history".
type Revision struct {
	Rev             int64   `json:"rev"`
	Reason          *string `json:"reason"`
	RestoredFromRev *int64  `json:"restored_from_rev"`
	CreatedBy       string  `json:"created_by"`
	CreatedAt       int64   `json:"created_at"`
}

// RConRequest e o corpo de POST /v1/instances/{id}/rcon.
type RConRequest struct {
	Command string `json:"command"`
}

// RConResponse e a resposta.
type RConResponse struct {
	Output string `json:"output"`
}

func (s *Server) routesSettings(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/instances/{id}/config", s.getConfig)
	mux.HandleFunc("POST /v1/instances/{id}/config", s.setConfig)
	mux.HandleFunc("GET /v1/instances/{id}/missions", s.listMissions)
	mux.HandleFunc("PUT /v1/instances/{id}/config/mission", s.setMission)
	mux.HandleFunc("GET /v1/instances/{id}/config/history", s.configHistory)
	mux.HandleFunc("GET /v1/instances/{id}/config/diff", s.configDiff)
	mux.HandleFunc("POST /v1/instances/{id}/config/restore", s.configRestore)
	mux.HandleFunc("POST /v1/instances/{id}/rcon", s.rconSend)
	mux.HandleFunc("GET /v1/instances/{id}/logs", s.logs)
	mux.HandleFunc("GET /v1/instances/{id}/logs/files", s.logFiles)
}

// revision grava uma revisao depois de mudancas feitas fora de config set (mods, criacao).
func (s *Server) revision(r *http.Request, id, reason string) {
	if s.Settings == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(s.opCtx()), 5*time.Second)
	defer cancel()
	if _, err := s.Settings.Record(ctx, id, reason, actorOf(r)); err != nil {
		s.Log.Warn("revisao de configuracao nao gravada", "instance", id, "err", err)
	}
}

func (s *Server) settingsOrErr(w http.ResponseWriter) bool {
	if s.Settings == nil {
		writeErr(w, cli.Codef(cli.ExitError, "configuracao indisponivel"))
		return false
	}
	return true
}

func (s *Server) getConfig(w http.ResponseWriter, r *http.Request) {
	if !s.settingsOrErr(w) {
		return
	}
	snap, inst, err := s.Settings.Current(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ConfigView{Snapshot: snap, PendingRestart: inst.ConfigPendingRestart == 1, Keys: settings.Keys()})
}

func (s *Server) setConfig(w http.ResponseWriter, r *http.Request) {
	var req ConfigSet
	if !s.settingsOrErr(w) || !decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	for _, a := range req.Set { // trocar senhas e rotacao de segredo: MFA em acesso remoto (spec §3.4)
		if k := keyOf(a); k == "password" || k == "admin_password" || k == "rcon_password" {
			if err := s.stepUp(r, principalOf(r)); err != nil {
				s.recordDenied(r, id, "config.set "+k, err)
				writeErr(w, err)
				return
			}
			break
		}
	}
	res, err := s.Settings.Set(s.opCtx(), id, req.Set, req.Reason, actorOf(r))
	// Auditoria so com as chaves (nunca os valores, que podem ser senhas).
	keys := make([]string, 0, len(req.Set))
	for _, a := range req.Set {
		keys = append(keys, keyOf(a))
	}
	s.record(r, id, "config.set", err, map[string]any{"keys": keys, "reason": req.Reason, "rev": res.Rev})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// keyOf e a chave normalizada de uma atribuicao chave=valor.
func keyOf(a string) string {
	k, _, _ := strings.Cut(a, "=")
	return strings.ToLower(strings.TrimSpace(k))
}

// decodeStrict decodifica JSON rejeitando campos desconhecidos e objetos extras.
func decodeStrict(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeErr(w, cli.Codef(cli.ExitUsage, "corpo invalido: %v", err))
		return false
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeErr(w, cli.Codef(cli.ExitUsage, "corpo invalido: conteudo extra apos o objeto JSON"))
		return false
	}
	return true
}

func (s *Server) listMissions(w http.ResponseWriter, r *http.Request) {
	if !s.settingsOrErr(w) {
		return
	}
	view, err := s.Settings.ListMissions(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) setMission(w http.ResponseWriter, r *http.Request) {
	if !s.settingsOrErr(w) {
		return
	}
	var req MissionSet
	if !decodeStrict(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	res, err := s.Settings.SetMission(s.opCtx(), id, req.Mission, actorOf(r))
	if err != nil {
		writeErr(w, err)
		return
	}
	if res.Changed {
		s.record(r, id, "instance.mission_change", nil, map[string]any{
			"previous_mission": res.PreviousMission,
			"mission":          res.Mission,
			"rev":              res.Rev,
			"pending_restart":  res.PendingRestart,
		})
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) configHistory(w http.ResponseWriter, r *http.Request) {
	if !s.settingsOrErr(w) {
		return
	}
	hist, err := s.Settings.History(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	out := make([]Revision, 0, len(hist))
	for _, h := range hist {
		out = append(out, Revision{Rev: h.Rev, Reason: h.Reason, RestoredFromRev: h.RestoredFromRev, CreatedBy: h.CreatedBy, CreatedAt: h.CreatedAt})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) configDiff(w http.ResponseWriter, r *http.Request) {
	if !s.settingsOrErr(w) {
		return
	}
	a, err := strconv.ParseInt(r.URL.Query().Get("rev"), 10, 64)
	if err != nil || a < 1 {
		writeErr(w, cli.Codef(cli.ExitUsage, "rev invalida"))
		return
	}
	b, _ := strconv.ParseInt(r.URL.Query().Get("rev2"), 10, 64)
	diff, err := s.Settings.Diff(r.Context(), r.PathValue("id"), a, b)
	if err != nil {
		writeErr(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte(diff)) //nolint:gosec // texto puro com nosniff, nunca HTML
}

func (s *Server) configRestore(w http.ResponseWriter, r *http.Request) {
	var req ConfigRestore
	if !s.settingsOrErr(w) || !decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	res, err := s.Settings.Restore(s.opCtx(), id, req.Rev, actorOf(r))
	s.record(r, id, "config.restore", err, map[string]any{"rev": req.Rev, "new_rev": res.Rev})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) rconSend(w http.ResponseWriter, r *http.Request) {
	var req RConRequest
	if !decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	if err := checkRConCommand(req.Command); err != nil {
		writeErr(w, err)
		return
	}
	out, err := s.Sup.RCon(s.opCtx(), id, req.Command)
	s.record(r, id, "rcon.send", err, map[string]any{"command": req.Command})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, RConResponse{Output: out})
}

// logs devolve as ultimas linhas do log e, com follow=1, continua transmitindo ate o cliente fechar.
func (s *Server) logs(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	inst, err := s.Store.R.GetInstance(r.Context(), id)
	if err != nil {
		writeErr(w, cli.Codef(cli.ExitUsage, "instancia %s nao existe", id))
		return
	}
	kind := r.URL.Query().Get("type")
	if kind == "" {
		kind = "rpt"
	}
	lines, _ := strconv.Atoi(r.URL.Query().Get("lines"))
	if lines <= 0 || lines > 10000 {
		lines = 200
	}
	follow := r.URL.Query().Get("follow") == "1" && r.URL.Query().Get("file") == ""
	if follow {
		releaseFollow, limitReason, ok := s.acquireLogFollow(principalOf(r), id)
		if !ok {
			writeJSON(w, http.StatusTooManyRequests, Error{Message: limitReason, ExitCode: cli.ExitAuth})
			return
		}
		defer releaseFollow()
		clearReadDeadline(w)
	}
	dir := filepath.Join(inst.RootPath, "profiles")
	var path string
	if file := r.URL.Query().Get("file"); file != "" {
		// Leitura historica somente leitura: allowlist estrita (.rpt, .log, .adm), sem traversal nem symlinks/junctions.
		path, err = logtail.SafeFilePath(dir, file)
		if err != nil {
			writeErr(w, cli.Codef(cli.ExitUsage, "arquivo de log invalido: %v", err))
			return
		}
	} else {
		path, err = logtail.Newest(dir, kind)
		if err != nil {
			writeErr(w, cli.Codef(cli.ExitUsage, "nenhum log %s em %s", kind, dir))
			return
		}
	}
	data, offset, err := logtail.Tail(path, lines)
	if err != nil {
		writeErr(w, err)
		return
	}
	redact := principalOf(r).RoleFor(id) < auth.RoleModerator
	if redact {
		data = redactLogBytes(data)
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(data) //nolint:gosec // log em texto puro com nosniff, nunca HTML
	if !follow {
		return
	}
	flusher, _ := w.(http.Flusher)
	var out io.Writer = w
	var rw *redactingLogWriter
	if redact {
		rw = &redactingLogWriter{dst: w}
		out = rw
	}
	flush := func() {
		if rw != nil {
			_ = rw.Flush()
		}
		if flusher != nil {
			flusher.Flush()
		}
	}
	flush()
	_ = logtail.Follow(r.Context(), dir, kind, path, offset, out, flush, 500*time.Millisecond)
}

// redactLogBytes aplica rcon.RedactServerMessage linha a linha preservando quebras de linha (\r\n ou \n)
// e timestamps, espelhando a redacao de IPv4, IPv6 e GUIDs do console WebSocket (ADR-06).
func redactLogBytes(data []byte) []byte {
	if len(data) == 0 {
		return data
	}
	var b strings.Builder
	b.Grow(len(data))
	for len(data) > 0 {
		i := bytes.IndexByte(data, '\n')
		var line []byte
		hasNL := false
		if i >= 0 {
			line = data[:i]
			data = data[i+1:]
			hasNL = true
		} else {
			line = data
			data = nil
		}
		hasCR := bytes.HasSuffix(line, []byte{'\r'})
		if hasCR {
			line = line[:len(line)-1]
		}
		b.WriteString(rcon.RedactServerMessage(string(line)))
		if hasCR {
			b.WriteByte('\r')
		}
		if hasNL {
			b.WriteByte('\n')
		}
	}
	return []byte(b.String())
}

// redactingLogWriter aplica rcon.RedactServerMessage linha a linha no modo follow=1.
type redactingLogWriter struct {
	dst io.Writer
	buf bytes.Buffer
}

func (rw *redactingLogWriter) Write(p []byte) (int, error) {
	rw.buf.Write(p)
	for {
		data := rw.buf.Bytes()
		idx := bytes.IndexByte(data, '\n')
		if idx < 0 {
			break
		}
		line := data[:idx]
		hasCR := bytes.HasSuffix(line, []byte{'\r'})
		if hasCR {
			line = line[:len(line)-1]
		}
		redacted := rcon.RedactServerMessage(string(line))
		rw.buf.Next(idx + 1)
		if hasCR {
			redacted += "\r\n"
		} else {
			redacted += "\n"
		}
		if _, err := io.WriteString(rw.dst, redacted); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

func (rw *redactingLogWriter) Flush() error {
	if rw.buf.Len() == 0 {
		return nil
	}
	rest := rw.buf.String()
	rw.buf.Reset()
	_, err := io.WriteString(rw.dst, rcon.RedactServerMessage(rest))
	return err
}

// checkRConCommand recusa comandos vazios, longos ou com caracteres de controle (uma quebra de
// linha nao pode virar um segundo comando) e o RConPassword do BattlEye: a senha RCon e gerenciada
// pelo ToxicLoopZ (config set rcon_password, com MFA) e o comando a gravaria na auditoria.
func checkRConCommand(c string) error {
	if strings.TrimSpace(c) == "" {
		return cli.Codef(cli.ExitUsage, "comando vazio")
	}
	if len(c) > 512 {
		return cli.Codef(cli.ExitUsage, "comando com mais de 512 caracteres")
	}
	for _, r := range c {
		if r < 0x20 || r == 0x7f {
			return cli.Codef(cli.ExitUsage, "comando com caracteres de controle (quebra de linha, tab)")
		}
	}
	if f := strings.Fields(c); strings.EqualFold(f[0], "rconpassword") {
		return cli.Codef(cli.ExitUsage, "use 'config set rcon_password' para trocar a senha RCon")
	}
	return nil
}
