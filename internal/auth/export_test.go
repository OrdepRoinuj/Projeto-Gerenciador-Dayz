package auth

// FailureSizesForTest devolve o tamanho atual dos mapas de falhas em memoria (apenas para testes).
func (s *Service) FailureSizesForTest() (pair, ip, user, totp int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.failures.len(), s.ipFailures.len(), s.userFailures.len(), s.totpFailures.len()
}

// AcquireArgonSlotForTest ocupa um slot do semaforo do Argon2id e devolve uma funcao para libera-lo.
func AcquireArgonSlotForTest() func() {
	argonSem <- struct{}{}
	return func() { <-argonSem }
}
