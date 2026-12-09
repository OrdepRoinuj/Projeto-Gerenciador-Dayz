package mods

// SetRenameForTest injeta um os.Rename customizado para testes de falha de rename no GC.
func (m *Manager) SetRenameForTest(fn func(oldpath, newpath string) error) {
	m.renameFn = fn
}

// SetBeforeGCClaimForTest registra um gancho executado entre DepotStatus e MarkVersionGCPendingIfUnused.
func (m *Manager) SetBeforeGCClaimForTest(fn func(workshopID, version string)) {
	m.beforeGCClaim = fn
}
