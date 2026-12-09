// Package alerts envia alertas para um webhook do Discord [F2] (spec §2.3, §8.1).
//
// O servico observa o banco (quedas, crash loop, travamentos, jobs com falha), recebe eventos do
// supervisor (restart por memoria) e publica uma vez por dia a ancora da auditoria: o hash mais
// recente da cadeia, guardado fora do host, permite provar depois que o ord.db nao foi reescrito.
package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
)

// Cores dos embeds.
const (
	colorBad  = 0xE5383B
	colorWarn = 0xF2A93B
	colorOK   = 0x5BD68C
	colorInfo = 0x8C8C8C
)

// Message e um alerta.
type Message struct {
	Title    string
	Text     string
	Color    int
	Instance string
}

// ValidateWebhook aceita so webhooks HTTPS do Discord (o valor e sensivel e nunca vai para log).
func ValidateWebhook(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" {
		return errors.New("ORD_DISCORD_WEBHOOK_URL precisa ser uma URL https")
	}
	host := strings.ToLower(u.Hostname())
	if host != "discord.com" && host != "discordapp.com" && !strings.HasSuffix(host, ".discord.com") {
		return errors.New("ORD_DISCORD_WEBHOOK_URL precisa apontar para discord.com")
	}
	if !strings.HasPrefix(u.Path, "/api/webhooks/") {
		return errors.New("ORD_DISCORD_WEBHOOK_URL precisa ser um webhook (/api/webhooks/...)")
	}
	return nil
}

// Service envia os alertas. Sem URL, Notify e Run nao fazem nada.
type Service struct {
	URL      string
	Store    *store.Store
	HTTP     *http.Client
	Log      *slog.Logger
	Interval time.Duration // leitura do banco; padrao 5 s
	Anchor   time.Duration // ancora da auditoria; padrao 24 h
	// FirstAnchor e a espera ate a primeira ancora depois do boot; padrao 1 min.
	FirstAnchor time.Duration
	Now         func() time.Time

	queue  chan Message
	paused atomic.Bool
}

// SetPaused pausa ou retoma o envio e o monitoramento de alertas Discord.
func (s *Service) SetPaused(p bool) { s.paused.Store(p) }

// Paused informa se o subsistema de alertas esta pausado.
func (s *Service) Paused() bool { return s.paused.Load() }

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) init() {
	if s.queue == nil {
		s.queue = make(chan Message, 100)
	}
	if s.HTTP == nil {
		s.HTTP = &http.Client{Timeout: 10 * time.Second}
	}
	if s.Log == nil {
		s.Log = slog.New(slog.DiscardHandler)
	}
	if s.Interval <= 0 {
		s.Interval = 5 * time.Second
	}
	if s.Anchor <= 0 {
		s.Anchor = 24 * time.Hour
	}
	if s.FirstAnchor <= 0 {
		s.FirstAnchor = time.Minute
	}
}

// Enabled diz se ha webhook configurado.
func (s *Service) Enabled() bool { return s != nil && s.URL != "" }

// Notify enfileira um alerta sem bloquear (fila cheia descarta).
func (s *Service) Notify(m Message) {
	if !s.Enabled() || s.paused.Load() {
		return
	}
	select {
	case s.queue <- m:
	default:
		s.Log.Warn("fila de alertas cheia; alerta descartado", "title", m.Title)
	}
}

// Event adapta supervisor.Options.OnEvent.
func (s *Service) Event(id, action string, meta map[string]any) {
	switch action {
	case "instance.mem_restart":
		s.Notify(Message{Title: "Restart por memória", Instance: id, Color: colorWarn,
			Text: fmt.Sprintf("Uso de memória %v MB acima do limite de %v MB; restart seguro com avisos.", meta["private_mb"], meta["limit_mb"])})
	case "content.publish_conflict":
		s.Notify(Message{Title: "Conflito na publicação de conteúdo", Instance: id, Color: colorWarn,
			Text: fmt.Sprintf("Arquivos alterados em disco depois que a edição começou: %v. O servidor seguiu com os arquivos do disco; resolva o rascunho no editor.", meta["paths"])})
	case "content.publish_recovered":
		s.Notify(Message{Title: "Publicação de conteúdo recuperada", Instance: id, Color: colorWarn,
			Text: fmt.Sprintf("O daemon caiu no meio da publicação do lote %v; resultado da recuperação: %v.", meta["batch_id"], meta["result"])})
	case "content.validation_after_update":
		s.Notify(Message{Title: "Validação do conteúdo após atualizar mods", Instance: id, Color: colorWarn,
			Text: fmt.Sprintf("%v erro(s) e %v aviso(s). Veja 'ord content validate %s' ou o Validador na web.", meta["errors"], meta["warnings"], id)})
	case "content.publish_failed":
		s.Notify(Message{Title: "Publicação de conteúdo falhou", Instance: id, Color: colorBad, Text: fmt.Sprintf("%v", meta["error"])})
	case "mfa.locked":
		s.Notify(Message{Title: "MFA bloqueado por falhas consecutivas", Color: colorBad,
			Text: fmt.Sprintf("Usuário %v atingiu %v falhas consecutivas de TOTP; MFA bloqueado por %v minutos.", meta["username"], meta["attempts"], meta["lockout_minutes"])})
	case "instance.adopted_process":
		s.Notify(Message{Title: "Processo órfão adotado", Instance: id, Color: colorWarn,
			Text: fmt.Sprintf("Processo DayZServer encontrado sem tupla registrada (PID %v) e adotado automaticamente na reconciliação.", meta["pid"])})
	case "update_timeout":
		s.Notify(Message{Title: "Timeout na atualização do servidor", Instance: id, Color: colorBad,
			Text: fmt.Sprintf("Job %v excedeu o prazo (%vs); job cancelado e instância iniciada novamente com os binários atuais.", meta["job_id"], meta["timeout_sec"])})
	}
}

