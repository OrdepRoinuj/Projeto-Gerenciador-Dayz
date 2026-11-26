//go:build !windows

package firewall

import "context"

// ListAppRules nao se aplica fora do Windows (nftables entra na F4).
func ListAppRules(context.Context) ([]AppRule, error) { return nil, nil }
