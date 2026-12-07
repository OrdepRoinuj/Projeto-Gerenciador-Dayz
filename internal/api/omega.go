package api

import (
	"context"
	"net/http"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/provision"
)

// OmegaMigrator e a migracao de servidores do Omega Manager (implementada por provision.Provisioner).
type OmegaMigrator interface {
	PreviewOmega(ctx context.Context, req provision.OmegaRequest) (provision.OmegaPreview, error)
	ImportOmega(ctx context.Context, req provision.OmegaImportRequest) (provision.OmegaImported, error)
}

func (s *Server) routesOmega(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/instances/migrate/omega/preview", s.previewOmega)
	mux.HandleFunc("POST /v1/instances/migrate/omega", s.importOmega)
}

func (s *Server) omegaOrErr(w http.ResponseWriter) (OmegaMigrator, bool) {
	if s.Prov == nil {
		writeErr(w, cli.Codef(cli.ExitError, "provisionamento indisponivel"))
		return nil, false
	}
	m, ok := s.Prov.(OmegaMigrator)
	if !ok {
		writeErr(w, cli.Codef(cli.ExitError, "migracao do Omega Manager indisponivel"))
		return nil, false
	}
	return m, true
}

// previewOmega inspeciona a origem sem gravar nada (nem auditoria de mutacao: e somente leitura).
func (s *Server) previewOmega(w http.ResponseWriter, r *http.Request) {
	m, ok := s.omegaOrErr(w)
	if !ok {
		return
	}
	var req provision.OmegaRequest
	if !decode(w, r, &req) {
		return
	}
	res, err := m.PreviewOmega(r.Context(), req)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// importOmega cria a instancia (MFA exigido pela politica). A auditoria nunca recebe senhas: so
// contagens, portas e flags.
func (s *Server) importOmega(w http.ResponseWriter, r *http.Request) {
	m, ok := s.omegaOrErr(w)
	if !ok {
		return
	}
	var req provision.OmegaImportRequest
	if !decode(w, r, &req) {
		return
	}
	req.RequestedBy = actorOf(r)
	res, err := m.ImportOmega(s.opCtx(), req)
	meta := map[string]any{
		"source":           req.SourcePath,
		"include_storage":  req.IncludeStorage == nil || *req.IncludeStorage,
		"include_profiles": req.IncludeProfiles == nil || *req.IncludeProfiles,
		"custom_ports":     req.Ports != nil,
	}
	if err == nil {
		meta["ports"] = res.Ports
		meta["mods_linked"] = res.ModsLinked
		meta["local_imported"] = res.LocalImported
		meta["download_jobs"] = len(res.DownloadJobs)
		meta["storage_copied"] = res.StorageCopied
		meta["profiles_copied"] = res.ProfilesCopied
		meta["auto_restart"] = false
	}
	s.record(r, req.Slug, "instance.migrate_omega", err, meta)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.revision(r, res.ID, "migracao do Omega Manager")
	writeJSON(w, http.StatusAccepted, res)
}
