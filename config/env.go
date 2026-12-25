package config

import (
	"fmt"
	"strings"
)

// Parse parses .env content. lookup resolves ${VAR} references (it may be nil).
//
// Supported syntax:
//
//	KEY=value            # inline comment (unquoted values only)
//	export KEY=value
//	KEY="multi\nline ${OTHER}"   escapes and expansion
//	KEY='literal ${NOT_EXPANDED}'
func Parse(src string, lookup func(string) string) (map[string]string, error) {
	out := map[string]string{}
	get := func(k string) string {
		if v, ok := out[k]; ok {
			return v
		}
		if lookup != nil {
			return lookup(k)
		}
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(strings.TrimPrefix(src, "\ufeff"), "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			return nil, fmt.Errorf("line %d: expected KEY=VALUE", i+1)
		}
		key := strings.TrimSpace(line[:eq])
		raw := strings.TrimSpace(line[eq+1:])
		var value string
		switch {
		case strings.HasPrefix(raw, `"`):
			body := raw[1:]
			// Multi-line double quoted value.
			for !hasClosingQuote(body, '"') && i+1 < len(lines) {
				i++
				body += "\n" + lines[i]
			}
			end := closingQuote(body, '"')
			if end < 0 {
				return nil, fmt.Errorf("line %d: unterminated quote", i+1)
			}
			value = expand(unescape(body[:end]), get)
		case strings.HasPrefix(raw, "'"):
			end := strings.IndexByte(raw[1:], '\'')
			if end < 0 {
				return nil, fmt.Errorf("line %d: unterminated quote", i+1)
			}
			value = raw[1 : end+1]
		case strings.HasPrefix(raw, "#"): // KEY=   # comment
		default:
			if idx := strings.Index(raw, " #"); idx >= 0 {
				raw = strings.TrimSpace(raw[:idx])
			}
			value = expand(raw, get)
		}
		out[key] = value
	}
	return out, nil
}

func closingQuote(s string, q byte) int {
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' {
			i++
			continue
		}
		if s[i] == q {
			return i
		}
	}
	return -1
}

func hasClosingQuote(s string, q byte) bool { return closingQuote(s, q) >= 0 }

func unescape(s string) string {
	r := strings.NewReplacer(`\n`, "\n", `\r`, "\r", `\t`, "\t", `\"`, `"`, `\\`, `\`)
	return r.Replace(s)
}

func expand(s string, get func(string) string) string {
	if !strings.Contains(s, "$") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '$' && i+1 < len(s) && s[i+1] == '{' {
			end := strings.IndexByte(s[i+2:], '}')
			if end >= 0 {
				name := s[i+2 : i+2+end]
				def := ""
				if p := strings.Index(name, ":-"); p >= 0 {
					name, def = name[:p], name[p+2:]
				}
				v := get(name)
				if v == "" {
					v = def
				}
				b.WriteString(v)
				i += end + 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
