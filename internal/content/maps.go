package content

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

var mapNameRe = regexp.MustCompile(`^[a-z0-9_]{2,40}$`)

// MapImageMaxMB e o limite da imagem de mapa enviada.
const MapImageMaxMB = 32

// ErrPayloadTooLarge indica que o upload excedeu o limite maximo permitido (HTTP 413).
var ErrPayloadTooLarge = errors.New("content: arquivo excede o limite permitido")

// WorldSize e o lado do mapa em metros, pelo nome normalizado do mapa (dayzOffline.<mapa> / ord.<mapa>).
// Mapas fora da tabela nao tem a regra de coordenada ate o tamanho ser configurado manualmente.
var WorldSize = map[string]float64{
	// Mapas oficiais DayZ
	"chernarusplus": 15360,
	"enoch":         12800,
	"sakhal":        15360,

	// Aliases e mapas da comunidade DayZ
	"alteria":            8192,
	"altis":              30720,
	"anastara":           10240,
	"antoria":            10240,
	"arsteinen":          15360,
	"avalon":             12288,
	"banov":              15360,
	"barrington":         10240,
	"bitterroot":         12288,
	"chernarus":          15360,
	"chernarusplusgloom": 15360,
	"chiemsee":           10240,
	"deadfall":           10240,
	"deerisle":           16384,
	"esseker":            12800,
	"exclusionzone":      20480,
	"gryfen":             10240,
	"hashima":            5120,
	"iztek":              8192,
	"livonia":            12800,
	"lux":                15360,
	"malden":             12800,
	"melkart":            20480,
	"namalsk":            12800,
	"napf":               20480,
	"nyheim":             5120,
	"panthera":           10240,
	"pnw":                10240,
	"pripyat":            20480,
	"rostow":             14336,
	"sahrani":            20480,
	"stuartisland":       5120,
	"takistan":           12800,
	"takistanplus":       12800,
	"tanoa":              15360,
	"taviana":            25600,
	"valning":            10240,
	"vela":               10240,
	"vis_island":         20480,
	"yiprit":             20480,
}

// LookupWorldSize resolve o lado do mundo (em metros) de forma case-insensitive pelo nome do
// mapa ("Banov", "NYHEIM", "vis_island") ou nome de missao ("dayzOffline.Bitterroot", "ord.TakistanPlus").
func LookupWorldSize(name string) (float64, bool) {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		return 0, false
	}
	if size, ok := WorldSize[key]; ok {
		return size, true
	}
	if i := strings.LastIndexByte(key, '.'); i >= 0 && i < len(key)-1 {
		if size, ok := WorldSize[key[i+1:]]; ok {
			return size, true
		}
	}
	return 0, false
}

// imageExt aceita so formatos que o navegador mostra; o tipo vem dos primeiros bytes, nao do nome.
func imageExt(head []byte) (string, string, bool) {
	switch {
	case len(head) >= 8 && string(head[:8]) == "\x89PNG\r\n\x1a\n":
		return "png", "image/png", true
	case len(head) >= 3 && head[0] == 0xFF && head[1] == 0xD8 && head[2] == 0xFF:
		return "jpg", "image/jpeg", true
	case len(head) >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WEBP":
		return "webp", "image/webp", true
	}
	return "", "", false
}

// MapInfo descreve um mapa para a tela Spawns no mapa.
type MapInfo struct {
	Map       string  `json:"map"`
	WorldSize float64 `json:"world_size"` // 0 = desconhecido (configure)
	Source    string  `json:"source"`     // configured, builtin, unknown
	HasImage  bool    `json:"has_image"`
}

func (s *Service) mapsDir() string { return filepath.Join(s.Cfg.DataDir, "maps") }

func checkMap(m string) error {
	if !mapNameRe.MatchString(m) {
		return cli.Codef(cli.ExitUsage, "nome de mapa invalido: %q", m)
	}
	return nil
}

// Map devolve tamanho do mundo e se ha imagem.
func (s *Service) Map(ctx context.Context, m string) (MapInfo, error) {
	if err := checkMap(m); err != nil {
		return MapInfo{}, err
	}
	out := MapInfo{Map: m, Source: "unknown"}
	if size, ok := LookupWorldSize(m); ok {
		out.WorldSize, out.Source = size, "builtin"
	}
	ms, err := s.Store.R.GetMapSettings(ctx, m)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return MapInfo{}, err
	}
	if err == nil {
		if ms.WorldSize != nil && *ms.WorldSize > 0 {
			out.WorldSize, out.Source = *ms.WorldSize, "configured"
		}
		if ms.ImageExt != nil {
			_, statErr := os.Stat(filepath.Join(s.mapsDir(), m+"."+*ms.ImageExt))
			out.HasImage = statErr == nil
		}
	}
	return out, nil
}

