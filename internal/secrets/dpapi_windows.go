//go:build windows

package secrets

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// entropy amarra o blob a este uso: outro programa que chame CryptUnprotectData no mesmo arquivo
// sem ela nao consegue abri-lo.
var entropy = []byte("ToxicLoopZ master key v1")

// DPAPIAvailable informa se a plataforma protege a chave pela DPAPI.
const DPAPIAvailable = true

func blobOf(b []byte) *windows.DataBlob {
	if len(b) == 0 {
		return &windows.DataBlob{}
	}
	return &windows.DataBlob{Size: uint32(len(b)), Data: &b[0]} // chave e entropia tem dezenas de bytes
}

func takeBlob(out *windows.DataBlob) []byte {
	defer func() { _, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data))) }()
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...)
}

// protect cifra com a DPAPI no escopo da MAQUINA (CRYPTPROTECT_LOCAL_MACHINE): o blob so abre
// neste computador. O escopo de maquina e o que deixa o servico (NT SERVICE\ToxicLoopZDaemon) e o
// administrador (ordd auth, ordd secrets) abrirem a mesma chave; quem mais pode ler o arquivo e
// decidido pela ACL dele (RestrictKeyFile). Ver spec 3.6 e 15.2.
func protect(plain []byte) ([]byte, error) {
	var out windows.DataBlob
	err := windows.CryptProtectData(blobOf(plain), windows.StringToUTF16Ptr("ToxicLoopZ"), blobOf(entropy), 0, nil,
		windows.CRYPTPROTECT_LOCAL_MACHINE|windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	if err != nil {
		return nil, fmt.Errorf("secrets: CryptProtectData: %w", err)
	}
	return takeBlob(&out), nil
}

func unprotect(blob []byte) ([]byte, error) {
	var out windows.DataBlob
	err := windows.CryptUnprotectData(blobOf(blob), nil, blobOf(entropy), 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	if err != nil {
		return nil, fmt.Errorf("secrets: CryptUnprotectData (arquivo de outro computador ou corrompido?): %w", err)
	}
	return takeBlob(&out), nil
}
