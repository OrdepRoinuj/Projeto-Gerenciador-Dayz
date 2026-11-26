package tlsgen

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGenerateAndServeTLS13(t *testing.T) {
	now := time.Now()
	ip := net.ParseIP("192.168.0.68")
	certPEM, keyPEM, res, err := Generate([]string{"Servidor", "localhost", "servidor"}, []net.IP{ip, net.IPv4(127, 0, 0, 1), ip}, 825*24*time.Hour, now)
	require.NoError(t, err)
	assert.Equal(t, []string{"servidor", "localhost"}, res.DNSNames, "nomes sem repeticao, em minusculas")
	assert.Len(t, res.IPs, 2, "IPs sem repeticao")
	assert.Len(t, strings.Split(res.Fingerprint, ":"), 32, "SHA-256 com 32 bytes")

	block, _ := pem.Decode(certPEM)
	require.NotNil(t, block)
	cert, err := x509.ParseCertificate(block.Bytes)
	require.NoError(t, err)
	assert.Contains(t, cert.ExtKeyUsage, x509.ExtKeyUsageServerAuth)
	assert.False(t, cert.IsCA)
	assert.WithinDuration(t, now.Add(825*24*time.Hour), cert.NotAfter, time.Second)
	require.NoError(t, cert.VerifyHostname("192.168.0.68"))
	require.NoError(t, cert.VerifyHostname("servidor"))
	require.Error(t, cert.VerifyHostname("outra-maquina"))

	// o par funciona num servidor TLS 1.3 e o cliente que confia no certificado completa o handshake
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	require.NoError(t, err)
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS13})
	require.NoError(t, err)
	defer func() { _ = ln.Close() }()
	go func() {
		c, err := ln.Accept()
		if err == nil {
			_ = c.(*tls.Conn).Handshake()
			_ = c.Close()
		}
	}()
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	conn, err := tls.Dial("tcp", ln.Addr().String(), &tls.Config{RootCAs: pool, ServerName: "localhost", MinVersion: tls.VersionTLS13})
	require.NoError(t, err)
	assert.Equal(t, uint16(tls.VersionTLS13), conn.ConnectionState().Version)
	_ = conn.Close()

	_, _, _, err = Generate(nil, nil, time.Hour, now)
	require.Error(t, err)
}

func TestWriteNeverOverwritesWithoutForce(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tls")
	certPEM, keyPEM, _, err := Generate([]string{"localhost"}, nil, time.Hour, time.Now())
	require.NoError(t, err)
	cf, kf, err := Write(dir, certPEM, keyPEM, false)
	require.NoError(t, err)
	got, err := os.ReadFile(kf)
	require.NoError(t, err)
	assert.Equal(t, keyPEM, got)
	_, err = os.Stat(cf)
	require.NoError(t, err)
	assert.NoFileExists(t, kf+".tmp")

	_, _, err = Write(dir, certPEM, keyPEM, false)
	require.ErrorContains(t, err, "ja existe")
	_, _, err = Write(dir, certPEM, keyPEM, true)
	require.NoError(t, err)
}

func TestLocalNames(t *testing.T) {
	names, ips := LocalNames()
	assert.Contains(t, names, "localhost")
	assert.NotEmpty(t, ips)
	for _, ip := range ips {
		assert.False(t, ip.IsLinkLocalUnicast(), "fe80::/169.254 nao servem para o navegador")
	}
}