// Run envia a fila e observa o banco ate ctx acabar.
func (s *Service) Run(ctx context.Context) {
	s.init()
	if !s.Enabled() {
		<-ctx.Done()
		return
	}
	go s.send(ctx)
	status := map[string]string{}
	since := s.now().UnixMilli()
	nextAnchor := s.now().Add(s.FirstAnchor)
	first := true
	t := time.NewTicker(s.Interval)
	defer t.Stop()
	for {
		if !s.paused.Load() {
			s.watchInstances(ctx, status, first)
			since = s.watchJobs(ctx, since)
			if !s.now().Before(nextAnchor) {
				s.anchor(ctx)
				nextAnchor = s.now().Add(s.Anchor)
			}
			first = false
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Service) watchInstances(ctx context.Context, status map[string]string, first bool) {
	list, err := s.Store.R.ListInstances(ctx)
	if err != nil {
		return
	}
	for _, i := range list {
		old, seen := status[i.ID]
		status[i.ID] = i.Status
		if first || !seen || old == i.Status {
			continue
		}
		switch i.Status {
		case "crashed":
			s.Notify(Message{Title: "Instância caiu", Instance: i.ID, Color: colorBad, Text: "O processo encerrou sem parada pedida; o supervisor tenta subir de novo."})
		case "crash_loop":
			msg := "Boots consecutivos falharam; o auto-restart foi pausado."
			if i.LastBootFailureJson != nil {
				var d struct{ Code, Message string }
				if json.Unmarshal([]byte(*i.LastBootFailureJson), &d) == nil && d.Message != "" {
					msg += fmt.Sprintf("\nÚltima falha (%s): %s", d.Code, d.Message)
				}
			}
			s.Notify(Message{Title: "Crash loop", Instance: i.ID, Color: colorBad, Text: msg})
		case "frozen":
			s.Notify(Message{Title: "Instância travada", Instance: i.ID, Color: colorBad, Text: "A2S e RCon sem resposta; o processo será encerrado e reiniciado."})
		case "running":
			if old == "crashed" || old == "crash_loop" || old == "frozen" {
				s.Notify(Message{Title: "Instância recuperada", Instance: i.ID, Color: colorOK, Text: "Voltou a responder (A2S e RCon)."})
			}
		}
	}
}

func (s *Service) watchJobs(ctx context.Context, since int64) int64 {
	jobs, err := s.Store.R.ListFailedJobsSince(ctx, &since)
	if err != nil {
		return since
	}
	for _, j := range jobs {
		inst := ""
		if j.InstanceID != nil {
			inst = *j.InstanceID
		}
		text := "sem mensagem"
		if j.ErrorMessage != nil {
			text = *j.ErrorMessage
		}
		s.Notify(Message{Title: "Job falhou: " + j.JobType, Instance: inst, Color: colorWarn, Text: fmt.Sprintf("Fila %s, job %s.\n%s", j.Queue, j.ID, text)})
		if j.FinishedAt != nil && *j.FinishedAt > since {
			since = *j.FinishedAt
		}
	}
	return since
}

func (s *Service) anchor(ctx context.Context) {
	head, err := s.Store.R.AuditHead(ctx)
	if err != nil {
		return
	}
	s.Notify(Message{Title: "Âncora da auditoria", Color: colorInfo,
		Text: fmt.Sprintf("Registro #%d, hash `%s`.\nGuarde esta mensagem: ela prova o estado da cadeia nesta data.", head.ID, head.Hash)})
}

type embed struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Color       int    `json:"color"`
	Timestamp   string `json:"timestamp"`
	Footer      *struct {
		Text string `json:"text"`
	} `json:"footer,omitempty"`
}

func (s *Service) send(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-s.queue:
			s.post(ctx, m)
		}
	}
}

// post envia um alerta; num 429 espera o retry_after do Discord (ate 30 s) e tenta mais uma vez.
func (s *Service) post(ctx context.Context, m Message) {
	title := m.Title
	if m.Instance != "" {
		title += " · " + m.Instance
	}
	e := embed{Title: title, Description: m.Text, Color: m.Color, Timestamp: s.now().UTC().Format(time.RFC3339)}
	e.Footer = &struct {
		Text string `json:"text"`
	}{Text: "ToxicLoopZ · ORD Modding"}
	body, _ := json.Marshal(map[string]any{"username": "ToxicLoopZ", "embeds": []embed{e}, "allowed_mentions": map[string]any{"parse": []string{}}})
	for attempt := 0; attempt < 2; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.URL, bytes.NewReader(body))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := s.HTTP.Do(req)
		if err != nil {
			s.Log.Warn("alerta do Discord nao enviado", "title", m.Title, "err", redact(err, s.URL))
			return
		}
		var rl struct {
			RetryAfter float64 `json:"retry_after"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&rl)
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusTooManyRequests && attempt == 0 {
			wait := time.Duration(rl.RetryAfter * float64(time.Second))
			if wait <= 0 || wait > 30*time.Second {
				wait = 5 * time.Second
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			continue
		}
		if resp.StatusCode >= 300 {
			s.Log.Warn("Discord recusou o alerta", "title", m.Title, "status", resp.StatusCode)
		}
		return
	}
}

// redact tira a URL do webhook (que contem o token) da mensagem de erro.
func redact(err error, secret string) string {
	return strings.ReplaceAll(err.Error(), secret, "<webhook>")
}
