// Package workshop consulta a Steam Web API publica do Workshop (spec §4.3, §5.1). Nao exige API key.
package workshop

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// DefaultBaseURL e a API publica da Steam.
const DefaultBaseURL = "https://api.steampowered.com"

// AppDayZ e o AppID do Workshop do DayZ (cliente).
const AppDayZ = 221100

// Item e um item do Workshop.
type Item struct {
	ID          string
	Title       string
	TimeUpdated int64 // segundos (a versao final vem do .acf depois do download, spec §4.3)
	Result      int   // 1 = ok
	AppID       int
	Visibility  int // 0 publico, 1 amigos, 2 privado, 3 nao listado
	Banned      bool
}

// RemoteStatus mapeia o item para mods.remote_status.
func (i Item) RemoteStatus() string {
	switch {
	case i.Result == 1 && !i.Banned && i.Visibility != 2:
		return "ok"
	case i.Result == 9 || i.Banned:
		return "removed"
	case i.Visibility == 2:
		return "private"
	default:
		return "error"
	}
}

// Client consulta GetPublishedFileDetails em lote.
type Client struct {
	HTTP    *http.Client
	BaseURL string
}

// New cria um cliente com timeout.
func New() *Client {
	return &Client{HTTP: &http.Client{Timeout: 20 * time.Second}, BaseURL: DefaultBaseURL}
}

type flexInt int64

func (f *flexInt) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	switch s {
	case "", "null", "false":
		*f = 0
		return nil
	case "true":
		*f = 1
		return nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	*f = flexInt(n)
	return err
}

type apiResponse struct {
	Response struct {
		Result  int `json:"result"`
		Details []struct {
			ID          string  `json:"publishedfileid"`
			Result      int     `json:"result"`
			Title       string  `json:"title"`
			TimeUpdated flexInt `json:"time_updated"`
			AppID       flexInt `json:"consumer_app_id"`
			Visibility  flexInt `json:"visibility"`
			Banned      flexInt `json:"banned"`
		} `json:"publishedfiledetails"`
	} `json:"response"`
}

// Details consulta varios itens numa unica requisicao POST.
func (c *Client) Details(ctx context.Context, ids []string) (map[string]Item, error) {
	if len(ids) == 0 {
		return map[string]Item{}, nil
	}
	form := url.Values{}
	form.Set("itemcount", strconv.Itoa(len(ids)))
	for i, id := range ids {
		if _, err := strconv.ParseUint(id, 10, 64); err != nil {
			return nil, fmt.Errorf("workshop: id invalido %q", id)
		}
		form.Set(fmt.Sprintf("publishedfileids[%d]", i), id)
	}
	base := c.BaseURL
	if base == "" {
		base = DefaultBaseURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/ISteamRemoteStorage/GetPublishedFileDetails/v1/", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("workshop: consultando a Steam Web API: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("workshop: Steam Web API respondeu %s", resp.Status)
	}
	var r apiResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&r); err != nil {
		return nil, fmt.Errorf("workshop: resposta invalida: %w", err)
	}
	out := make(map[string]Item, len(r.Response.Details))
	for _, d := range r.Response.Details {
		out[d.ID] = Item{ID: d.ID, Title: d.Title, TimeUpdated: int64(d.TimeUpdated), Result: d.Result,
			AppID: int(d.AppID), Visibility: int(d.Visibility), Banned: d.Banned != 0}
	}
	return out, nil
}

// ParseID aceita o ID numerico ou um link do Workshop (...filedetails/?id=123).
func ParseID(s string) (string, error) {
	s = strings.TrimSpace(s)
	if u, err := url.Parse(s); err == nil && u.Scheme != "" {
		s = u.Query().Get("id")
	}
	if _, err := strconv.ParseUint(s, 10, 64); err != nil || s == "" {
		return "", fmt.Errorf("workshop: %q nao e um ID nem um link do Workshop", s)
	}
	return s, nil
}

// Collection devolve os itens de uma colecao em ordem; ok=false se o ID nao for uma colecao.
func (c *Client) Collection(ctx context.Context, id string) ([]string, bool, error) {
	if _, err := strconv.ParseUint(id, 10, 64); err != nil {
		return nil, false, fmt.Errorf("workshop: id invalido %q", id)
	}
	form := url.Values{"collectioncount": {"1"}, "publishedfileids[0]": {id}}
	base := c.BaseURL
	if base == "" {
		base = DefaultBaseURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/ISteamRemoteStorage/GetCollectionDetails/v1/", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, false, fmt.Errorf("workshop: consultando colecao: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("workshop: Steam Web API respondeu %s", resp.Status)
	}
	var r struct {
		Response struct {
			Details []struct {
				Result   int `json:"result"`
				Children []struct {
					ID        string  `json:"publishedfileid"`
					SortOrder flexInt `json:"sortorder"`
					FileType  flexInt `json:"filetype"`
				} `json:"children"`
			} `json:"collectiondetails"`
		} `json:"response"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&r); err != nil {
		return nil, false, fmt.Errorf("workshop: resposta invalida: %w", err)
	}
	if len(r.Response.Details) == 0 || r.Response.Details[0].Result != 1 || len(r.Response.Details[0].Children) == 0 {
		return nil, false, nil
	}
	ch := r.Response.Details[0].Children
	sort.SliceStable(ch, func(i, j int) bool { return ch[i].SortOrder < ch[j].SortOrder })
	out := make([]string, 0, len(ch))
	for _, c := range ch {
		if c.FileType == 0 { // 0 = item; colecoes aninhadas nao sao expandidas
			out = append(out, c.ID)
		}
	}
	return out, true, nil
}
