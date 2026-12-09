package api

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/user"
	"strings"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/jobs"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/mods"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/provision"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/servicecontrol"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/settings"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/updates"
)

// Client fala com o daemon pelo pipe local.
// CLIKeyEnv e a variavel com a API key da CLI em acesso remoto (spec §7.2).
const CLIKeyEnv = "ORD_CLI_API_KEY"

type Client struct {
	hc    *http.Client
	actor string
	base  string // "http://ordd" no pipe; a URL do daemon em acesso remoto
	token string // API key (so remoto)
}

// NewClient cria um cliente. apiURL vazio usa o pipe padrao; "pipe:<nome>" escolhe outro pipe.
// URLs https:// sao do acesso remoto da F2.
func NewClient(apiURL string) (*Client, error) {
	name := DefaultPipe
	switch {
	case apiURL == "":
	case strings.HasPrefix(apiURL, "pipe:"):
		name = strings.TrimPrefix(apiURL, "pipe:")
	case strings.HasPrefix(apiURL, "https://"), strings.HasPrefix(apiURL, "http://"):
		return newRemoteClient(apiURL)
	default:
		return nil, cli.Codef(cli.ExitUsage, "--api-url invalido: %s", apiURL)
	}
	actor := "desconhecido"
	if u, err := user.Current(); err == nil {
		actor = u.Username
	}
	return &Client{
		actor: actor,
		base:  "http://ordd",
		hc: &http.Client{Transport: &http.Transport{
			DialContext:       func(ctx context.Context, _, _ string) (net.Conn, error) { return dialPipe(ctx, name) },
			DisableKeepAlives: true,
		}},
	}, nil
}

// newRemoteClient fala com a API HTTP do ordd [F2] usando a API key de ORD_CLI_API_KEY. HTTP sem
// TLS so e aceito para o loopback (tunel ou proxy local); fora dele a key iria em texto puro.
func newRemoteClient(apiURL string) (*Client, error) {
	u, err := url.Parse(strings.TrimRight(apiURL, "/"))
	if err != nil || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" {
		return nil, cli.Codef(cli.ExitUsage, "--api-url invalido: %s (use https://host[:porta])", apiURL)
	}
	if u.Scheme == "http" {
		host := u.Hostname()
		if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return nil, cli.Codef(cli.ExitUsage, "http:// so para 127.0.0.1/localhost; use https:// para %s", host)
		}
	}
	key := strings.TrimSpace(os.Getenv(CLIKeyEnv))
	if key == "" {
		return nil, cli.Codef(cli.ExitAuth, "acesso remoto exige a API key em %s (crie com ordd auth create-key)", CLIKeyEnv)
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	return &Client{hc: &http.Client{Transport: tr}, base: u.Scheme + "://" + u.Host, token: key}, nil
}

// prepare completa a requisicao: X-Ord-Actor no pipe, Bearer da API key no remoto.
func (c *Client) prepare(req *http.Request) {
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
		return
	}
	req.Header.Set(ActorHeader, c.actor)
}

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	return c.doHeaders(ctx, method, path, body, nil, out)
}

func (c *Client) doHeaders(ctx context.Context, method, path string, body any, headers map[string]string, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return err
	}
	c.prepare(req)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return cli.WithCode(cli.ExitDaemonUnreachable, fmt.Errorf("ordd inacessivel em %s: %w", c.where(), err))
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return cli.WithCode(cli.ExitDaemonUnreachable, err)
	}
	if resp.StatusCode >= 300 {
		var e Error
		if json.Unmarshal(data, &e) == nil && e.Message != "" {
			if e.ExitCode == 0 {
				e.ExitCode = cli.ExitError
			}
			if len(e.Details) > 0 {
				return cli.WithCode(e.ExitCode, &RemoteError{Msg: e.Message, Details: e.Details})
			}
			return cli.Codef(e.ExitCode, "%s", e.Message)
		}
		return cli.Codef(cli.ExitError, "ordd respondeu %s", resp.Status)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("resposta invalida do ordd: %w", err)
		}
	}
	return nil
}

