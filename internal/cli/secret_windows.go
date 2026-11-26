//go:build windows

package cli

import (
	"bufio"
	"os"

	"golang.org/x/sys/windows"
)

// ReadSecret le uma linha sem eco quando a entrada e o console.
func ReadSecret(f *os.File) (string, error) {
	h := windows.Handle(f.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(h, &mode); err == nil {
		_ = windows.SetConsoleMode(h, mode&^windows.ENABLE_ECHO_INPUT)
		defer func() { _ = windows.SetConsoleMode(h, mode) }()
	}
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return TrimLine(line), nil
}
