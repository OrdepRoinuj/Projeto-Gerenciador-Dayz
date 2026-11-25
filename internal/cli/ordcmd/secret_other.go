//go:build !windows

package ordcmd

import (
	"bufio"
	"os"
	"strings"
)

// readSecret le uma linha. No Linux (F4) o eco sera desligado via termios.
func readSecret(f *os.File) (string, error) {
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}