func (c *Client) Health(ctx context.Context) (Health, error) {
	var h Health
	return h, c.do(ctx, http.MethodGet, "/v1/health", nil, &h)
}

func (c *Client) ListInstances(ctx context.Context) ([]Instance, error) {
	var out []Instance
	return out, c.do(ctx, http.MethodGet, "/v1/instances", nil, &out)
}

func (c *Client) GetInstance(ctx context.Context, id string) (Instance, error) {
	var out Instance
	return out, c.do(ctx, http.MethodGet, "/v1/instances/"+id, nil, &out)
}

// StartAsync solicita o start (202 Accepted) e devolve o job_id para acompanhamento.
func (c *Client) StartAsync(ctx context.Context, id string) (JobRef, error) {
	var out JobRef
	return out, c.do(ctx, http.MethodPost, "/v1/instances/"+id+"/start", nil, &out)
}

// StopAsync solicita a parada (202 Accepted) e devolve o job_id para acompanhamento.
func (c *Client) StopAsync(ctx context.Context, id string, req StopRequest) (JobRef, error) {
	var out JobRef
	return out, c.do(ctx, http.MethodPost, "/v1/instances/"+id+"/stop", req, &out)
}

// RestartAsync solicita o restart (202 Accepted) e devolve o job_id para acompanhamento.
func (c *Client) RestartAsync(ctx context.Context, id string, req RestartRequest) (JobRef, error) {
	var out JobRef
	return out, c.do(ctx, http.MethodPost, "/v1/instances/"+id+"/restart", req, &out)
}

// WaitInstanceJob aguarda um job da fila 'instance' (start/stop/restart) terminar e devolve o estado atualizado da instancia.
func (c *Client) WaitInstanceJob(ctx context.Context, instanceID, jobID string) (Instance, error) {
	wait := 25 * time.Millisecond
	for {
		j, err := c.GetJob(ctx, jobID)
		if err != nil {
			return Instance{}, err
		}
		if jobs.Terminal(j.Status) {
			if j.Status != jobs.StatusCompleted {
				code := j.ExitCode
				if code == 0 {
					code = cli.ExitError
				}
				msg := "operacao falhou"
				if j.Error != nil && *j.Error != "" {
					msg = *j.Error
				}
				return Instance{}, cli.Codef(code, "%s", msg)
			}
			return c.GetInstance(ctx, instanceID)
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return Instance{}, ctx.Err()
		case <-t.C:
		}
		if wait < 250*time.Millisecond {
			wait = min(wait*2, 250*time.Millisecond)
		}
	}
}

func (c *Client) Start(ctx context.Context, id string) (Instance, error) {
	ref, err := c.StartAsync(ctx, id)
	if err != nil {
		return Instance{}, err
	}
	return c.WaitInstanceJob(ctx, id, ref.JobID)
}

func (c *Client) Stop(ctx context.Context, id string, force bool) (Instance, error) {
	return c.StopWith(ctx, id, StopRequest{Force: force})
}

func (c *Client) Relink(ctx context.Context, id string) (RelinkResult, error) {
	var out RelinkResult
	return out, c.do(ctx, http.MethodPost, "/v1/instances/"+id+"/relink", nil, &out)
}

func (c *Client) VerifyAudit(ctx context.Context) (AuditVerify, error) {
	var out AuditVerify
	return out, c.do(ctx, http.MethodGet, "/v1/audit/verify", nil, &out)
}

// CreateInstance enfileira a criacao e o deploy de uma instancia.
func (c *Client) CreateInstance(ctx context.Context, req CreateInstance) (JobRef, error) {
	var out JobRef
	return out, c.do(ctx, http.MethodPost, "/v1/instances", req, &out)
}

// CreateInstance e o corpo de POST /v1/instances (igual a provision.CreateRequest).
type CreateInstance struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Map           string `json:"map,omitempty"`
	Template      string `json:"template,omitempty"`
	Branch        string `json:"branch,omitempty"`
	MaxPlayers    int    `json:"max_players,omitempty"`
	AdminPassword string `json:"admin_password,omitempty"`
}

