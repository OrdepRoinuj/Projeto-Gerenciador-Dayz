// Package config carrega a configuracao do ToxicLoopZ com a precedencia da spec §7.1:
// flags > variaveis ORD_* > ord.toml > padroes. O resultado e uma struct tipada, validada
// uma unica vez no boot; o resto do codigo nunca chama viper.Get*.
//
// No ord.toml as chaves sao planas e iguais as variaveis sem o prefixo, em minusculas
// (ORD_SHUTDOWN_TIMEOUT_SEC -> shutdown_timeout_sec).
package config

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/platform"
)

// ErrInvalid marca configuracao invalida (exit 3 no daemon).
var ErrInvalid = errors.New("config invalida")

// Ports guarda as formulas de alocacao de portas (spec §4.2).
type Ports struct {
	BaseGame    int
	StrideGame  int
	BaseQuery   int
	StrideQuery int
	RConOffset  int
	MaxSlots    int
}

// SlotPorts sao as portas derivadas de um slot.
type SlotPorts struct {
	Game  int // -port; o motor reserva Game..Game+EngineSpan
	Query int // steamQueryPort
	RCon  int // RConPort
}

// EngineSpan e o tamanho da faixa reservada do motor acima da porta do jogo (P..P+4).
const EngineSpan = 4

// ForSlot deriva as portas de um slot.
func (p Ports) ForSlot(slot int) SlotPorts {
	g := p.BaseGame + slot*p.StrideGame
	return SlotPorts{Game: g, Query: p.BaseQuery + slot*p.StrideQuery, RCon: g + p.RConOffset}
}

// All lista todas as portas do slot, incluindo a faixa reservada do motor.
func (s SlotPorts) All() []int {
	out := make([]int, 0, EngineSpan+3)
	for i := 0; i <= EngineSpan; i++ {
		out = append(out, s.Game+i)
	}
	return append(out, s.Query, s.RCon)
}

// Config e a configuracao tipada do daemon e da CLI.
type Config struct {
	Env          string // "production" ou "development"
	DataDir      string
	ConfigFile   string // ord.toml usado, se existir
	DBPath       string
	SteamCMDPath string
	DepotDir     string
	InstancesDir string

	Ports Ports

	SteamCMDRetries int    // retentativas para falhas transitorias (spec §5.1)
	SteamUser       string // conta Steam dona do DayZ, para o Workshop (a senha nunca e guardada)

	ModCheckInterval     time.Duration // checagem em lote da Steam Web API (spec §5.1)
	ServerCheckInterval  time.Duration // checagem do buildid do servidor
	ClientUpdateMaxDelay time.Duration // atraso maximo de rollout de mods de cliente e do servidor (spec §5.2)
	ServerUpdateTimeout  time.Duration // prazo maximo do app_update em apply_update (padrao 30m, C10)
	DepotKeepVersions    int           // versoes recentes mantidas por mod mesmo sem uso (GC)
	LogRetentionDays     int           // limpeza de logs (spec §5.9)
	WipeRetentionDays    int           // snapshots de wipe (spec §5.8)
	ConfigHistoryMax     int           // revisoes de configuracao por instancia (spec §4.8)

	MasterKeyFile string
	MasterKey     string // hex; so aceito com Env=development

	// API HTTP/WS [F2]. Sem JWTSecret a API HTTP nao sobe (so o pipe local).
	APIBind       string
	APIPublicURL  string
	TrustedProxy  string // "none" (padrao), "cloudflare" ou "xff"
	CORSOrigins   []string
	TLSCertFile   string
	TLSKeyFile    string
	JWTSecret     string
	JWTAccessTTL  time.Duration
	JWTRefreshTTL time.Duration

	DiscordWebhookURL string // ORD_DISCORD_WEBHOOK_URL (sensivel: contem o token)

	ContentMaxFileMB  int // [F3] tamanho maximo de um arquivo de conteudo editavel
	ContentHistoryMax int // [F3] lotes de publicacao mantidos por instancia

	ShutdownTimeout  time.Duration // 30 s .. 240 s
	RPTInspect       time.Duration
	ReadyTimeout     time.Duration
	LivenessInterval time.Duration
	LivenessFailures int
	CrashLoopMax     int

	LogLevel  string // debug, info, warn, error
	LogFormat string // json ou console
}

