package secrets

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/acl"
)

// Fontes da chave mestra, na ordem da spec 3.6.
const (
	SourceDPAPI = "dpapi" // <ORD_DATA_DIR>/config/master.key.dpapi (Windows)
	SourceFile  = "file"  // ORD_MASTER_KEY_FILE
	SourceEnv   = "env"   // ORD_MASTER_KEY (so desenvolvimento)
)

// PendingSuffix marca a chave nova de uma rotacao ainda nao concluida.
const PendingSuffix = ".new"

// ErrRotationPending indica uma rotacao interrompida entre gravar a chave nova e trocar o arquivo.
var ErrRotationPending = errors.New("secrets: rotacao da chave mestra interrompida: rode 'ordd secrets rotate-master-key --resume'")

// DPAPIPath devolve o arquivo da chave protegida pela DPAPI.
func DPAPIPath(dataDir string) string { return filepath.Join(dataDir, "config", "master.key.dpapi") }

// SourcesFor monta as fontes a partir da configuracao: a DPAPI fica em <ORD_DATA_DIR>/config.
func SourcesFor(dataDir, keyFile, keyHex string) Sources {
	return Sources{DPAPIFile: DPAPIPath(dataDir), KeyFile: keyFile, KeyHex: keyHex}
}

// Sources sao as fontes possiveis da chave.
type Sources struct {
	DPAPIFile string // vazio = nao procura (fora do Windows)
	KeyFile   string
	KeyHex    string
}

// Source diz de onde a chave veio.
type Source struct {
	Kind string
	Path string // vazio para env
}

// Load le a chave na ordem DPAPI, arquivo, variavel. Uma rotacao pela metade (arquivo .new ao lado
// da fonte) impede a leitura: abrir com a chave errada estragaria os segredos do banco.
func Load(s Sources) ([]byte, Source, error) {
	if s.DPAPIFile != "" && DPAPIAvailable {
		if exists(s.DPAPIFile + PendingSuffix) {
			return nil, Source{SourceDPAPI, s.DPAPIFile}, ErrRotationPending
		}
		if exists(s.DPAPIFile) {
			k, err := ReadDPAPIKey(s.DPAPIFile)
			return k, Source{SourceDPAPI, s.DPAPIFile}, err
		}
	}
	if s.KeyFile != "" {
		if exists(s.KeyFile + PendingSuffix) {
			return nil, Source{SourceFile, s.KeyFile}, ErrRotationPending
		}
		k, err := readKeyFile(s.KeyFile)
		return k, Source{SourceFile, s.KeyFile}, err
	}
	if s.KeyHex != "" {
		k, err := decodeHex(s.KeyHex, "ORD_MASTER_KEY")
		return k, Source{Kind: SourceEnv}, err
	}
	return nil, Source{}, ErrNoKey
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// ReadDPAPIKey abre o arquivo da DPAPI.
func ReadDPAPIKey(path string) ([]byte, error) {
	blob, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("secrets: lendo %s: %w", path, err)
	}
	k, err := unprotect(blob)
	if err != nil {
		return nil, err
	}
	if len(k) != KeySize {
		return nil, fmt.Errorf("secrets: %s guarda %d bytes, esperado %d", path, len(k), KeySize)
	}
	return k, nil
}

// WriteKey grava a chave na fonte (DPAPI ou arquivo hex), com troca atomica e a ACL restrita
// aplicada antes da troca. Nunca para a variavel de ambiente.
func WriteKey(src Source, key []byte) error {
	var data []byte
	switch src.Kind {
	case SourceDPAPI:
		blob, err := protect(key)
		if err != nil {
			return err
		}
		data = blob
	case SourceFile:
		data = []byte(hex.EncodeToString(key) + "\n")
	default:
		return fmt.Errorf("secrets: a fonte %q nao pode ser gravada", src.Kind)
	}
	return writeRestricted(src.Path, data)
}

func writeRestricted(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := acl.RestrictKeyFile(tmp); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
