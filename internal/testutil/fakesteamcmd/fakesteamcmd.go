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
)

// Enabled informa se o processo deve agir como o SteamCMD falso.
func Enabled() bool { return os.Getenv("ORD_FAKE_STEAMCMD") == "1" }

// BuildID e o buildid que o falso grava e reporta.
const BuildID = "16492811"

// Main roda e encerra o processo.
func Main() {
	args := os.Args[1:]
	var installDir, appID string
	info := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "+force_install_dir":
			installDir = args[i+1]
		case "+app_update":
			appID = args[i+1]
		case "+app_info_print":
			info = args[i+1]
		}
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
			"DayZServer_x64.exe":                                                        "fake",
			filepath.Join("battleye", "BEServer_x64.dll"):                               "fake",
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
