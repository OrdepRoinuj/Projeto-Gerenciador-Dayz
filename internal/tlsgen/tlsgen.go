// Package tlsgen gera o certificado autoassinado do painel para acesso pela rede local (spec 15.6,
// W4.7). Para a internet o caminho continua sendo tunel ou proxy com certificado publico (spec 3.4).
package tlsgen

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/acl"
)

// Dir devolve a pasta dos arquivos TLS dentro de ORD_DATA_DIR (ja restrita pelo service install).
func Dir(dataDir string) string { return filepath.Join(dataDir, "config", "tls") }

// Result e o certificado gerado.
type Result struct {
	CertFile    string
	KeyFile     string
	DNSNames    []string
	IPs         []net.IP
	NotAfter    time.Time
	Fingerprint string // SHA-256 do certificado, em hex com ":", para conferir no aviso do navegador
}

// LocalNames devolve o nome da maquina, localhost e os IPs de interfaces ativas (IPv4 e IPv6 unicast),
// que e o que um navegador da rede local usa para chegar ao painel.
func LocalNames() ([]string, []net.IP) {
	names := []string{"localhost"}
	if h, err := os.Hostname(); err == nil && h != "" {
		names = append(names, strings.ToLower(h))
	}
	ips := []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback}
	ifaces, _ := net.Interfaces()
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok || ipn.IP.IsLinkLocalUnicast() || ipn.IP.IsLoopback() {
				continue
			}
			ips = append(ips, ipn.IP)
		}
	}
	return names, ips
}

// Generate cria um certificado ECDSA P-256 autoassinado para os nomes e IPs.
func Generate(names []string, ips []net.IP, validity time.Duration, now time.Time) (certPEM, keyPEM []byte, res Result, err error) {
	if len(names) == 0 && len(ips) == 0 {
		return nil, nil, Result{}, errors.New("tlsgen: informe ao menos um nome ou IP")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, Result{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, nil, Result{}, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "ToxicLoopZ (rede local)", Organization: []string{"DIE - Divisao ADM"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(validity),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              dedupNames(names),
		IPAddresses:           dedupIPs(ips),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, Result{}, fmt.Errorf("tlsgen: criando o certificado: %w", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, Result{}, err
	}
	sum := sha256.Sum256(der)
	hexes := make([]string, len(sum))
	for i, b := range sum {
		hexes[i] = fmt.Sprintf("%02X", b)
	}
	res = Result{DNSNames: tmpl.DNSNames, IPs: tmpl.IPAddresses, NotAfter: tmpl.NotAfter, Fingerprint: strings.Join(hexes, ":")}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), res, nil
}

// Write grava cert.pem e key.pem em dir. A chave recebe a ACL restrita da chave mestra (acl.RestrictKeyFile)
// antes de ganhar o nome final. Nunca sobrescreve sem force.
func Write(dir string, certPEM, keyPEM []byte, force bool) (string, string, error) {
	certFile, keyFile := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if !force {
		for _, f := range []string{certFile, keyFile} {
			if _, err := os.Stat(f); err == nil {
				return "", "", fmt.Errorf("tlsgen: %s ja existe (use --force para trocar o certificado)", f)
			}
		}
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", "", err
	}
	tmp := keyFile + ".tmp"
	if err := os.WriteFile(tmp, keyPEM, 0o600); err != nil {
		return "", "", err
	}
	if err := acl.RestrictKeyFile(tmp); err != nil {
		_ = os.Remove(tmp)
		return "", "", err
	}
	if err := os.Rename(tmp, keyFile); err != nil {
		_ = os.Remove(tmp)
		return "", "", err
	}
	if err := os.WriteFile(certFile, certPEM, 0o644); err != nil { //nolint:gosec // certificado e publico
		return "", "", err
	}
	return certFile, keyFile, nil
}

func dedupNames(in []string) []string {
	var out []string
	for _, n := range in {
		n = strings.ToLower(strings.TrimSpace(n))
		if n != "" && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

func dedupIPs(in []net.IP) []net.IP {
	var out []net.IP
	for _, ip := range in {
		if ip == nil || slices.ContainsFunc(out, ip.Equal) {
			continue
		}
		out = append(out, ip)
	}
	return out
}
