// Package fakedayz imita o DayZServer_x64.exe o suficiente para testar o supervisor sem o jogo:
// le a linha de comando e os cfgs gerados, abre as portas do slot, responde A2S e RCon, escreve
// um .RPT e trata #shutdown. So e usado por testes: o binario de teste e copiado como
// server/DayZServer_x64.exe e, com ORD_FAKE_DAYZ=1 no ambiente, chama Main em vez dos testes.
//
// Comportamento por ORD_FAKE_MODE:
//
//	normal          sobe, responde e encerra limpo no #shutdown
//	missing_addon   escreve um erro de addon no .RPT e sai antes de ficar pronto
//	crash_boot      sai antes de ficar pronto, sem nada reconhecivel no log
//	crash_ready     fica pronto e cai 4 s depois, sem a marca de encerramento limpo
//	freeze_ready    fica pronto e para de responder a A2S e RCon (instancia travada)
//	hang_shutdown   aceita o #shutdown mas nao encerra
//
// ORD_FAKE_RCON_DELAY_MS atrasa a abertura do RCon (padrao 300 ms), como o DayZ real.
package fakedayz

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/rcon/rcontest"
)

// Enabled informa se o processo atual deve agir como o DayZ falso.
func Enabled() bool { return os.Getenv("ORD_FAKE_DAYZ") == "1" }

type args struct {
	config, profiles, bepath string
	port                     int
}

func parseArgs() args {
	var a args
	for _, s := range os.Args[1:] {
		k, v, _ := strings.Cut(s, "=")
		switch strings.ToLower(k) {
		case "-config":
			a.config = v
		case "-profiles":
			a.profiles = v
		case "-bepath":
			a.bepath = v
		case "-port":
			a.port, _ = strconv.Atoi(v)
		}
	}
	return a
}

func readKV(path, sep string) map[string]string {
	out := map[string]string{}
	f, err := os.Open(path)
	if err != nil {
		return out
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		k, v, ok := strings.Cut(line, sep)
		if !ok {
			continue
		}
		v = strings.TrimSuffix(strings.TrimSpace(v), ";")
		out[strings.ToLower(strings.TrimSpace(k))] = strings.Trim(v, `"`)
	}
	return out
}

// Main roda o servidor falso e nunca retorna.
func Main() {
	a := parseArgs()
	mode := os.Getenv("ORD_FAKE_MODE")
	if mode == "" {
		mode = "normal"
	}
	_ = os.MkdirAll(a.profiles, 0o750)
	rpt, _ := os.Create(filepath.Join(a.profiles, fmt.Sprintf("DayZServer_x64_%d.RPT", time.Now().UnixNano())))
	logf := func(format string, v ...any) {
		if rpt != nil {
			fmt.Fprintf(rpt, time.Now().Format("15:04:05.000")+" "+format+"\n", v...)
			_ = rpt.Sync()
		}
	}
	exit := func(code int, graceful bool) {
		if graceful {
			logf("ENGINE       : Game destroyed.")
			logf(" --- Termination successfully completed ---")
		}
		if rpt != nil {
			_ = rpt.Close()
		}
		os.Exit(code)
	}
	logf("== fake DayZServer %s modo=%s", strings.Join(os.Args[1:], " "), mode)

	be := readKV(filepath.Join(a.bepath, "BEServer_x64.cfg"), " ")
	cfg := readKV(a.config, "=")
	rconPort, _ := strconv.Atoi(be["rconport"])
	queryPort, _ := strconv.Atoi(cfg["steamqueryport"])

	switch mode {
	case "missing_addon":
		time.Sleep(300 * time.Millisecond)
		logf("Warning Message: Addon 'expansion_core' requires addon 'JM_CF_Scripts'")
		exit(1, false)
	case "crash_boot":
		time.Sleep(300 * time.Millisecond)
		exit(1, false)
	}

	// Portas do motor: P e P+2 (S-2).
	var keep []*net.UDPConn
	for _, p := range []int{a.port, a.port + 2} {
		c, err := net.ListenUDP("udp4", &net.UDPAddr{Port: p})
		if err != nil {
			logf("NETWORK: bind failed, port %d already in use", p)
			exit(1, false)
		}
		keep = append(keep, c)
	}
	_ = keep

	var frozen atomic.Bool
	go serveA2S(queryPort, cfg["hostname"], &frozen, logf)

	delay := 300 * time.Millisecond
	if v, err := strconv.Atoi(os.Getenv("ORD_FAKE_RCON_DELAY_MS")); err == nil {
		delay = time.Duration(v) * time.Millisecond
	}
	time.Sleep(delay)

	shutdown := make(chan struct{}, 1)
	srv, err := rcontest.Listen(fmt.Sprintf("%s:%d", be["rconip"], rconPort), be["rconpassword"])
	if err != nil {
		logf("BattlEye Server: Failed to initialize (%v)", err)
		exit(1, false)
	}
	srv.SetHandler(func(cmd string) string {
		logf("RCON> %s", cmd)
		switch cmd {
		case "#shutdown":
			select {
			case shutdown <- struct{}{}:
			default:
			}
			return ""
		case "players":
			return "Players on server:\n(0 players in total)"
		default:
			return ""
		}
	})
	logf("BattlEye Server: Initialized (fake)")

	switch mode {
	case "crash_ready":
		time.Sleep(4 * time.Second) // depois da readiness (o supervisor confere a cada 1 s)
		exit(1, false)
	case "freeze_ready":
		time.Sleep(4 * time.Second)
		frozen.Store(true)
		srv.SetIgnore(true)
	}

	<-shutdown
	logf("[Server] :: shutdown requested")
	if mode == "hang_shutdown" {
		select {}
	}
	time.Sleep(300 * time.Millisecond)
	exit(-1, true) // o DayZ real sai com 0xFFFFFFFF mesmo na parada limpa
}

// serveA2S responde A2S_INFO com challenge, como o DayZ.
func serveA2S(port int, hostname string, frozen *atomic.Bool, logf func(string, ...any)) {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{Port: port})
	if err != nil {
		logf("Steam query: bind failed on %d", port)
		return
	}
	challenge := []byte{0xAA, 0xBB, 0xCC, 0xDD}
	buf := make([]byte, 1500)
	for {
		n, from, err := c.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if frozen.Load() || n < 5 || buf[4] != 'T' {
			continue
		}
		if n < 5+20+4 || string(buf[n-4:n]) != string(challenge) {
			_, _ = c.WriteToUDP(append([]byte{0xFF, 0xFF, 0xFF, 0xFF, 'A'}, challenge...), from)
			continue
		}
		info := []byte{0xFF, 0xFF, 0xFF, 0xFF, 'I', 17}
		for _, s := range []string{hostname, "chernarusplus", "dayz", "DayZ"} {
			info = append(append(info, s...), 0)
		}
		info = binary.LittleEndian.AppendUint16(info, 0)
		info = append(info, 0, 4, 0, 'd', 'w', 0, 0)
		info = append(append(info, "1.30.fake"...), 0)
		_, _ = c.WriteToUDP(info, from)
	}
}
