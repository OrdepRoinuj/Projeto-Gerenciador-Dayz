package api

import (
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
)

// csp so permite recursos do proprio ordd: as fontes vem empacotadas no build (spec §2.4). blob: em img-src
// serve a imagem do mapa, baixada com o token e mostrada por URL.createObjectURL (F3, Spawns no mapa).
const csp = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; " +
	"connect-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'; object-src 'none'"

// spa serve o ord-web embarcado: arquivos do build com cache longo em /assets/ e, para as rotas
// do aplicativo (/ops/..., /login), o index.html sem cache.
func (s *Server) spa() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "metodo nao permitido", http.StatusMethodNotAllowed)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeErr(w, cli.Codef(cli.ExitUsage, "rota inexistente"))
			return
		}
		if s.Web == nil {
			http.Error(w, "ord-web indisponivel", http.StatusNotFound)
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name != "" && name != "index.html" {
			if st, err := fs.Stat(s.Web, name); err == nil && !st.IsDir() {
				if strings.HasPrefix(name, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable") // nomes com hash
				} else {
					w.Header().Set("Cache-Control", "no-cache")
				}
				http.ServeFileFS(w, r, s.Web, name) //nolint:gosec // name passou por path.Clean("/"+...) e fs.FS (embed) recusa ".."
				return
			}
			if path.Ext(name) != "" { // arquivo inexistente nao vira index.html
				http.NotFound(w, r)
				return
			}
		}
		index, err := fs.ReadFile(s.Web, "index.html")
		if err != nil {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("ord-web nao compilado: rode 'npm ci && npm run build' em web/ e recompile o ordd.\n"))
			return
		}
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-cache")
		h.Set("Content-Security-Policy", csp)
		_, _ = w.Write(index)
	})
}
