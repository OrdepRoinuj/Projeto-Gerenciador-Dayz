package supervisor

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestCPUSampler(t *testing.T) {
	var c cpuSampler
	t0 := time.Unix(1000, 0)
	_, ok := c.percent(10*time.Second, t0, 4)
	assert.False(t, ok, "primeira amostra so registra")
	// 2 s de CPU em 1 s de relogio com 4 nucleos = 50% do host
	pct, ok := c.percent(12*time.Second, t0.Add(time.Second), 4)
	assert.True(t, ok)
	assert.InDelta(t, 50, pct, 0.01)
	pct, _ = c.percent(20*time.Second, t0.Add(2*time.Second), 4)
	assert.InDelta(t, 100, pct, 0.01, "limitado a 100")
	_, ok = c.percent(1*time.Second, t0.Add(3*time.Second), 4)
	assert.False(t, ok, "contador voltou (processo novo): ignora")
}
