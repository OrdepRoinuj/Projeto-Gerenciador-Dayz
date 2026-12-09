package auth

import (
	"container/list"
	"time"
)

const (
	defaultMaxFailureEntries = 4096
	failurePruneInterval     = 256
)

type failureEntry struct {
	key   string
	n     int
	until time.Time
}

// failureTracker guarda contadores de falha em memoria com limite fixo (eviccao LRU) e limpeza
// periodica de entradas expiradas, impedindo crescimento ilimitado sob ataques com chaves aleatorias.
type failureTracker struct {
	maxEntries int
	entries    map[string]*list.Element
	order      *list.List // frente = mais recente, tras = menos recente
	ops        int
}

func newFailureTracker(maxEntries int) *failureTracker {
	if maxEntries <= 0 {
		maxEntries = defaultMaxFailureEntries
	}
	return &failureTracker{
		maxEntries: maxEntries,
		entries:    make(map[string]*list.Element),
		order:      list.New(),
	}
}

func (t *failureTracker) isLimited(key string, now time.Time, limit int) bool {
	if t == nil || key == "" {
		return false
	}
	el, ok := t.entries[key]
	if !ok {
		return false
	}
	e := el.Value.(*failureEntry)
	if !now.Before(e.until) {
		t.removeElement(el)
		return false
	}
	return e.n >= limit
}

// fail registra uma falha para key. Quando sliding=true, cada falha renova until = now+window
// (lockout deslizante). Quando sliding=false, a janela comeca na 1a falha e fixa o bloqueio por
// window ao atingir limit (janela de taxa). Devolve a contagem atual e se acabou de cruzar limit.
func (t *failureTracker) fail(key string, now time.Time, window time.Duration, limit int, sliding bool) (int, bool) {
	if key == "" {
		return 0, false
	}
	t.ops++
	if t.ops >= failurePruneInterval {
		t.ops = 0
		t.pruneExpired(now)
	}
	if el, ok := t.entries[key]; ok {
		e := el.Value.(*failureEntry)
		if !now.Before(e.until) {
			e.n = 0
		}
		prev := e.n
		e.n++
		if sliding || e.n == 1 || e.n == limit {
			e.until = now.Add(window)
		}
		t.order.MoveToFront(el)
		return e.n, prev < limit && e.n >= limit
	}
	if len(t.entries) >= t.maxEntries {
		t.pruneExpired(now)
		for len(t.entries) >= t.maxEntries {
			back := t.order.Back()
			if back == nil {
				break
			}
			t.removeElement(back)
		}
	}
	e := &failureEntry{key: key, n: 1, until: now.Add(window)}
	el := t.order.PushFront(e)
	t.entries[key] = el
	return e.n, e.n >= limit
}

func (t *failureTracker) clear(key string) {
	if t == nil || key == "" {
		return
	}
	if el, ok := t.entries[key]; ok {
		t.removeElement(el)
	}
}

func (t *failureTracker) pruneExpired(now time.Time) {
	if t == nil {
		return
	}
	for el := t.order.Back(); el != nil; {
		prev := el.Prev()
		e := el.Value.(*failureEntry)
		if !now.Before(e.until) {
			t.removeElement(el)
		}
		el = prev
	}
}

func (t *failureTracker) removeElement(el *list.Element) {
	e := el.Value.(*failureEntry)
	delete(t.entries, e.key)
	t.order.Remove(el)
}

func (t *failureTracker) len() int {
	if t == nil {
		return 0
	}
	return len(t.entries)
}
