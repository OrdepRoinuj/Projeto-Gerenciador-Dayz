package store

import "sync"

// InstanceLocks coordena exclusao mutua por instancia entre a operacao exclusiva de troca de missao
// (settings.SetMission) e mutacoes concorrentes de configuracao (settings) ou conteudo (content).
//
// Invariante: enquanto uma troca de missao segura o lock exclusivo de uma instancia, nenhuma outra
// troca de missao nem mutacao de configuracao/conteudo pode iniciar na mesma instancia; e enquanto
// qualquer mutacao de configuracao/conteudo estiver em andamento, nenhuma troca de missao pode iniciar.
type InstanceLocks struct {
	mu     sync.Mutex
	states map[string]*instanceLockState
}

type instanceLockState struct {
	exclusive bool
	mutations int
}

// TryLockExclusive tenta adquirir o lock exclusivo da instancia (usado por SetMission).
// Devolve (unlock, true) quando nao ha nenhuma outra operacao exclusiva nem mutacao em andamento.
func (l *InstanceLocks) TryLockExclusive(instanceID string) (func(), bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.states == nil {
		l.states = map[string]*instanceLockState{}
	}
	st := l.states[instanceID]
	if st != nil && (st.exclusive || st.mutations > 0) {
		return nil, false
	}
	if st == nil {
		st = &instanceLockState{}
		l.states[instanceID] = st
	}
	st.exclusive = true
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			st.exclusive = false
			if !st.exclusive && st.mutations == 0 {
				delete(l.states, instanceID)
			}
		})
	}, true
}

// TryEnterMutation registra uma mutacao de configuracao ou conteudo na instancia.
// Falha (ok=false) se uma operacao exclusiva (troca de missao) estiver em andamento.
func (l *InstanceLocks) TryEnterMutation(instanceID string) (func(), bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.states == nil {
		l.states = map[string]*instanceLockState{}
	}
	st := l.states[instanceID]
	if st != nil && st.exclusive {
		return nil, false
	}
	if st == nil {
		st = &instanceLockState{}
		l.states[instanceID] = st
	}
	st.mutations++
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			st.mutations--
			if !st.exclusive && st.mutations == 0 {
				delete(l.states, instanceID)
			}
		})
	}, true
}
