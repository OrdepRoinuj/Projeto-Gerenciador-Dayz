//go:build !windows

package cli

import (
	"bufio"
	"os"
)

// ReadSecret le uma linha. No Linux (F4) o eco sera desligado via termios.
func ReadSecret(f *os.File) (string, error) {
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return TrimLine(line), nil
}
