//go:build windows

package firewall

import "golang.org/x/sys/windows"

// Elevated informa se o processo roda com privilegio administrativo (token elevado).
func Elevated() bool { return windows.GetCurrentProcessToken().IsElevated() }
