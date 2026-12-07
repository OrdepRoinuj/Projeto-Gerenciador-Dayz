package provision

import (
	"strconv"
	"strings"
)

// cfgValue e um valor escalar de uma chave do serverDZ.cfg.
type cfgValue struct {
	Str   string
	IsStr bool
}

// parsedServerCfg e o resultado tolerante da leitura de um serverDZ.cfg do Omega Manager.
// So guarda chaves de nivel superior com valor escalar; arrays e classes (exceto o template da
// missao) sao ignorados e contados em Skipped.
type parsedServerCfg struct {
	Keys     map[string]cfgValue // chave em minusculas -> valor
	Order    []string            // chaves originais, na ordem do arquivo
	Template string              // class Missions { class <x> { template = "..." } }
	Skipped  int                 // arrays/blocos nao escalares ignorados
}

func (c parsedServerCfg) get(key string) (cfgValue, bool) {
	v, ok := c.Keys[strings.ToLower(key)]
	return v, ok
}

// parseServerCfg le o formato do DayZ (`chave = valor;`, `class X { ... };`) sem nunca falhar:
// o que nao entender e ignorado. Nao interpreta senhas: devolve-as como qualquer chave e o
// chamador decide o que fazer com elas.
func parseServerCfg(src string) parsedServerCfg {
	out := parsedServerCfg{Keys: map[string]cfgValue{}}
	b := []byte(src)
	i := 0
	n := len(b)
	var path []string

	skipSpace := func() {
		for i < n {
			switch {
			case b[i] == ' ' || b[i] == '\t' || b[i] == '\r' || b[i] == '\n' || b[i] == 0xEF || b[i] == 0xBB || b[i] == 0xBF:
				i++
			case b[i] == '/' && i+1 < n && b[i+1] == '/':
				for i < n && b[i] != '\n' {
					i++
				}
			case b[i] == '/' && i+1 < n && b[i+1] == '*':
				i += 2
				for i+1 < n && (b[i] != '*' || b[i+1] != '/') {
					i++
				}
				i += 2
			default:
				return
			}
		}
	}
	isIdent := func(c byte) bool {
		return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
	}
	readIdent := func() string {
		s := i
		for i < n && isIdent(b[i]) {
			i++
		}
		return string(b[s:i])
	}
	readString := func() string { // b[i] == '"'
		i++
		var sb strings.Builder
		for i < n {
			if b[i] == '"' {
				if i+1 < n && b[i+1] == '"' {
					sb.WriteByte('"')
					i += 2
					continue
				}
				i++
				break
			}
			sb.WriteByte(b[i])
			i++
		}
		return sb.String()
	}
	skipToSemicolon := func() { // pula um valor nao escalar (balanceando chaves)
		depth := 0
		for i < n {
			switch b[i] {
			case '"':
				_ = readString()
				continue
			case '{':
				depth++
			case '}':
				if depth == 0 {
					return
				}
				depth--
			case ';':
				if depth == 0 {
					i++
					return
				}
			}
			i++
		}
	}

	for guard := 0; i < n && guard < 1_000_000; guard++ {
		skipSpace()
		if i >= n {
			break
		}
		switch {
		case b[i] == '}':
			i++
			if len(path) > 0 {
				path = path[:len(path)-1]
			}
			skipSpace()
			if i < n && b[i] == ';' {
				i++
			}
			continue
		case b[i] == ';':
			i++
			continue
		case !isIdent(b[i]):
			i++ // lixo: segue em frente
			continue
		}
		ident := readIdent()
		skipSpace()
		if strings.EqualFold(ident, "class") {
			skipSpace()
			name := readIdent()
			skipSpace()
			if i < n && b[i] == ':' { // heranca
				i++
				skipSpace()
				_ = readIdent()
				skipSpace()
			}
			if i < n && b[i] == '{' {
				i++
				path = append(path, name)
			} else {
				skipToSemicolon()
			}
			continue
		}
		isArray := false
		if i+1 < n && b[i] == '[' && b[i+1] == ']' {
			isArray = true
			i += 2
			skipSpace()
		}
		if i >= n || b[i] != '=' {
			skipToSemicolon()
			continue
		}
		i++
		skipSpace()
		var val cfgValue
		scalar := false
		switch {
		case i < n && b[i] == '"':
			val = cfgValue{Str: readString(), IsStr: true}
			scalar = true
		case i < n && b[i] == '{':
			// array: nao escalar
		default:
			s := i
			for i < n && b[i] != ';' && b[i] != '\n' && b[i] != '}' {
				i++
			}
			val = cfgValue{Str: strings.TrimSpace(string(b[s:i]))}
			scalar = true
		}
		if !scalar || isArray {
			skipToSemicolon()
			out.Skipped++
			continue
		}
		skipSpace()
		if i < n && b[i] == ';' {
			i++
		}
		switch {
		case len(path) == 0:
			lk := strings.ToLower(ident)
			if _, dup := out.Keys[lk]; !dup {
				out.Order = append(out.Order, ident)
			}
			out.Keys[lk] = val
		case len(path) >= 2 && strings.EqualFold(path[0], "Missions") && strings.EqualFold(ident, "template") && val.IsStr:
			if out.Template == "" {
				out.Template = val.Str
			}
		}
	}
	return out
}

func (c parsedServerCfg) int(key string, def int) int {
	v, ok := c.get(key)
	if !ok {
		return def
	}
	n, err := strconv.Atoi(strings.TrimSpace(v.Str))
	if err != nil {
		return def
	}
	return n
}

func (c parsedServerCfg) float(key string, def float64) float64 {
	v, ok := c.get(key)
	if !ok {
		return def
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(v.Str), 64)
	if err != nil {
		return def
	}
	return f
}