// Development informa se o daemon roda em modo de desenvolvimento.
func (c *Config) Development() bool { return c.Env == "development" }

// DefaultDataDir e a raiz padrao (spec §1).
func DefaultDataDir() string {
	if runtime.GOOS == "windows" {
		return `C:\ToxicLoopZ`
	}
	return "/var/lib/toxicloopz"
}

// RegisterFlags adiciona as flags globais que a configuracao entende.
func RegisterFlags(fs *pflag.FlagSet) {
	fs.StringP("config", "c", "", "caminho do ord.toml (ORD_CONFIG_FILE)")
	fs.String("data-dir", "", "raiz de dados (ORD_DATA_DIR)")
	fs.String("db", "", "caminho do ord.db (ORD_DB_PATH)")
	fs.String("log-level", "", "debug, info, warn ou error (ORD_LOG_LEVEL)")
}

var flagKeys = map[string]string{
	"config":    "config_file",
	"data-dir":  "data_dir",
	"db":        "db_path",
	"log-level": "log_level",
}

func setDefaults(v *viper.Viper) {
	v.SetDefault("env", "production")
	v.SetDefault("data_dir", DefaultDataDir())
	v.SetDefault("port_base_game", 2302)
	v.SetDefault("port_stride_game", 100)
	v.SetDefault("port_base_query", 27016)
	v.SetDefault("port_stride_query", 10)
	v.SetDefault("port_rcon_offset", 8)
	v.SetDefault("port_max_slots", 20)
	v.SetDefault("shutdown_timeout_sec", 90)
	v.SetDefault("rpt_inspect_sec", 60)
	v.SetDefault("ready_timeout_sec", 600)
	v.SetDefault("liveness_interval_sec", 30)
	v.SetDefault("liveness_failures", 4)
	v.SetDefault("crash_loop_max", 3)
	v.SetDefault("steamcmd_retries", 3)
	v.SetDefault("mod_check_interval", "15m")
	v.SetDefault("server_check_interval", "30m")
	v.SetDefault("client_update_max_delay", "30m")
	v.SetDefault("server_update_timeout", "30m")
	v.SetDefault("depot_keep_versions", 2)
	v.SetDefault("log_retention_days", 14)
	v.SetDefault("wipe_retention_days", 30)
	v.SetDefault("config_history_max", 100)
	v.SetDefault("log_level", "info")
	v.SetDefault("log_format", "json")
	v.SetDefault("api_bind", "127.0.0.1:8740")
	v.SetDefault("trusted_proxy", "none")
	v.SetDefault("content_max_file_mb", 50)
	v.SetDefault("content_history_max", 50)
	v.SetDefault("jwt_access_ttl", "15m")
	v.SetDefault("jwt_refresh_ttl", "168h")
}

// knownKeys sao as chaves aceitas no ord.toml e como ORD_*.
var knownKeys = []string{
	"env", "data_dir", "config_file", "db_path", "steamcmd_path", "depot_dir", "instances_dir",
	"port_base_game", "port_stride_game", "port_base_query", "port_stride_query", "port_rcon_offset", "port_max_slots",
	"master_key_file", "master_key",
	"shutdown_timeout_sec", "rpt_inspect_sec", "ready_timeout_sec", "liveness_interval_sec", "liveness_failures", "crash_loop_max",
	"log_level", "log_format", "steamcmd_retries", "steam_user",
	"mod_check_interval", "server_check_interval", "client_update_max_delay", "server_update_timeout", "depot_keep_versions",
	"log_retention_days", "wipe_retention_days", "config_history_max",
	"api_bind", "api_public_url", "trusted_proxy", "cors_origins", "tls_cert_file", "tls_key_file", "jwt_secret", "jwt_access_ttl", "jwt_refresh_ttl", "discord_webhook_url", "content_max_file_mb", "content_history_max",
}

