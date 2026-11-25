//go:build windows

package depot

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

const (
	fsctlSetReparsePoint = 0x000900A4
	fsctlGetReparsePoint = 0x000900A8
	maxReparseBuffer     = 16 * 1024
)

// CreateJunction cria link como NTFS Junction apontando para target (absoluto, spec §4.1).
func CreateJunction(link, target string) error {
	if !filepath.IsAbs(target) {
		return fmt.Errorf("depot: alvo de junction precisa ser absoluto: %s", target)
	}
	st, err := os.Stat(target)
	if err != nil || !st.IsDir() {
		return fmt.Errorf("depot: alvo de junction inexistente: %s", target)
	}
	if err := os.Mkdir(link, 0o750); err != nil {
		return fmt.Errorf("depot: criando %s: %w", link, err)
	}
	h, err := openReparse(link, windows.GENERIC_WRITE)
	if err != nil {
		_ = os.Remove(link)
		return err
	}
	data := winio.EncodeReparsePoint(&winio.ReparsePoint{Target: filepath.Clean(target), IsMountPoint: true})
	var ret uint32
	err = windows.DeviceIoControl(h, fsctlSetReparsePoint, &data[0], uint32(len(data)), nil, 0, &ret, nil)
	_ = windows.CloseHandle(h)
	if err != nil {
		_ = os.Remove(link)
		return fmt.Errorf("depot: FSCTL_SET_REPARSE_POINT em %s: %w", link, err)
	}
	return nil
}

// ReadJunction devolve o alvo de uma junction. ErrNotJunction se o caminho nao for uma.
func ReadJunction(link string) (string, error) {
	if !IsJunction(link) {
		return "", ErrNotJunction
	}
	h, err := openReparse(link, 0)
	if err != nil {
		return "", err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	buf := make([]byte, maxReparseBuffer)
	var n uint32
	if err := windows.DeviceIoControl(h, fsctlGetReparsePoint, nil, 0, &buf[0], uint32(len(buf)), &n, nil); err != nil {
		return "", fmt.Errorf("depot: FSCTL_GET_REPARSE_POINT em %s: %w", link, err)
	}
	rp, err := winio.DecodeReparsePoint(buf[:n])
	if err != nil {
		return "", fmt.Errorf("depot: decodificando %s: %w", link, err)
	}
	if !rp.IsMountPoint {
		return "", ErrNotJunction
	}
	return rp.Target, nil
}

// IsJunction informa se path e um reparse point de diretorio.
func IsJunction(path string) bool {
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	attrs, err := windows.GetFileAttributes(p16)
	return err == nil && attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 && attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0
}

// RemoveJunction remove so o link (nunca o conteudo do alvo). Recusa caminhos que nao sejam junction.
func RemoveJunction(link string) error {
	if !IsJunction(link) {
		return fmt.Errorf("%w: %s", ErrNotJunction, link)
	}
	if err := os.Remove(link); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("depot: removendo junction %s: %w", link, err)
	}
	return nil
}

func openReparse(path string, access uint32) (windows.Handle, error) {
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	h, err := windows.CreateFile(p16, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return 0, fmt.Errorf("depot: abrindo %s: %w", path, err)
	}
	return h, nil
}