func (c *Client) Deploy(ctx context.Context, id string) (JobRef, error) {
	var out JobRef
	return out, c.do(ctx, http.MethodPost, "/v1/instances/"+id+"/deploy", nil, &out)
}

func (c *Client) ListJobs(ctx context.Context, queue string, limit int) ([]Job, error) {
	var out []Job
	return out, c.do(ctx, http.MethodGet, fmt.Sprintf("/v1/jobs?queue=%s&limit=%d", queue, limit), nil, &out)
}

func (c *Client) GetJob(ctx context.Context, id string) (Job, error) {
	var out Job
	return out, c.do(ctx, http.MethodGet, "/v1/jobs/"+id, nil, &out)
}

func (c *Client) CancelJob(ctx context.Context, id string) (Job, error) {
	var out Job
	return out, c.do(ctx, http.MethodPost, "/v1/jobs/"+id+"/cancel", nil, &out)
}

// AddMod e o corpo de POST /v1/instances/{id}/mods.
type AddMod struct {
	Ref   string `json:"ref"`
	Type  string `json:"type"`
	Order int    `json:"order,omitempty"`
	Keys  *bool  `json:"keys,omitempty"`
}

// AddedMod e a resposta.
type AddedMod struct {
	WorkshopID    string  `json:"workshop_id"`
	Name          string  `json:"name"`
	ActiveVersion *string `json:"active_version"`
	JobID         string  `json:"job_id,omitempty"`
}

func (c *Client) AddMod(ctx context.Context, instance string, req AddMod) (AddedMod, error) {
	var out AddedMod
	return out, c.do(ctx, http.MethodPost, "/v1/instances/"+instance+"/mods", req, &out)
}

func (c *Client) RemoveMod(ctx context.Context, instance, mod string) error {
	return c.do(ctx, http.MethodDelete, "/v1/instances/"+instance+"/mods/"+mod, nil, nil)
}

func (c *Client) ReorderMods(ctx context.Context, instance string, req ReorderRequest) (Instance, error) {
	var out Instance
	return out, c.do(ctx, http.MethodPost, "/v1/instances/"+instance+"/mods/reorder", req, &out)
}

func (c *Client) PinMod(ctx context.Context, instance, mod, version string) (string, error) {
	var out PinRequest
	return out.Version, c.do(ctx, http.MethodPost, "/v1/instances/"+instance+"/mods/"+mod+"/pin", PinRequest{Version: version}, &out)
}

// CheckMods consulta o Workshop sem baixar (instance vazio = todos os mods em uso).
func (c *Client) CheckMods(ctx context.Context, instance string) ([]updates.ModCheck, error) {
	var out []updates.ModCheck
	path := "/v1/mods/check"
	if instance != "" {
		path = "/v1/instances/" + instance + "/mods/check"
	}
	return out, c.do(ctx, http.MethodPost, path, nil, &out)
}

// SyncMods baixa e aplica as versoes novas da instancia.
func (c *Client) SyncMods(ctx context.Context, instance string, immediate bool) (updates.SyncResult, error) {
	var out updates.SyncResult
	return out, c.do(ctx, http.MethodPost, "/v1/instances/"+instance+"/mods/sync", SyncRequest{Immediate: immediate}, &out)
}

func (c *Client) UnpinMod(ctx context.Context, instance, mod string) error {
	return c.do(ctx, http.MethodDelete, "/v1/instances/"+instance+"/mods/"+mod+"/pin", nil, nil)
}

func (c *Client) ModVersions(ctx context.Context, mod string) ([]ModVersion, error) {
	var out []ModVersion
	return out, c.do(ctx, http.MethodGet, "/v1/mods/"+mod+"/versions", nil, &out)
}

func (c *Client) ImportLocal(ctx context.Context, req LocalImport) (LocalImported, error) {
	var out LocalImported
	return out, c.do(ctx, http.MethodPost, "/v1/mods/local", req, &out)
}

// AuthResult espelha mods.AuthResult.
type AuthResult struct {
	OK        bool   `json:"ok"`
	NeedGuard bool   `json:"need_guard"`
	User      string `json:"user"` // conta usada (ORD_STEAM_USER quando a CLI nao informa)
}

