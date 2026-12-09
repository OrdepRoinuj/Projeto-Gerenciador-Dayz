// Package fakesteamcmd imita o SteamCMD para testes: o binario de teste, com FAKE_STEAMCMD=1,
// chama Main. Comportamento por FAKE_STEAM_MODE:
//
//	ok              instala (cria uma arvore minima de servidor) e imprime Success!
//	transient_once  a primeira execucao falha com "Timeout downloading item"; as seguintes funcionam
//	guard           pede o codigo do Steam Guard e espera no stdin
//	nosub           falha com "No subscription"
//
// FAKE_STEAM_STATE aponta um arquivo usado para lembrar execucoes anteriores.
// FAKE_STEAM_TEMPLATE_VER muda o types.xml vanilla, simulando um update do template de missao.
package fakesteamcmd

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/platform"
)

// Enabled informa se o processo deve agir como o SteamCMD falso.
func Enabled() bool { return os.Getenv("FAKE_STEAMCMD") == "1" }

// BuildID e o buildid que o falso grava e reporta.
const BuildID = "16492811"

// Main roda e encerra o processo.
func Main() {
	args := os.Args[1:]
	if p := os.Getenv("FAKE_STEAM_ARGS_FILE"); p != "" {
		_ = os.WriteFile(p, []byte(strings.Join(args, "\n")), 0o600)
	}
	if p := os.Getenv("FAKE_STEAM_ENV_FILE"); p != "" {
		_ = os.WriteFile(p, []byte(strings.Join(os.Environ(), "\n")), 0o600)
	}
	var installDir, appID string
	var workshopIDs []string
	var login []string
	info := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "+force_install_dir":
			installDir = args[i+1]
		case "+app_update":
			appID = args[i+1]
		case "+app_info_print":
			info = args[i+1]
		case "+workshop_download_item":
			if i+2 < len(args) {
				workshopIDs = append(workshopIDs, args[i+2])
			}
		case "+login":
			for j := i + 1; j < len(args) && !strings.HasPrefix(args[j], "+"); j++ {
				login = append(login, args[j])
			}
		}
	}
	if len(login) > 0 && login[0] != "anonymous" {
		interactiveOnly := appID == "" && info == "" && len(workshopIDs) == 0
		fakeLogin(login, interactiveOnly)
	}
	// Como a Steam real (validacao W4, spec 15.6): o DayZ Server nao baixa anonimo.
	if (appID == "223350" || appID == "1042420") && info == "" && len(login) > 0 && login[0] == "anonymous" {
		fmt.Println("Connecting anonymously to Steam Public...OK")
		fmt.Printf("ERROR! Failed to install app '%s' (No subscription)\n", appID)
		os.Exit(8)
	}
	if len(workshopIDs) > 0 {
		fakeWorkshopBatch(installDir, workshopIDs)
	}
	fmt.Println("Redirecting stderr to 'logs\\stderr.txt'")
	fmt.Println("Loading Steam API...OK")
	fmt.Println("Connecting anonymously to Steam Public...OK")

	switch os.Getenv("FAKE_STEAM_MODE") {
	case "guard":
		fmt.Print("Steam Guard code:")
		time.Sleep(time.Minute)
		os.Exit(5)
	case "hang":
		time.Sleep(time.Minute)
		os.Exit(0)
	case "nosub":
		fmt.Printf("ERROR! Failed to install app '%s' (No subscription)\n", appID)
		os.Exit(8)
	case "transient_once":
		state := os.Getenv("FAKE_STEAM_STATE")
		if _, err := os.Stat(state); err != nil {
			_ = os.WriteFile(state, []byte("1"), 0o600)
			fmt.Println("ERROR! Timeout downloading item 223350")
			os.Exit(10)
		}
	}

	if info != "" {
		fmt.Printf(`AppID : %s, change number : 1/0, last change : now
"%s"
{
	"common" { "name" "DayZ Server" }
	"depots"
	{
		"branches"
		{
			"public" { "buildid" "%s" "timeupdated" "1795000000" }
			"experimental" { "buildid" "99999999" }
		}
	}
}
`, info, info, BuildID)
		os.Exit(0)
	}

	for _, p := range []float64{0, 33.3, 66.6, 100} {
		fmt.Printf(" Update state (0x61) downloading, progress: %.2f (%d / 300)\r", p, int(p*3))
	}
	fmt.Println()
	if installDir != "" {
		files := map[string]string{
			platform.ServerBinary:                                                       "fake",
			filepath.Join("battleye", platform.BattlEyeLib):                             "fake",
			filepath.Join("mpmissions", "dayzOffline.chernarusplus", "init.c"):          "void main() {}",
			filepath.Join("mpmissions", "dayzOffline.chernarusplus", "db", "types.xml"): "<types><!-- " + os.Getenv("FAKE_STEAM_TEMPLATE_VER") + " --></types>",
			filepath.Join("mpmissions", "dayzOffline.enoch", "init.c"):                  "void main() {}",
			filepath.Join("steamapps", "appmanifest_"+appID+".acf"): fmt.Sprintf(
				"\"AppState\"\n{\n\t\"appid\"\t\t\"%s\"\n\t\"StateFlags\"\t\t\"4\"\n\t\"installdir\"\t\t\"DayZServer\"\n\t\"buildid\"\t\t\"%s\"\n}\n", appID, BuildID),
		}
		for rel, content := range files {
			p := filepath.Join(installDir, rel)
			_ = os.MkdirAll(filepath.Dir(p), 0o750)
			if err := os.WriteFile(p, []byte(content), 0o640); err != nil {
				fmt.Println("ERROR! Disk write failure:", err)
				os.Exit(7)
			}
		}
	}
	fmt.Printf("Success! App '%s' fully installed.\n", strings.TrimSpace(appID))
	os.Exit(0)
}

