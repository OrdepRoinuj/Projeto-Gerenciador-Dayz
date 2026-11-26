package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content"
)

// ContentControl e o Editor de Conteudo [F3] visto pela API.
type ContentControl interface {
	Status(ctx context.Context, id string) (content.Status, error)
	Read(ctx context.Context, id, rel string) (content.File, error)
	Save(ctx context.Context, id, rel string, data []byte, expectRev int64, by string) (int64, error)
	Drop(ctx context.Context, id, rel string, expectRev int64, by string) (int64, error)
	Discard(ctx context.Context, id string) (int64, error)
}

// ContentFile e a resposta de GET .../content/file.
type ContentFile struct {
	content.File
	Content string `json:"content"`
}

// ContentSave e o corpo de PUT .../content/file.
type ContentSave struct {
	Content  string `json:"content"`
	DraftRev int64  `json:"draft_rev"`
}

// DraftRev e a resposta das gravacoes no rascunho.
type DraftRev struct {
	DraftRev int64 `json:"draft_rev"`
}

func (s *Server) routesContent(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/instances/{id}/content", s.contentStatus)
	mux.HandleFunc("DELETE /v1/instances/{id}/content", s.contentDiscard)
	mux.HandleFunc("GET /v1/instances/{id}/content/file", s.contentRead)
	mux.HandleFunc("PUT /v1/instances/{id}/content/file", s.contentSave)
	mux.HandleFunc("DELETE /v1/instances/{id}/content/file", s.contentDrop)
}

func (s *Server) contentOrErr(w http.ResponseWriter) bool {
	if s.Content == nil {
		writeErr(w, cli.Codef(cli.ExitError, "editor de conteudo indisponivel"))
		return false
	}
	return true
}

func (s *Server) contentStatus(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	st, err := s.Content.Status(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) contentRead(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	f, err := s.Content.Read(r.Context(), r.PathValue("id"), r.URL.Query().Get("path"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ContentFile{File: f, Content: string(f.Content)})
}

func (s *Server) contentSave(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	limit := int64(50) << 20
	if s.ContentMaxMB > 0 {
		limit = int64(s.ContentMaxMB) << 20
	}
	var req ContentSave
	// JSON pode escapar cada byte: margem de 2x sobre o limite do arquivo
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*limit+4096)).Decode(&req); err != nil {
		writeErr(w, cli.Codef(cli.ExitUsage, "corpo invalido: %v", err))
		return
	}
	id, path := r.PathValue("id"), r.URL.Query().Get("path")
	rev, err := s.Content.Save(s.opCtx(), id, path, []byte(req.Content), req.DraftRev, actorOf(r))
	s.record(r, id, "content.draft_save", err, map[string]any{"path": path, "size": len(req.Content)})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, DraftRev{DraftRev: rev})
}

func (s *Server) contentDrop(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	id, path := r.PathValue("id"), r.URL.Query().Get("path")
	rev, _ := strconv.ParseInt(r.URL.Query().Get("draft_rev"), 10, 64)
	nrev, err := s.Content.Drop(s.opCtx(), id, path, rev, actorOf(r))
	s.record(r, id, "content.draft_drop", err, map[string]any{"path": path})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, DraftRev{DraftRev: nrev})
}

func (s *Server) contentDiscard(w http.ResponseWriter, r *http.Request) {
	if !s.contentOrErr(w) {
		return
	}
	id := r.PathValue("id")
	n, err := s.Content.Discard(s.opCtx(), id)
	s.record(r, id, "content.discard", err, map[string]any{"files": n})
	if err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
