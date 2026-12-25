package migrate

import "strings"

// SplitStatements splits SQL on ";" outside quotes, comments and
// BEGIN…END blocks (triggers) and $$ … $$ bodies (Postgres functions). Empty statements and comment-only chunks are dropped.
func SplitStatements(src string) []string {
	var out []string
	var b strings.Builder
	depth := 0
	flush := func() {
		s := strings.TrimSpace(b.String())
		b.Reset()
		if s != "" && !onlyComments(s) {
			out = append(out, s)
		}
	}
	n := len(src)
	for i := 0; i < n; i++ {
		c := src[i]
		switch {
		case c == '-' && i+1 < n && src[i+1] == '-':
			end := strings.IndexByte(src[i:], '\n')
			if end < 0 {
				end = n - i
			}
			b.WriteString(src[i : i+end])
			i += end - 1
			continue
		case c == '/' && i+1 < n && src[i+1] == '*':
			end := strings.Index(src[i+2:], "*/")
			if end < 0 {
				b.WriteString(src[i:])
				i = n
				continue
			}
			b.WriteString(src[i : i+end+4])
			i += end + 3
			continue
		case c == '\'' || c == '"' || c == '`':
			j := i + 1
			for j < n {
				if src[j] == c {
					if j+1 < n && src[j+1] == c { // escaped quote
						j += 2
						continue
					}
					break
				}
				j++
			}
			if j >= n {
				j = n - 1
			}
			b.WriteString(src[i : j+1])
			i = j
			continue
		case c == '$' && dollarTag(src[i:]) != "":
			tag := dollarTag(src[i:])
			end := strings.Index(src[i+len(tag):], tag)
			if end < 0 {
				end = n - i - 2*len(tag)
			}
			b.WriteString(src[i : i+end+2*len(tag)])
			i += end + 2*len(tag) - 1
			continue
		case isWordStart(src, i):
			word := readWord(src, i)
			up := strings.ToUpper(word)
			switch up {
			case "BEGIN":
				// "BEGIN TRANSACTION" alone is not a block; triggers use BEGIN … END.
				rest := strings.ToUpper(strings.TrimSpace(src[i+len(word):]))
				if !strings.HasPrefix(rest, "TRANSACTION") && !strings.HasPrefix(rest, ";") {
					depth++
				}
			case "CASE":
				depth++
			case "END":
				if depth > 0 {
					depth--
				}
			}
			b.WriteString(word)
			i += len(word) - 1
			continue
		case c == ';' && depth == 0:
			b.WriteByte(';')
			flush()
			continue
		}
		b.WriteByte(c)
	}
	flush()
	return out
}

func isWordStart(s string, i int) bool {
	if !isLetter(s[i]) {
		return false
	}
	return i == 0 || !(isLetter(s[i-1]) || (s[i-1] >= '0' && s[i-1] <= '9'))
}

func isLetter(c byte) bool { return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }

func readWord(s string, i int) string {
	j := i
	for j < len(s) && (isLetter(s[j]) || (s[j] >= '0' && s[j] <= '9')) {
		j++
	}
	return s[i:j]
}

func onlyComments(s string) bool {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "--") && line != ";" {
			return false
		}
	}
	return true
}

// dollarTag returns the Postgres quote at the start of s: $$ or $name$.
func dollarTag(s string) string {
	for i := 1; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '$':
			return s[:i+1]
		case c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || i > 1 && c >= '0' && c <= '9':
		default:
			return ""
		}
	}
	return ""
}
