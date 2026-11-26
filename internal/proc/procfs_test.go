package proc

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseStat(t *testing.T) {
	// nome com espaco e parenteses: so o ultimo ")" fecha o campo 2
	line := "4242 (Dayz (x) srv) S 1 4242 4242 0 -1 4194560 1234 0 0 0 750 125 0 0 20 0 64 0 987654 123456789 4567 18446744073709551615\n"
	s, err := parseStat([]byte(line))
	require.NoError(t, err)
	assert.Equal(t, byte('S'), s.State)
	assert.Equal(t, uint64(750), s.UTime)
	assert.Equal(t, uint64(125), s.STime)
	assert.Equal(t, uint64(987654), s.StartTime)

	_, err = parseStat([]byte("1 (x) S 1 2"))
	require.Error(t, err)
	_, err = parseStat([]byte("sem parenteses"))
	require.Error(t, err)
}

func TestParseBootTimeAndStart(t *testing.T) {
	b, err := parseBootTime([]byte("cpu  1 2 3\nintr 5\nbtime 1764140000\nprocesses 10\n"))
	require.NoError(t, err)
	assert.Equal(t, int64(1764140000), b)
	assert.Equal(t, int64(1764140000)*1000+9876540, startedAtMs(b, 987654))
	_, err = parseBootTime([]byte("cpu 1\n"))
	require.Error(t, err)
}

func TestParseRssAnonAndExe(t *testing.T) {
	status := "Name:\tDayZServer\nVmRSS:\t 9000000 kB\nRssAnon:\t 6000000 kB\nRssFile:\t 3000000 kB\n"
	v, err := parseRssAnon([]byte(status))
	require.NoError(t, err)
	assert.Equal(t, uint64(6000000*1024), v, "so a memoria anonima, sem o cache dos .pbo (RssFile)")
	_, err = parseRssAnon([]byte("Name:\tx\n"))
	require.Error(t, err)

	assert.Equal(t, "/srv/ord/instances/a/server/DayZServer", cleanExe("/srv/ord/instances/a/server/DayZServer (deleted)"))
	assert.Equal(t, "/usr/bin/sleep", cleanExe("/usr/bin/sleep"))
}
