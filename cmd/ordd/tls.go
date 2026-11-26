package main

import (
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/tlsgen"
)

// newTLS: certificado do painel para acesso pela rede local (spec 15.6, W4.7).
func newTLS(load loader) *cobra.Command {
	t := &cobra.Command{Use: "tls", Short: "Certificado do painel web (rede local)"}
	var hosts []string
	var days int
	var force bool
	self := &cobra.Command{
		Use:   "self-signed",
		Short: "Gera um certificado autoassinado para o nome e os IPs desta maquina em <ORD_DATA_DIR>/config/tls",
		Long: "Para acesso pela rede local. O navegador mostra um aviso na primeira visita: confira a impressao\n" +
			"digital SHA-256 mostrada aqui antes de aceitar. Para a internet use tunel ou proxy com certificado publico.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := load(cmd)
			if err != nil {
				return err
			}
			if days < 1 || days > 825 {
				return cli.Codef(cli.ExitUsage, "--days fora de 1..825")
			}
			names, ips := tlsgen.LocalNames()
			for _, h := range hosts {
				if ip := net.ParseIP(h); ip != nil {
					ips = append(ips, ip)
				} else {
					names = append(names, h)
				}
			}
			certPEM, keyPEM, res, err := tlsgen.Generate(names, ips, time.Duration(days)*24*time.Hour, time.Now())
			if err != nil {
				return err
			}
			certFile, keyFile, err := tlsgen.Write(tlsgen.Dir(cfg.DataDir), certPEM, keyPEM, force)
			if err != nil {
				return cli.WithCode(cli.ExitConflict, err)
			}
			ipStr := make([]string, len(res.IPs))
			for i, ip := range res.IPs {
				ipStr[i] = ip.String()
			}
			w := cmd.OutOrStdout()
			fmt.Fprintf(w, "certificado: %s\nchave:       %s (ACL restrita)\n", certFile, keyFile)
			fmt.Fprintf(w, "nomes: %s\nIPs:   %s\nvale ate %s\n", strings.Join(res.DNSNames, ", "), strings.Join(ipStr, ", "), res.NotAfter.Format("2006-01-02"))
			fmt.Fprintf(w, "impressao digital SHA-256 (confira no aviso do navegador):\n  %s\n", res.Fingerprint)
			fmt.Fprintf(w, "no ord.toml:\n  tls_cert_file = %q\n  tls_key_file = %q\n", certFile, keyFile)
			return nil
		},
	}
	self.Flags().StringSliceVar(&hosts, "host", nil, "nome ou IP extra no certificado (repita a flag)")
	self.Flags().IntVar(&days, "days", 825, "validade em dias (1..825)")
	self.Flags().BoolVar(&force, "force", false, "troca um certificado existente")
	t.AddCommand(self)
	return t
}
