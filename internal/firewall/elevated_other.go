//go:build !windows

package firewall

import "os"

// Elevated informa se o processo roda como root.
func Elevated() bool { return os.Geteuid() == 0 }