func (c *Client) SteamAuth(ctx context.Context, req SteamAuth) (AuthResult, error) {
	var out AuthResult
	return out, c.do(ctx, http.MethodPost, "/v1/steam/auth", req, &out)
}

// StopWith para com avisos e/ou forca.
func (c *Client) StopWith(ctx context.Context, id string, req StopRequest) (Instance, error) {
	ref, err := c.StopAsync(ctx, id, req)
	if err != nil {
		return Instance{}, err
	}
	return c.WaitInstanceJob(ctx, id, ref.JobID)
}

func (c *Client) Restart(ctx context.Context, id string, req RestartRequest) (Instance, error) {
	ref, err := c.RestartAsync(ctx, id, req)
	if err != nil {
		return Instance{}, err
	}
	return c.WaitInstanceJob(ctx, id, ref.JobID)
}

// DepotVersion espelha mods.VersionInfo.
type DepotVersion struct {
	WorkshopID string   `json:"workshop_id"`
	Name       string   `json:"name"`
	Source     string   `json:"source"`
	Version    string   `json:"version"`
	Path       string   `json:"path"`
	SizeBytes  int64    `json:"size_bytes"`
	UsedBy     []string `json:"used_by"`
	Collect    bool     `json:"collect"`
}

func (c *Client) DepotStatus(ctx context.Context) ([]DepotVersion, error) {
	var out []DepotVersion
	return out, c.do(ctx, http.MethodGet, "/v1/depot", nil, &out)
}

func (c *Client) DepotGC(ctx context.Context, dryRun bool) ([]DepotVersion, error) {
	var out []DepotVersion
	return out, c.do(ctx, http.MethodPost, "/v1/depot/gc", GCRequest{DryRun: dryRun}, &out)
}

func (c *Client) DeleteMod(ctx context.Context, workshopID string) (mods.DeleteResult, error) {
	var out mods.DeleteResult
	return out, c.do(ctx, http.MethodDelete, "/v1/mods/"+url.PathEscape(workshopID), nil, &out)
}

func (c *Client) DeleteModsBatch(ctx context.Context, req DeleteModsBatchRequest) (mods.DeleteBatchResult, error) {
	var out mods.DeleteBatchResult
	return out, c.do(ctx, http.MethodPost, "/v1/mods/delete-batch", req, &out)
}

func (c *Client) Collection(ctx context.Context, ref string) (CollectionResponse, error) {
	var out CollectionResponse
	return out, c.do(ctx, http.MethodGet, "/v1/workshop/"+url.PathEscape(ref)+"/collection", nil, &out)
}

// BackupResult espelha backup.Backup.
type BackupResult struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Consistency string `json:"consistency"`
	Path        string `json:"path"`
	SizeBytes   int64  `json:"size_bytes"`
	Files       int    `json:"files"`
	Skipped     int    `json:"skipped"`
}

// WipeResult espelha backup.WipeResult.
type WipeResult struct {
	ID             string `json:"id"`
	Mode           string `json:"mode"`
	StorageRelPath string `json:"storage_rel_path"`
	Path           string `json:"path"`
	SizeBytes      int64  `json:"size_bytes"`
}

// CleanupResult espelha backup.CleanupResult.
type CleanupResult struct {
	Items []struct {
		Category string `json:"category"`
		Path     string `json:"path"`
		Size     int64  `json:"size"`
	} `json:"items"`
	Freed   int64    `json:"freed_bytes"`
	Skipped []string `json:"skipped"`
}

func (c *Client) CreateBackup(ctx context.Context, id string, req BackupRequest) (BackupResult, error) {
	var out BackupResult
	return out, c.do(ctx, http.MethodPost, "/v1/instances/"+id+"/backups", req, &out)
}

func (c *Client) ListBackups(ctx context.Context, id string) ([]BackupItem, error) {
	var out []BackupItem
	return out, c.do(ctx, http.MethodGet, "/v1/instances/"+id+"/backups", nil, &out)
}

