package settings

// SetBeforeWriteHook instala um gancho executado durante SetMission sob o lock exclusivo,
// apenas para sincronizacao deterministica em testes de concorrencia.
func (s *Service) SetBeforeWriteHook(fn func(instanceID string)) {
	s.beforeWrite = fn
}