// worldSize e o tamanho usado pelo validador (configurado vence a tabela interna).
func (s *Service) worldSize(ctx context.Context, m string) (float64, bool) {
	if m == "" {
		return 0, false
	}
	info, err := s.Map(ctx, m)
	if err != nil || info.WorldSize <= 0 {
		return 0, false
	}
	return info.WorldSize, true
}

// SetWorldSize configura o lado do mundo em metros.
func (s *Service) SetWorldSize(ctx context.Context, m string, size float64, by string) error {
	if err := checkMap(m); err != nil {
		return err
	}
	if size < 1000 || size > 100000 {
		return cli.Codef(cli.ExitUsage, "tamanho do mundo fora de 1000..100000 m")
	}
	return s.Store.W.UpsertMapWorldSize(ctx, dbq.UpsertMapWorldSizeParams{Map: m, WorldSize: &size, UpdatedBy: by, UpdatedAt: s.now().UnixMilli()})
}

// SaveMapImage grava a imagem enviada (PNG, JPEG ou WebP, ate 32 MB) para o mapa em streaming,
// validando os magic bytes no cabecalho inicial antes de copiar para temporario + Sync + rename atomico.
func (s *Service) SaveMapImage(ctx context.Context, m string, r io.Reader, by string) error {
	if err := checkMap(m); err != nil {
		return err
	}
	if s.Cfg.DataDir == "" {
		return errors.New("content: ORD_DATA_DIR vazio; sem onde guardar a imagem do mapa")
	}
	var head [12]byte
	n, err := io.ReadFull(r, head[:])
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return err
	}
	ext, _, ok := imageExt(head[:n])
	if !ok {
		return cli.Codef(cli.ExitUsage, "imagem precisa ser PNG, JPEG ou WebP")
	}
	mapsDir := s.mapsDir()
	if err := os.MkdirAll(mapsDir, 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(mapsDir, m+".*.ord.tmp")
	if err != nil {
		return fmt.Errorf("content: criando temporario da imagem do mapa: %w", err)
	}
	tmpPath := tmp.Name()
	committed := false
	defer func() {
		if tmp != nil {
			_ = tmp.Close()
		}
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(head[:n]); err != nil {
		return fmt.Errorf("content: gravando cabecalho da imagem do mapa: %w", err)
	}
	const maxBytes = int64(MapImageMaxMB) << 20
	remaining := maxBytes - int64(n)
	copied, err := io.Copy(tmp, io.LimitReader(r, remaining+1))
	if err != nil {
		return err
	}
	if copied > remaining {
		return cli.WithCode(cli.ExitUsage, fmt.Errorf("%w: imagem acima de %d MB", ErrPayloadTooLarge, MapImageMaxMB))
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("content: sincronizando imagem do mapa: %w", err)
	}
	if err := tmp.Close(); err != nil {
		tmp = nil
		return fmt.Errorf("content: fechando temporario da imagem do mapa: %w", err)
	}
	tmp = nil
	dst := filepath.Join(mapsDir, m+"."+ext)
	if err := replaceFile(tmpPath, dst); err != nil {
		return fmt.Errorf("content: gravando imagem do mapa: %w", err)
	}
	committed = true
	for _, old := range []string{"png", "jpg", "webp"} {
		if old != ext {
			_ = os.Remove(filepath.Join(mapsDir, m+"."+old))
		}
	}
	return s.Store.W.UpsertMapImage(ctx, dbq.UpsertMapImageParams{Map: m, ImageExt: &ext, UpdatedBy: by, UpdatedAt: s.now().UnixMilli()})
}

// MapImage abre a imagem do mapa e devolve o tipo de conteudo.
func (s *Service) MapImage(ctx context.Context, m string) (*os.File, string, error) {
	if err := checkMap(m); err != nil {
		return nil, "", err
	}
	ms, err := s.Store.R.GetMapSettings(ctx, m)
	if err != nil || ms.ImageExt == nil {
		return nil, "", cli.Codef(cli.ExitUsage, "o mapa %s nao tem imagem: envie uma na tela Spawns no mapa", m)
	}
	f, err := os.Open(filepath.Join(s.mapsDir(), m+"."+*ms.ImageExt))
	if err != nil {
		return nil, "", cli.Codef(cli.ExitUsage, "imagem do mapa %s nao encontrada", m)
	}
	ct := map[string]string{"png": "image/png", "jpg": "image/jpeg", "webp": "image/webp"}[strings.ToLower(*ms.ImageExt)]
	return f, ct, nil
}

// MapOf devolve o mapa da instancia (para a tela e o validador).
func (s *Service) MapOf(ctx context.Context, id string) (string, error) {
	inst, err := s.instance(ctx, id)
	if err != nil {
		return "", err
	}
	return mapName(inst), nil
}