func (c *Client) RestoreBackup(ctx context.Context, id, backupID string) (BackupResult, error) {
	var out BackupResult
	return out, c.do(ctx, http.MethodPost, "/v1/instances/"+id+"/backups/"+backupID+"/restore", nil, &out)
}

func (c *Client) Wipe(ctx context.Context, id, mode string) (WipeResult, error) {
	var out WipeResult
	return out, c.do(ctx, http.MethodPost, "/v1/instances/"+id+"/wipe", WipeRequest{Mode: mode}, &out)
}

// DeleteInstance exclui a instancia; com purge apaga tambem a pasta dela.
func (c *Client) DeleteInstance(ctx context.Context, id string, purge bool) (provision.Deleted, error) {
	var out provision.Deleted
	path := "/v1/instances/" + id
	if purge {
		path += "?purge=1"
	}
	return out, c.do(ctx, http.MethodDelete, path, nil, &out)
}

func (c *Client) WipeUndo(ctx context.Context, id string) (WipeResult, error) {
	var out WipeResult
	return out, c.do(ctx, http.MethodPost, "/v1/instances/"+id+"/wipe-undo", nil, &out)
}

func (c *Client) Cleanup(ctx context.Context, id string, req CleanupRequest) (CleanupResult, error) {
	var out CleanupResult
	return out, c.do(ctx, http.MethodPost, "/v1/instances/"+id+"/cleanup", req, &out)
}

func (c *Client) GetConfig(ctx context.Context, id string) (ConfigView, error) {
	var out ConfigView
	return out, c.do(ctx, http.MethodGet, "/v1/instances/"+id+"/config", nil, &out)
}

func (c *Client) SetConfig(ctx context.Context, id string, req ConfigSet) (settings.Result, error) {
	var out settings.Result
	return out, c.do(ctx, http.MethodPost, "/v1/instances/"+id+"/config", req, &out)
}

func (c *Client) ListMissions(ctx context.Context, id string) (settings.MissionsView, error) {
	var out settings.MissionsView
	return out, c.do(ctx, http.MethodGet, "/v1/instances/"+url.PathEscape(id)+"/missions", nil, &out)
}

func (c *Client) SetMission(ctx context.Context, id, mission, otp string) (settings.MissionResult, error) {
	var out settings.MissionResult
	var hdr map[string]string
	if code := strings.TrimSpace(otp); code != "" {
		hdr = map[string]string{OTPHeader: code}
	}
	return out, c.doHeaders(ctx, http.MethodPut, "/v1/instances/"+url.PathEscape(id)+"/config/mission", MissionSet{Mission: mission}, hdr, &out)
}

func (c *Client) ConfigHistory(ctx context.Context, id string) ([]Revision, error) {
	var out []Revision
	return out, c.do(ctx, http.MethodGet, "/v1/instances/"+id+"/config/history", nil, &out)
}

func (c *Client) ConfigRestore(ctx context.Context, id string, rev int64) (settings.Result, error) {
	var out settings.Result
	return out, c.do(ctx, http.MethodPost, "/v1/instances/"+id+"/config/restore", ConfigRestore{Rev: rev}, &out)
}

func (c *Client) RCon(ctx context.Context, id, command string) (string, error) {
	var out RConResponse
	return out.Output, c.do(ctx, http.MethodPost, "/v1/instances/"+id+"/rcon", RConRequest{Command: command}, &out)
}

// Text faz um GET que devolve texto (diff) ou um fluxo (logs -f) e copia para w.
func (c *Client) Text(ctx context.Context, path string, w io.Writer) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return err
	}
	c.prepare(req)
	resp, err := c.hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return cli.WithCode(cli.ExitDaemonUnreachable, fmt.Errorf("ordd inacessivel em %s: %w", c.where(), err))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		var e Error
		if json.NewDecoder(resp.Body).Decode(&e) == nil && e.Message != "" {
			return cli.Codef(max(e.ExitCode, 1), "%s", e.Message)
		}
		return cli.Codef(cli.ExitError, "ordd respondeu %s", resp.Status)
	}
	_, err = io.Copy(w, resp.Body)
	if ctx.Err() != nil {
		return nil // Ctrl+C no logs -f
	}
	return err
}

