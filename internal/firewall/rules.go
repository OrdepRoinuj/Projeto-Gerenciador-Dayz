package firewall

import (
	"encoding/json"
	"fmt"
	"strings"
)

// AppRule e uma regra de entrada amarrada a um programa (lida do Windows Firewall).
type AppRule struct {
	Name      string `json:"Name"`
	Program   string `json:"Program"`
	Action    string `json:"Action"`    // Allow ou Block
	Direction string `json:"Direction"` // Inbound ou Outbound
	Enabled   string `json:"Enabled"`   // True ou False
	LocalPort string `json:"LocalPort"` // "Any" ou lista
}

// ParseAppRules le o JSON gerado por listScript (um objeto ou uma lista).
func ParseAppRules(data []byte) ([]AppRule, error) {
	s := strings.TrimSpace(string(data))
	if s == "" {
		return nil, nil
	}
	if strings.HasPrefix(s, "{") {
		s = "[" + s + "]"
	}
	var out []AppRule
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		return nil, fmt.Errorf("firewall: lendo regras: %w", err)
	}
	return out, nil
}

// Generic devolve as regras Allow de entrada, habilitadas e sem porta, para algum executavel gerenciado
// (spec §4.2: elas exporiam o RCon se o BattlEye ignorasse o RConIP; o Block do sync as neutraliza).
func Generic(rules []AppRule, managedExes []string) []AppRule {
	var out []AppRule
	for _, r := range rules {
		if !strings.EqualFold(r.Action, "Allow") || !strings.EqualFold(r.Direction, "Inbound") || !strings.EqualFold(r.Enabled, "True") {
			continue
		}
		if r.LocalPort != "" && !strings.EqualFold(r.LocalPort, "Any") {
			continue
		}
		for _, exe := range managedExes {
			if strings.EqualFold(strings.TrimSpace(r.Program), exe) {
				out = append(out, r)
				break
			}
		}
	}
	return out
}
