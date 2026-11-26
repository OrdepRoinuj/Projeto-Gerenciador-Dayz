//go:build !windows

package secrets

import "errors"

// DPAPIAvailable informa se a plataforma protege a chave pela DPAPI.
const DPAPIAvailable = false

var errNoDPAPI = errors.New("secrets: DPAPI so existe no Windows")

func protect([]byte) ([]byte, error)   { return nil, errNoDPAPI }
func unprotect([]byte) ([]byte, error) { return nil, errNoDPAPI }
