package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/acl"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
)

// prepareServiceAccess deixa tudo pronto para a conta virtual NT SERVICE\ToxicLoopZDaemon (spec
// 3.6): a chave mestra legivel por ela, controle da pasta de dados (banco, depot, instancias) e a
// ACL restrita reaplicada nas pastas com segredos das instancias que ja existem, que podem ter sido
// criadas por outra conta (ex.: ordd rodado no console antes de virar servico).
func prepareServiceAccess(cfg *config.Config, out io.Writer) error {
	_, src, err := secrets.Load(secrets.SourcesFor(cfg.DataDir, cfg.MasterKeyFile, cfg.MasterKey))
	switch {
	case errors.Is(err, secrets.ErrNoKey):
		return cli.Codef(cli.ExitPrecondition, "nenhuma chave mestra: rode 'ordd secrets init' antes (gera a chave protegida pela DPAPI)")
	case err != nil:
		return cli.WithCode(cli.ExitConfig, err)
	}
	switch src.Kind {
	case secrets.SourceDPAPI:
		if err := acl.RestrictKeyFile(src.Path); err != nil {
			return err
		}
		fmt.Fprintf(out, "chave mestra: DPAPI em %s (servico com leitura)\n", src.Path)
	case secrets.SourceFile:
		fmt.Fprintf(out, "aviso: a chave vem de ORD_MASTER_KEY_FILE (%s); a conta do servico precisa ler esse arquivo. Prefira 'ordd secrets init' (DPAPI)\n", src.Path)
	case secrets.SourceEnv:
		return cli.Codef(cli.ExitPrecondition, "a chave vem de ORD_MASTER_KEY (so desenvolvimento): rode 'ordd secrets init' para protege-la pela DPAPI")
	}

	// A pasta de dados recebe a ACL restrita inteira, nao so uma ACE do servico somada as herdadas:
	// criada na raiz do C:, ela herda "Usuarios autenticados: Modificar", e qualquer conta local
	// poderia trocar o ord.toml ou o steamcmd.exe que o servico executa (achado na validacao real,
	// spec 15.6). Filhos com ACL propria e protegida (chave mestra, configs/ e battleye/) mantem a sua.
	for _, dir := range serviceDirs(cfg) {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return err
		}
		if err := acl.Restrict(dir); err != nil {
			return err
		}
		fmt.Fprintf(out, "pasta restrita a Administrators, SYSTEM e ao servico: %s\n", dir)
	}

	var restricted int
	for _, sub := range []string{"configs", "battleye"} {
		dirs, _ := filepath.Glob(filepath.Join(cfg.InstancesDir, "*", sub))
		for _, d := range dirs {
			if err := acl.Restrict(d); err != nil {
				return err
			}
			restricted++
		}
	}
	if restricted > 0 {
		fmt.Fprintf(out, "ACL restrita reaplicada em %d pasta(s) de instancias\n", restricted)
	}
	return nil
}

// serviceDirs devolve ORD_DATA_DIR e as pastas configuradas fora dela (depot, instancias, banco).
func serviceDirs(cfg *config.Config) []string {
	dirs := []string{cfg.DataDir}
	inside := func(p string) bool {
		rel, err := filepath.Rel(cfg.DataDir, p)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	for _, p := range []string{cfg.DepotDir, cfg.InstancesDir, filepath.Dir(cfg.DBPath)} {
		if p != "" && !inside(p) {
			dirs = append(dirs, p)
		}
	}
	return dirs
}