// fakeLogin: login com usuario e senha via stdin (ao detectar "password: ") ou argumentos legados.
//   - login interativo (+login <user> +quit) ou FAKE_STEAM_SESSION=none: imprime "password: " e le do stdin;
//   - senha "errada": falha; senha certa sem codigo com modo needguard: pede o Steam Guard no stdin;
//   - codigo "12345": aceito.
func fakeLogin(l []string, interactiveOnly bool) {
	user := l[0]
	if len(l) == 1 {
		if interactiveOnly || os.Getenv("FAKE_STEAM_SESSION") == "none" {
			if os.Getenv("FAKE_STEAM_CACHED_MSG") == "1" {
				fmt.Println("Cached credentials not found.")
			}
			fmt.Print("password: ")
			reader := bufio.NewReader(os.Stdin)
			line, err := reader.ReadString('\n')
			if err != nil && line == "" {
				time.Sleep(time.Minute)
				os.Exit(5)
			}
			pw := strings.TrimRight(line, "\r\n")
			if pw == "errada" {
				fmt.Printf("Logging in user '%s' to Steam Public...\nFAILED (Invalid Password)\n", user)
				os.Exit(5)
			}
			if os.Getenv("FAKE_STEAM_MODE") == "needguard" {
				fmt.Print("Steam Guard code:")
				gline, gerr := reader.ReadString('\n')
				if gerr != nil && gline == "" {
					time.Sleep(time.Minute)
					os.Exit(5)
				}
				code := strings.TrimRight(gline, "\r\n")
				if code != "12345" {
					fmt.Println("FAILED (Invalid Login Auth Code)")
					os.Exit(5)
				}
				fmt.Println("Steam Guard code provided.")
			}
			fmt.Printf("Logging in user '%s' to Steam Public...OK\nWaiting for user info...OK\n", user)
			if interactiveOnly {
				os.Exit(0)
			}
			return
		}
		fmt.Printf("Logging in user '%s' to Steam Public...OK\n", user)
		return
	}
	pw := l[1]
	if pw == "errada" {
		fmt.Printf("Logging in user '%s' to Steam Public...\nFAILED (Invalid Password)\n", user)
		os.Exit(5)
	}
	if os.Getenv("FAKE_STEAM_MODE") == "needguard" && (len(l) < 3 || l[2] != "12345") {
		fmt.Print("Steam Guard code:")
		time.Sleep(time.Minute)
		os.Exit(5)
	}
	if len(l) >= 3 {
		// como o SteamCMD real: confirma o codigo antes de logar (spec 15.6: a deteccao do Steam
		// Guard nao pode confundir esta linha com um pedido de codigo)
		fmt.Println("Steam Guard code provided.")
	}
	fmt.Printf("Logging in user '%s' to Steam Public...OK\nWaiting for user info...OK\n", user)
}