// Load monta a configuracao. fs pode ser nil (sem flags). getenv permite testes isolados do ambiente real.
func Load(fs *pflag.FlagSet, getenv func(string) string) (*Config, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	v := viper.New()
	setDefaults(v)
	// Variaveis de ambiente lidas explicitamente: evita AutomaticEnv pegar o ambiente real em testes.
	for _, k := range knownKeys {
		if val := getenv("ORD_" + strings.ToUpper(k)); val != "" {
			v.Set(k, val)
		}
	}
	if fs != nil {
		for flag, key := range flagKeys {
			if f := fs.Lookup(flag); f != nil && f.Changed {
				v.Set(key, f.Value.String())
			}
		}
	}

	// O ord.toml fica abaixo de flags e ambiente: le o arquivo e so preenche o que ninguem definiu.
	dataDir := v.GetString("data_dir")
	cfgFile := v.GetString("config_file")
	explicit := cfgFile != ""
	if !explicit {
		cfgFile = filepath.Join(dataDir, "config", "ord.toml")
	}
	if _, err := os.Stat(cfgFile); err == nil {
		fv := viper.New()
		fv.SetConfigFile(cfgFile)
		fv.SetConfigType("toml")
		if err := fv.ReadInConfig(); err != nil {
			return nil, fmt.Errorf("%w: lendo %s: %w", ErrInvalid, cfgFile, err)
		}
		for _, k := range fv.AllKeys() {
			if !slices.Contains(knownKeys, k) {
				return nil, fmt.Errorf("%w: chave desconhecida %q em %s", ErrInvalid, k, cfgFile)
			}
			if !v.IsSet(k) || isDefaultOnly(v, k, getenv, fs) {
				v.Set(k, fv.Get(k))
			}
		}
		dataDir = v.GetString("data_dir")
	} else if explicit {
		return nil, fmt.Errorf("%w: arquivo de configuracao %s nao encontrado", ErrInvalid, cfgFile)
	} else {
		cfgFile = ""
	}

	c := &Config{
		Env:          strings.ToLower(v.GetString("env")),
		DataDir:      dataDir,
		ConfigFile:   cfgFile,
		DBPath:       orDefault(v.GetString("db_path"), filepath.Join(dataDir, "data", "ord.db")),
		SteamCMDPath: orDefault(v.GetString("steamcmd_path"), filepath.Join(dataDir, "steamcmd", platform.SteamCMDBinary)),
		DepotDir:     orDefault(v.GetString("depot_dir"), filepath.Join(dataDir, "depot")),
		InstancesDir: orDefault(v.GetString("instances_dir"), filepath.Join(dataDir, "instances")),
		Ports: Ports{
			BaseGame: v.GetInt("port_base_game"), StrideGame: v.GetInt("port_stride_game"),
			BaseQuery: v.GetInt("port_base_query"), StrideQuery: v.GetInt("port_stride_query"),
			RConOffset: v.GetInt("port_rcon_offset"), MaxSlots: v.GetInt("port_max_slots"),
		},
		MasterKeyFile:        v.GetString("master_key_file"),
		MasterKey:            v.GetString("master_key"),
		APIBind:              v.GetString("api_bind"),
		APIPublicURL:         v.GetString("api_public_url"),
		TrustedProxy:         strings.ToLower(strings.TrimSpace(v.GetString("trusted_proxy"))),
		CORSOrigins:          splitCSV(v.GetString("cors_origins")),
		TLSCertFile:          v.GetString("tls_cert_file"),
		TLSKeyFile:           v.GetString("tls_key_file"),
		JWTSecret:            v.GetString("jwt_secret"),
		JWTAccessTTL:         v.GetDuration("jwt_access_ttl"),
		JWTRefreshTTL:        v.GetDuration("jwt_refresh_ttl"),
		DiscordWebhookURL:    v.GetString("discord_webhook_url"),
		ContentMaxFileMB:     v.GetInt("content_max_file_mb"),
		ContentHistoryMax:    v.GetInt("content_history_max"),
		ShutdownTimeout:      time.Duration(v.GetInt("shutdown_timeout_sec")) * time.Second,
		RPTInspect:           time.Duration(v.GetInt("rpt_inspect_sec")) * time.Second,
		ReadyTimeout:         time.Duration(v.GetInt("ready_timeout_sec")) * time.Second,
		LivenessInterval:     time.Duration(v.GetInt("liveness_interval_sec")) * time.Second,
		LivenessFailures:     v.GetInt("liveness_failures"),
		CrashLoopMax:         v.GetInt("crash_loop_max"),
		SteamCMDRetries:      v.GetInt("steamcmd_retries"),
		SteamUser:            v.GetString("steam_user"),
		ModCheckInterval:     v.GetDuration("mod_check_interval"),
		ServerCheckInterval:  v.GetDuration("server_check_interval"),
		ClientUpdateMaxDelay: v.GetDuration("client_update_max_delay"),
		ServerUpdateTimeout:  v.GetDuration("server_update_timeout"),
		DepotKeepVersions:    v.GetInt("depot_keep_versions"),
		LogRetentionDays:     v.GetInt("log_retention_days"),
		WipeRetentionDays:    v.GetInt("wipe_retention_days"),
		ConfigHistoryMax:     v.GetInt("config_history_max"),
		LogLevel:             strings.ToLower(v.GetString("log_level")),
		LogFormat:            strings.ToLower(v.GetString("log_format")),
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return c, nil
}

// isDefaultOnly diz se a chave so tem o valor padrao (nao veio de flag nem de ambiente).
func isDefaultOnly(_ *viper.Viper, key string, getenv func(string) string, fs *pflag.FlagSet) bool {
	if getenv("ORD_"+strings.ToUpper(key)) != "" {
		return false
	}
	if fs != nil {
		for flag, k := range flagKeys {
			if k == key {
				if f := fs.Lookup(flag); f != nil && f.Changed {
					return false
				}
			}
		}
	}
	return true
}

func splitCSV(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// Validate confere faixas e a ausencia de sobreposicao de portas entre todos os slots.
func (c *Config) Validate() error {
	var errs []error
	bad := func(format string, a ...any) {
		errs = append(errs, fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, a...)...))
	}
	if c.Env != "production" && c.Env != "development" {
		bad("ORD_ENV %q (use production ou development)", c.Env)
	}
	if !filepath.IsAbs(c.DataDir) {
		bad("ORD_DATA_DIR %q precisa ser absoluto (junctions so aceitam alvo absoluto)", c.DataDir)
	}
	if c.ShutdownTimeout < 30*time.Second || c.ShutdownTimeout > 240*time.Second {
		bad("ORD_SHUTDOWN_TIMEOUT_SEC %d fora de 30..240", int(c.ShutdownTimeout.Seconds()))
	}
	if c.ReadyTimeout < 30*time.Second {
		bad("ORD_READY_TIMEOUT_SEC %d abaixo de 30", int(c.ReadyTimeout.Seconds()))
	}
	if c.RPTInspect < 0 || c.LivenessInterval < 5*time.Second {
		bad("ORD_RPT_INSPECT_SEC/ORD_LIVENESS_INTERVAL_SEC fora da faixa")
	}
	if c.ModCheckInterval < time.Minute || c.ServerCheckInterval < time.Minute {
		bad("ORD_MOD_CHECK_INTERVAL e ORD_SERVER_CHECK_INTERVAL precisam ser >= 1m")
	}
	if c.ClientUpdateMaxDelay < 0 || c.DepotKeepVersions < 1 {
		bad("ORD_CLIENT_UPDATE_MAX_DELAY >= 0 e ORD_DEPOT_KEEP_VERSIONS >= 1")
	}
	if c.ServerUpdateTimeout < time.Minute {
		bad("ORD_SERVER_UPDATE_TIMEOUT precisa ser >= 1m")
	}
	if c.SteamCMDRetries < 0 || c.SteamCMDRetries > 10 {
		bad("ORD_STEAMCMD_RETRIES %d fora de 0..10", c.SteamCMDRetries)
	}
	if c.LivenessFailures < 1 || c.CrashLoopMax < 1 {
		bad("ORD_LIVENESS_FAILURES e ORD_CRASH_LOOP_MAX precisam ser >= 1")
	}
	if !slices.Contains([]string{"debug", "info", "warn", "error"}, c.LogLevel) {
		bad("ORD_LOG_LEVEL %q", c.LogLevel)
	}
	if c.LogFormat != "json" && c.LogFormat != "console" {
		bad("ORD_LOG_FORMAT %q (use json ou console)", c.LogFormat)
	}
	if c.MasterKey != "" && !c.Development() {
		bad("ORD_MASTER_KEY so e aceito com ORD_ENV=development; use ORD_MASTER_KEY_FILE ou DPAPI")
	}
	if c.ContentMaxFileMB < 1 || c.ContentMaxFileMB > 512 || c.ContentHistoryMax < 1 {
		bad("ORD_CONTENT_MAX_FILE_MB fora de 1..512 ou ORD_CONTENT_HISTORY_MAX < 1")
	}
	if c.JWTSecret != "" && len(c.JWTSecret) < 32 {
		bad("ORD_JWT_SECRET precisa ter pelo menos 32 bytes")
	}
	if c.JWTAccessTTL < time.Minute || c.JWTAccessTTL > time.Hour || c.JWTRefreshTTL < time.Hour {
		bad("ORD_JWT_ACCESS_TTL fora de 1m..1h ou ORD_JWT_REFRESH_TTL abaixo de 1h")
	}
	if (c.TLSCertFile == "") != (c.TLSKeyFile == "") {
		bad("ORD_TLS_CERT_FILE e ORD_TLS_KEY_FILE vao juntos")
	}
	if host, _, err := net.SplitHostPort(c.APIBind); err != nil {
		bad("ORD_API_BIND %q invalido (host:porta)", c.APIBind)
	} else if ip := net.ParseIP(host); (ip == nil || !ip.IsLoopback()) && host != "localhost" && c.TLSCertFile == "" {
		bad("ORD_API_BIND %q fora do loopback exige TLS (ORD_TLS_CERT_FILE) ou um proxy/tunel em 127.0.0.1", c.APIBind)
	}
	if !slices.Contains([]string{"none", "cloudflare", "xff"}, c.TrustedProxy) {
		bad("ORD_TRUSTED_PROXY %q (use none, cloudflare ou xff)", c.TrustedProxy)
	}
	if len(c.CORSOrigins) > 0 && !c.Development() {
		bad("ORD_CORS_ORIGINS so e aceito com ORD_ENV=development")
	}
	if err := c.Ports.Validate(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// Validate confere as formulas de porta: faixa valida e nenhuma colisao entre slots (spec §4.2).
func (p Ports) Validate() error {
	if p.MaxSlots < 1 || p.MaxSlots > 1000 {
		return fmt.Errorf("%w: ORD_PORT_MAX_SLOTS %d fora de 1..1000", ErrInvalid, p.MaxSlots)
	}
	if p.StrideGame < 1 || p.StrideQuery < 1 {
		return fmt.Errorf("%w: incrementos de porta precisam ser >= 1", ErrInvalid)
	}
	if p.RConOffset >= 0 && p.RConOffset <= EngineSpan {
		return fmt.Errorf("%w: ORD_PORT_RCON_OFFSET %d cai na faixa reservada do motor (0..%d)", ErrInvalid, p.RConOffset, EngineSpan)
	}
	owner := map[int]string{}
	for s := range p.MaxSlots {
		sp := p.ForSlot(s)
		for i, port := range sp.All() {
			if port < 1 || port > 65535 {
				return fmt.Errorf("%w: slot %d gera a porta %d, fora de 1..65535", ErrInvalid, s, port)
			}
			label := fmt.Sprintf("slot %d (%s)", s, portLabel(i))
			if prev, dup := owner[port]; dup {
				return fmt.Errorf("%w: porta %d usada por %s e por %s", ErrInvalid, port, prev, label)
			}
			owner[port] = label
		}
	}
	return nil
}

func portLabel(i int) string {
	switch {
	case i <= EngineSpan:
		return fmt.Sprintf("faixa do motor +%d", i)
	case i == EngineSpan+1:
		return "query"
	default:
		return "rcon"
	}
}
