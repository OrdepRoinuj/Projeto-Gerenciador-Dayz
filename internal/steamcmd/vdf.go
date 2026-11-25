package steamcmd

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Node e um no do formato KeyValues (VDF) usado nos .acf e no app_info_print.
type Node struct {
	Value    string
	Children map[string]*Node // chaves em minusculas: o formato nao diferencia maiusculas
	Order    []string
}

// Get percorre o caminho de chaves (sem diferenciar maiusculas). Devolve nil se nao existir.
func (n *Node) Get(path ...string) *Node {
	cur := n
	for _, k := range path {
		if cur == nil || cur.Children == nil {
			return nil
		}
		cur = cur.Children[strings.ToLower(k)]
	}
	return cur
}

// String devolve o valor do caminho ou "".
func (n *Node) String(path ...string) string {
	if v := n.Get(path...); v != nil {
		return v.Value
	}
	return ""
}

var errVDF = errors.New("steamcmd: VDF invalido")

type tokenizer struct {
	r    *bufio.Reader
	line int
}

// next devolve o proximo token: string entre aspas, palavra solta, "{" ou "}".
func (t *tokenizer) next() (tok string, quoted bool, err error) {
	for {
		c, err := t.r.ReadByte()
		if err != nil {
			return "", false, err
		}
		switch c {
		case '\n':
			t.line++
		case ' ', '\t', '\r':
		case '/':
			if p, _ := t.r.Peek(1); len(p) == 1 && p[0] == '/' {
				_, _ = t.r.ReadString('\n')
				t.line++
			}
		case '{', '}':
			return string(c), false, nil
		case '"':
			var b strings.Builder
			for {
				c, err := t.r.ReadByte()
				if err != nil {
					return "", false, fmt.Errorf("%w: aspas sem fechamento na linha %d", errVDF, t.line+1)
				}
				if c == '\\' {
					n, err := t.r.ReadByte()
					if err != nil {
						return "", false, errVDF
					}
					switch n {
					case 'n':
						b.WriteByte('\n')
					case 't':
						b.WriteByte('\t')
					default:
						b.WriteByte(n)
					}
					continue
				}
				if c == '"' {
					return b.String(), true, nil
				}
				b.WriteByte(c)
			}
		default:
			var b strings.Builder
			b.WriteByte(c)
			for {
				p, err := t.r.Peek(1)
				if err != nil || strings.ContainsRune(" \t\r\n{}\"", rune(p[0])) {
					break
				}
				c, _ := t.r.ReadByte()
				b.WriteByte(c)
			}
			return b.String(), false, nil
		}
	}
}

// ParseVDF le um documento KeyValues. A raiz devolvida contem as chaves de topo.
func ParseVDF(r io.Reader) (*Node, error) {
	t := &tokenizer{r: bufio.NewReader(r)}
	root := &Node{Children: map[string]*Node{}}
	if err := parseBlock(t, root, true); err != nil {
		return nil, err
	}
	return root, nil
}

func parseBlock(t *tokenizer, parent *Node, top bool) error {
	for {
		key, _, err := t.next()
		if errors.Is(err, io.EOF) {
			if top {
				return nil
			}
			return fmt.Errorf("%w: bloco sem fechamento", errVDF)
		}
		if err != nil {
			return err
		}
		if key == "}" {
			if top {
				return fmt.Errorf("%w: } sem abertura na linha %d", errVDF, t.line+1)
			}
			return nil
		}
		if key == "{" {
			return fmt.Errorf("%w: { sem chave na linha %d", errVDF, t.line+1)
		}
		val, quoted, err := t.next()
		if err != nil {
			return fmt.Errorf("%w: chave %q sem valor", errVDF, key)
		}
		child := &Node{}
		switch {
		case val == "{" && !quoted:
			child.Children = map[string]*Node{}
			if err := parseBlock(t, child, false); err != nil {
				return err
			}
		case val == "}" && !quoted:
			return fmt.Errorf("%w: chave %q sem valor", errVDF, key)
		default:
			child.Value = val
		}
		lk := strings.ToLower(key)
		if _, dup := parent.Children[lk]; !dup {
			parent.Order = append(parent.Order, key)
		}
		parent.Children[lk] = child
	}
}

// AppManifest e o que interessa do appmanifest_<appid>.acf.
type AppManifest struct {
	AppID      string
	BuildID    string
	StateFlags string
	InstallDir string
}

// ParseAppManifest le appmanifest_<appid>.acf.
func ParseAppManifest(r io.Reader) (AppManifest, error) {
	n, err := ParseVDF(r)
	if err != nil {
		return AppManifest{}, err
	}
	s := n.Get("AppState")
	if s == nil {
		return AppManifest{}, fmt.Errorf("%w: AppState ausente", errVDF)
	}
	return AppManifest{AppID: s.String("appid"), BuildID: s.String("buildid"), StateFlags: s.String("StateFlags"), InstallDir: s.String("installdir")}, nil
}

// WorkshopItem e uma entrada de WorkshopItemsInstalled no appworkshop_221100.acf.
type WorkshopItem struct {
	ID          string
	Size        string
	TimeUpdated string // segundos; vira a versao no deposito (spec §4.3)
	Manifest    string
}

// ParseAppWorkshop le appworkshop_221100.acf.
func ParseAppWorkshop(r io.Reader) (map[string]WorkshopItem, error) {
	n, err := ParseVDF(r)
	if err != nil {
		return nil, err
	}
	inst := n.Get("AppWorkshop", "WorkshopItemsInstalled")
	out := map[string]WorkshopItem{}
	if inst == nil {
		return out, nil
	}
	for _, id := range inst.Order {
		c := inst.Get(id)
		out[id] = WorkshopItem{ID: id, Size: c.String("size"), TimeUpdated: c.String("timeupdated"), Manifest: c.String("manifest")}
	}
	return out, nil
}

// BuildIDFromAppInfo extrai o buildid de um branch da saida de "+app_info_print <app_id>".
// A saida mistura linhas de log com o bloco VDF que comeca em "<app_id>".
func BuildIDFromAppInfo(output, appID, branch string) (string, error) {
	start := strings.Index(output, `"`+appID+`"`)
	if start < 0 {
		return "", fmt.Errorf("%w: bloco do app %s ausente na saida", errVDF, appID)
	}
	n, err := ParseVDF(strings.NewReader(balanced(output[start:])))
	if err != nil {
		return "", err
	}
	b := n.String(appID, "depots", "branches", branch, "buildid")
	if b == "" {
		return "", fmt.Errorf("%w: buildid do branch %s ausente", errVDF, branch)
	}
	return b, nil
}

// balanced corta s logo apos o fechamento do primeiro bloco { }.
func balanced(s string) string {
	depth, inQuote := 0, false
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '"' && (i == 0 || s[i-1] != '\\'):
			inQuote = !inQuote
		case inQuote:
		case c == '{':
			depth++
		case c == '}':
			depth--
			if depth == 0 {
				return s[:i+1]
			}
		}
	}
	return s
}