// where descreve o destino nas mensagens de erro (sem a API key).
func (c *Client) where() string {
	if c.token == "" {
		return "o pipe local (o daemon esta rodando?)"
	}
	return c.base
}

// RemoteError e um erro do daemon com dados extras (ex.: problemas de validacao, conflitos).
type RemoteError struct {
	Msg     string
	Details json.RawMessage
}

func (e *RemoteError) Error() string { return e.Msg }

// ---------- editor de conteudo [F3] ----------

func (c *Client) ContentStatus(ctx context.Context, id string) (content.Status, error) {
	var out content.Status
	return out, c.do(ctx, http.MethodGet, "/v1/instances/"+id+"/content", nil, &out)
}

func (c *Client) ContentValidate(ctx context.Context, id string) ([]content.Problem, error) {
	var out []content.Problem
	return out, c.do(ctx, http.MethodGet, "/v1/instances/"+id+"/content/validate", nil, &out)
}

func (c *Client) ContentPublish(ctx context.Context, id string, restart bool) (content.PublishResult, error) {
	var out content.PublishResult
	return out, c.do(ctx, http.MethodPost, "/v1/instances/"+id+"/content/publish", ContentPublish{Restart: restart}, &out)
}

func (c *Client) ContentDiff(ctx context.Context, id, rel string) (content.ThreeWay, error) {
	var out content.ThreeWay
	return out, c.do(ctx, http.MethodGet, "/v1/instances/"+id+"/content/diff?path="+url.QueryEscape(rel), nil, &out)
}

func (c *Client) ContentHistory(ctx context.Context, id, rel string) ([]content.Revision, error) {
	var out []content.Revision
	return out, c.do(ctx, http.MethodGet, "/v1/instances/"+id+"/content/history?path="+url.QueryEscape(rel), nil, &out)
}

func (c *Client) ContentRevert(ctx context.Context, id string, req ContentRevert) (ContentReverted, error) {
	var out ContentReverted
	return out, c.do(ctx, http.MethodPost, "/v1/instances/"+id+"/content/revert", req, &out)
}

func (c *Client) ContentDiscard(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/instances/"+id+"/content", nil, nil)
}

func (c *Client) ContentFix(ctx context.Context, id string, req ContentFix) (ContentReverted, error) {
	var out ContentReverted
	return out, c.do(ctx, http.MethodPost, "/v1/instances/"+id+"/content/fix", req, &out)
}

func (c *Client) ContentValidateDefer(ctx context.Context, id string, req content.DeferProblemRequest) (content.ValidatorPendingRule, error) {
	var out content.ValidatorPendingRule
	return out, c.do(ctx, http.MethodPost, "/v1/instances/"+id+"/content/validate/defer", req, &out)
}

func (c *Client) ContentValidateDeferBatch(ctx context.Context, id string, req content.DeferProblemsRequest) (content.DeferProblemsResult, error) {
	var out content.DeferProblemsResult
	return out, c.do(ctx, http.MethodPost, "/v1/instances/"+id+"/content/validate/defer", req, &out)
}

func (c *Client) ContentValidateUndefer(ctx context.Context, id, fingerprint string) (ValidatorUndeferResponse, error) {
	var out ValidatorUndeferResponse
	return out, c.do(ctx, http.MethodDelete, "/v1/instances/"+id+"/content/validate/defer/"+url.PathEscape(fingerprint), nil, &out)
}

func (c *Client) ContentValidateUndeferBatch(ctx context.Context, id string, req content.UndeferProblemsRequest) (content.UndeferProblemsResult, error) {
	var out content.UndeferProblemsResult
	return out, c.do(ctx, http.MethodPost, "/v1/instances/"+id+"/content/validate/undefer", req, &out)
}

func (c *Client) ServiceStatus(ctx context.Context) (servicecontrol.Status, error) {
	var out servicecontrol.Status
	return out, c.do(ctx, http.MethodGet, "/v1/service/status", nil, &out)
}