// fakeWorkshopBatch grava um ou mais itens no cache e atualiza appworkshop_221100.acf como o SteamCMD.
// Variaveis de ambiente suportadas em testes:
//   - FAKE_WS_TIME: define o timeupdated (padrao 1731004800)
//   - FAKE_WS_FAIL_IDS: lista separada por virgula de IDs que sempre falham com Timeout
//   - FAKE_WS_FAIL_ONCE_IDS: lista separada por virgula de IDs que falham apenas na 1a tentativa (usa FAKE_STEAM_STATE)
//   - FAKE_WS_INVOCATIONS: arquivo onde cada invocacao acrescenta uma linha com os IDs recebidos
func fakeWorkshopBatch(cache string, ids []string) {
	if logFile := os.Getenv("FAKE_WS_INVOCATIONS"); logFile != "" {
		if f, err := os.OpenFile(logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			_, _ = fmt.Fprintln(f, strings.Join(ids, ","))
			_ = f.Close()
		}
	}
	switch os.Getenv("FAKE_STEAM_MODE") {
	case "guard":
		fmt.Print("Steam Guard code:")
		time.Sleep(time.Minute)
		os.Exit(5)
	case "hang":
		time.Sleep(time.Minute)
		os.Exit(0)
	case "nosub":
		fmt.Println("ERROR! Failed to install app '221100' (No subscription)")
		os.Exit(8)
	case "disk":
		fmt.Println("ERROR! Not enough disk space")
		os.Exit(7)
	}

	ts := os.Getenv("FAKE_WS_TIME")
	if ts == "" {
		ts = "1731004800"
	}
	failAlways := csvSet(os.Getenv("FAKE_WS_FAIL_IDS"))
	failOnce := csvSet(os.Getenv("FAKE_WS_FAIL_ONCE_IDS"))
	stateDir := os.Getenv("FAKE_STEAM_STATE")

	var acfItems strings.Builder
	anyFailed := false
	for _, id := range ids {
		fmt.Printf(" Downloading item %s ...\n", id)
		if failAlways[id] {
			anyFailed = true
			fmt.Printf("ERROR! Download item %s failed (Timeout).\n", id)
			continue
		}
		if failOnce[id] && stateDir != "" {
			marker := stateDir + ".ws." + id
			if _, err := os.Stat(marker); err != nil {
				_ = os.MkdirAll(filepath.Dir(marker), 0o750)
				_ = os.WriteFile(marker, []byte("1"), 0o600)
				anyFailed = true
				fmt.Printf("ERROR! Download item %s failed (Timeout).\n", id)
				continue
			}
		}
		fmt.Printf(" Update state (0x61) downloading, progress: 50.00 (50 / 100)\r\n")
		fmt.Printf(" Update state (0x61) downloading, progress: 100.00 (100 / 100)\r\n")

		dir := filepath.Join(cache, "steamapps", "workshop", "content", "221100", id)
		files := map[string]string{
			filepath.Join("addons", "mod_"+id+".pbo"):                "pbo " + ts,
			filepath.Join("addons", "mod_"+id+".pbo.k"+id+".bisign"): "sig",
			filepath.Join("keys", "k"+id+".bikey"):                   "chave " + os.Getenv("FAKE_WS_KEY_"+id),
			"mod.cpp":                                                "name = \"mod " + id + "\";",
		}
		for rel, content := range files {
			p := filepath.Join(dir, rel)
			_ = os.MkdirAll(filepath.Dir(p), 0o750)
			_ = os.WriteFile(p, []byte(content), 0o640)
		}
		fmt.Fprintf(&acfItems, "\t\t\"%s\"\n\t\t{\n\t\t\t\"size\"\t\t\"100\"\n\t\t\t\"timeupdated\"\t\t\"%s\"\n\t\t\t\"manifest\"\t\t\"1\"\n\t\t}\n", id, ts)
		fmt.Printf("Success. Downloaded item %s to \"%s\" (100 bytes)\n", id, dir)
	}
	acf := filepath.Join(cache, "steamapps", "workshop", "appworkshop_221100.acf")
	_ = os.MkdirAll(filepath.Dir(acf), 0o750)
	_ = os.WriteFile(acf, []byte(fmt.Sprintf("\"AppWorkshop\"\n{\n\t\"appid\"\t\t\"221100\"\n\t\"WorkshopItemsInstalled\"\n\t{\n%s\t}\n}\n", acfItems.String())), 0o640)
	if anyFailed {
		os.Exit(10)
	}
	os.Exit(0)
}

func csvSet(raw string) map[string]bool {
	out := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		if s := strings.TrimSpace(part); s != "" {
			out[s] = true
		}
	}
	return out
}
