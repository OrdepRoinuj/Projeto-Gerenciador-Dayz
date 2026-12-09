package backup

// SetRenameForTest injeta uma funcao de rename no Service para simular falhas parciais em testes.
func (s *Service) SetRenameForTest(fn func(oldpath, newpath string) error) {
	s.renameFn = fn
}

// SwapDirForTest expoe swapDir para testes unitarios no pacote backup_test.
func SwapDirForTest(src, dst string) error {
	return swapDir(src, dst)
}
