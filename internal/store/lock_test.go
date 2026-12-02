package store_test

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
)

func TestInstanceLocksExclusivityAndIsolation(t *testing.T) {
	var locks store.InstanceLocks

	// Exclusive bloqueia outro exclusive e qualquer mutation na mesma instancia.
	unlockEx, ok := locks.TryLockExclusive("inst_a")
	require.True(t, ok)

	_, ok = locks.TryLockExclusive("inst_a")
	assert.False(t, ok, "segundo exclusive na mesma instancia deve falhar")

	_, ok = locks.TryEnterMutation("inst_a")
	assert.False(t, ok, "mutation durante exclusive na mesma instancia deve falhar")

	// Instancia diferente permanece independente.
	leaveOther, ok := locks.TryEnterMutation("inst_b")
	require.True(t, ok)
	leaveOther()

	unlockEx()
	// Unlock e idempotente.
	unlockEx()

	// Multiplas mutations podem coexistir, mas bloqueiam exclusive ate todas terminarem.
	leave1, ok := locks.TryEnterMutation("inst_a")
	require.True(t, ok)
	leave2, ok := locks.TryEnterMutation("inst_a")
	require.True(t, ok)

	_, ok = locks.TryLockExclusive("inst_a")
	assert.False(t, ok, "exclusive durante mutations ativas deve falhar")

	leave1()
	_, ok = locks.TryLockExclusive("inst_a")
	assert.False(t, ok, "exclusive ainda deve falhar enquanto houver 1 mutation ativa")

	leave2()
	// Leave e idempotente.
	leave2()

	unlockEx, ok = locks.TryLockExclusive("inst_a")
	require.True(t, ok, "exclusive deve suceder apos todas as mutations terminarem")
	unlockEx()
}

func TestInstanceLocksConcurrentRace(t *testing.T) {
	var locks store.InstanceLocks
	var exActive atomic.Int32
	var mutActive atomic.Int32
	var wg sync.WaitGroup

	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 200 {
				if unlock, ok := locks.TryLockExclusive("i1"); ok {
					assert.Equal(t, int32(1), exActive.Add(1), "dois exclusive simultaneos")
					assert.Equal(t, int32(0), mutActive.Load(), "mutation ativa durante exclusive")
					exActive.Add(-1)
					unlock()
				}
			}
		}()
	}

	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 200 {
				if leave, ok := locks.TryEnterMutation("i1"); ok {
					mutActive.Add(1)
					assert.Equal(t, int32(0), exActive.Load(), "exclusive ativo durante mutation")
					mutActive.Add(-1)
					leave()
				}
			}
		}()
	}

	wg.Wait()
}
