// Package fakesteamcmd imita o SteamCMD para testes: o binario de teste, com ORD_FAKE_STEAMCMD=1,
// chama Main. Comportamento por ORD_FAKE_STEAM_MODE:
//
//	ok              instala (cria uma arvore minima de servidor) e imprime Success!
//	transient_once  a primeira execucao falha com "Timeout downloading item"; as seguintes funcionam
//	guard           pede o codigo do Steam Guard e espera no stdin
//	nosub           falha com "No subscription"
//
// ORD_FAKE_STEAM_STATE aponta um arquivo usado para lembrar execucoes anteriores.
// ORD_FAKE_STEAM_TEMPLATE_VER muda o types.xml vanilla, simulando um update do template de missao.
package fakesteamcmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/platform"
)

// Enabled informa se o processo deve agir como o SteamCMD falso.
func Enabled() bool { return os.Getenv("ORD_FAKE_STEAMCMD") == "1" }

// BuildID e o buildid que o falso grava e reporta.
const BuildID = "16492811"

// Main roda e encerra o processo.
func Main() {
	args := os.Args[1:]
	var installDir, appID, workshopID string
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
			workshopID = args[i+2]
		case "+login":
			for j := i + 1; j < len(args) && !strings.HasPrefix(args[j], "+"); j++ {
				login = append(login, args[j])
			}
		}
	}
	if len(login) > 0 && login[0] != "anonymous" {
		fakeLogin(login)
	}
	// Como a Steam real (validacao W4, spec 15.6): o DayZ Server nao baixa anonimo.
	if (appID == "223350" || appID == "1042420") && info == "" && len(login) > 0 && login[0] == "anonymous" {
		fmt.Println("Connecting anonymously to Steam Public...OK")
		fmt.Printf("ERROR! Failed to install app '%s' (No subscription)\n", appID)
		os.Exit(8)
	}
	if workshopID != "" {
		fakeWorkshop(installDir, workshopID)
	}
	fmt.Println("Redirecting stderr to 'logs\\stderr.txt'")
	fmt.Println("Loading Steam API...OK")
	fmt.Println("Connecting anonymously to Steam Public...OK")

	switch os.Getenv("ORD_FAKE_STEAM_MODE") {
	case "guard":
		fmt.Print("Steam Guard code:")
		time.Sleep(time.Minute)
		os.Exit(5)
	case "nosub":
		fmt.Printf("ERROR! Failed to install app '%s' (No subscription)\n", appID)
		os.Exit(8)
	case "transient_once":
		state := os.Getenv("ORD_FAKE_STEAM_STATE")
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
			filepath.Join("mpmissions", "dayzOffline.chernarusplus", "db", "types.xml"): "<types><!-- " + os.Getenv("ORD_FAKE_STEAM_TEMPLATE_VER") + " --></types>",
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

// fakeLogin: login com usuario e, opcionalmente, senha e codigo.
//   - so usuario: com ORD_FAKE_STEAM_SESSION=none pede a senha (sem sessao em cache);
//   - senha "errada": falha; senha certa sem codigo com modo needguard: pede o Steam Guard;
//   - codigo "12345": aceito.
func fakeLogin(l []string) {
	user := l[0]
	if len(l) == 1 {
		if os.Getenv("ORD_FAKE_STEAM_SESSION") == "none" {
			fmt.Print("password: ")
			time.Sleep(time.Minute)
			os.Exit(5)
		}
		fmt.Printf("Logging in user '%s' to Steam Public...OK\n", user)
		return
	}
	pw := l[1]
	if pw == "errada" {
		fmt.Printf("Logging in user '%s' to Steam Public...\nFAILED (Invalid Password)\n", user)
		os.Exit(5)
	}
	if os.Getenv("ORD_FAKE_STEAM_MODE") == "needguard" && (len(l) < 3 || l[2] != "12345") {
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

// fakeWorkshop grava o item no cache e atualiza appworkshop_221100.acf como o SteamCMD.
// ORD_FAKE_WS_TIME define o timeupdated (versao); padrao 1731004800.
func fakeWorkshop(cache, id string) {
	ts := os.Getenv("ORD_FAKE_WS_TIME")
	if ts == "" {
		ts = "1731004800"
	}
	dir := filepath.Join(cache, "steamapps", "workshop", "content", "221100", id)
	files := map[string]string{
		filepath.Join("addons", "mod_"+id+".pbo"):                "pbo " + ts,
		filepath.Join("addons", "mod_"+id+".pbo.k"+id+".bisign"): "sig",
		filepath.Join("keys", "k"+id+".bikey"):                   "chave " + os.Getenv("ORD_FAKE_WS_KEY_"+id),
		"mod.cpp":                                                "name = \"mod " + id + "\";",
	}
	for rel, content := range files {
		p := filepath.Join(dir, rel)
		_ = os.MkdirAll(filepath.Dir(p), 0o750)
		_ = os.WriteFile(p, []byte(content), 0o640)
	}
	acf := filepath.Join(cache, "steamapps", "workshop", "appworkshop_221100.acf")
	_ = os.WriteFile(acf, []byte(fmt.Sprintf("\"AppWorkshop\"\n{\n\t\"appid\"\t\t\"221100\"\n\t\"WorkshopItemsInstalled\"\n\t{\n\t\t\"%s\"\n\t\t{\n\t\t\t\"size\"\t\t\"100\"\n\t\t\t\"timeupdated\"\t\t\"%s\"\n\t\t\t\"manifest\"\t\t\"1\"\n\t\t}\n\t}\n}\n", id, ts)), 0o640)
	fmt.Printf(" Downloading item %s ...\n", id)
	fmt.Printf("Success. Downloaded item %s to \"%s\" (100 bytes)\n", id, dir)
	os.Exit(0)
}
