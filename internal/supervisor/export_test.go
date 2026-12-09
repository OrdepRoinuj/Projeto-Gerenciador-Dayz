package supervisor

import (
	"context"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// SetSaveIdentityForTest injeta erro na persistencia da tupla PID apos CREATE_SUSPENDED (C10).
func (s *Supervisor) SetSaveIdentityForTest(fn func(ctx context.Context, inst *dbq.Instance) error) func() {
	prev := s.saveIdentityFn
	s.saveIdentityFn = fn
	return func() { s.saveIdentityFn = prev }
}
