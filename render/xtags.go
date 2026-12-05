package render

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var (
	xSlotCommentRe = regexp.MustCompile(`(?s)\{\{-?\s*/\*.*?\*/\s*-?\}\}`)
	goIdentRe      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

type xAttr struct {
	name  string
	raw   string // Go template expression/literal
	lit   string // raw unquoted string when !isRaw
	isRaw bool   // true for :attr, bare bool, {{ expr }}, or unquoted int/bool
}

type xNamedSlot struct {
	name string
	def  string
}

type xFrame struct {
	tag        string
	target     string
	attrs      []xAttr
	startLine  int
	startPos   int
	body       strings.Builder
	namedSlots []xNamedSlot
	slotName   string
	isMapElse  bool
	hasElse    bool
}

// compileXTags rewrites <x-*> component tags in src into html/template calls
// before parsing.
//
// Limitation: slot bodies are compiled into helper {{ define }} templates and
// invoked with the caller's dot (.). Outer $var variables are not in scope
// inside a slot; pass them as :attr on the component tag instead.
// (<x-map> and <x-for> stay inline, so $var works inside their body.)
func compileXTags(src, file string, known func(string) bool) (string, error) {
	if !strings.Contains(src, "<x-") && !strings.Contains(src, "</x-") {
		return src, nil
	}

	h := sha1.Sum([]byte(file))
	fileHash := hex.EncodeToString(h[:])[:8]
	slotSeq := 0
	nextSlot := func() string {
		slotSeq++
		return fmt.Sprintf("__bbslot_%s_%d", fileHash, slotSeq)
	}

	stack := []*xFrame{{tag: "__root"}}
	var defs []string
	curBody := func() *strings.Builder { return &stack[len(stack)-1].body }

	i := 0
	n := len(src)
	for i < n {
		// Copy Go template actions {{ ... }} and comments {{/* ... */}} verbatim.
		if i+1 < n && src[i] == '{' && src[i+1] == '{' {
			end := scanGoAction(src, i)
			curBody().WriteString(src[i:end])
			i = end
			continue
		}

		// Closing </x-NAME>
		if i+4 < n && src[i] == '<' && src[i+1] == '/' && src[i+2] == 'x' && src[i+3] == '-' {
			if name, closeEnd, ok := parseClosingXTag(src, i); ok {
				line := lineAt(src, i)
				if len(stack) <= 1 {
					return "", fmt.Errorf("%s:%d: unexpected closing tag </x-%s>", file, line, name)
				}
				top := stack[len(stack)-1]
				if top.tag != name {
					return "", fmt.Errorf("%s:%d: mismatched closing tag </x-%s>, expected </x-%s> (opened at line %d)", file, line, name, top.tag, top.startLine)
				}
				stack = stack[:len(stack)-1]
				parent := stack[len(stack)-1]

				switch {
				case top.tag == "map" || top.tag == "for":
					parent.body.WriteString(top.body.String())
					parent.body.WriteString("{{ end }}")
					parent.body.WriteString(newlineFiller(src[i:closeEnd]))

				case top.isMapElse:
					parent.body.WriteString(top.body.String())
					parent.body.WriteString(newlineFiller(src[i:closeEnd]))

				case top.tag == "slot":
					defName := nextSlot()
					defs = append(defs, fmt.Sprintf(`{{ define %q }}%s{{ end }}`, defName, top.body.String()))
					parent.namedSlots = append(parent.namedSlots, xNamedSlot{name: top.slotName, def: defName})
					parent.body.WriteString(newlineFiller(src[top.startPos:closeEnd]))

				case top.tag == "datatable":
					if hasNonBlankBody(top.body.String()) {
						return "", fmt.Errorf("%s:%d: <x-datatable> does not accept body content", file, top.startLine)
					}
					call, err := emitDatatable(top.attrs, file, top.startLine)
					if err != nil {
						return "", err
					}
					parent.body.WriteString(call)
					parent.body.WriteString(newlineFiller(src[top.startPos:closeEnd]))

				case top.tag == "carousel":
					if hasNonBlankBody(top.body.String()) {
						return "", fmt.Errorf("%s:%d: <x-carousel> does not accept body content", file, top.startLine)
					}
					call, err := emitCarousel(top.attrs, file, top.startLine)
					if err != nil {
						return "", err
					}
					parent.body.WriteString(call)
					parent.body.WriteString(newlineFiller(src[top.startPos:closeEnd]))

				default:
					var defaultSlot string
					if hasNonBlankBody(top.body.String()) {
						defaultSlot = nextSlot()
						defs = append(defs, fmt.Sprintf(`{{ define %q }}%s{{ end }}`, defaultSlot, top.body.String()))
					}
					parent.body.WriteString(emitComponentCall(top.target, top.attrs, defaultSlot, top.namedSlots))
					parent.body.WriteString(newlineFiller(src[top.startPos:closeEnd]))
				}

				i = closeEnd
				continue
			}
		}

		// Opening <x-NAME ...>
		if i+3 < n && src[i] == '<' && src[i+1] == 'x' && src[i+2] == '-' {
			if name, attrs, tagEnd, selfClosing, ok, err := parseOpeningXTag(src, i, file); err != nil {
				return "", err
			} else if ok {
				line := lineAt(src, i)

				// <x-map> / <x-for>
				if name == "map" || name == "for" {
					if selfClosing {
						return "", fmt.Errorf("%s:%d: <x-%s> cannot be self-closing", file, line, name)
					}
					hdr, err := emitMapStart(attrs, name, file, line)
					if err != nil {
						return "", err
					}
					curBody().WriteString(hdr)
					curBody().WriteString(newlineFiller(src[i:tagEnd]))
					stack = append(stack, &xFrame{tag: name, startLine: line, startPos: i})
					i = tagEnd
					continue
				}

				// <x-empty> as {{ else }} inside <x-map> / <x-for>
				parent := stack[len(stack)-1]
				if name == "empty" && !selfClosing && len(attrs) == 0 && (parent.tag == "map" || parent.tag == "for") {
					if parent.hasElse {
						return "", fmt.Errorf("%s:%d: duplicate <x-empty> inside <x-%s>", file, line, parent.tag)
					}
					parent.hasElse = true
					parent.body.WriteString("{{ else }}")
					parent.body.WriteString(newlineFiller(src[i:tagEnd]))
					stack = append(stack, &xFrame{tag: "empty", startLine: line, startPos: i, isMapElse: true})
					i = tagEnd
					continue
				}

				// <x-slot name="...">
				if name == "slot" {
					if len(stack) <= 1 || parent.tag == "map" || parent.tag == "for" || parent.isMapElse || parent.tag == "slot" {
						return "", fmt.Errorf("%s:%d: <x-slot> must be a direct child of a component tag", file, line)
					}
					slotName := ""
					for _, a := range attrs {
						if a.name == "name" && !a.isRaw {
							slotName = a.lit
						}
					}
					if slotName == "" {
						return "", fmt.Errorf("%s:%d: <x-slot> requires a name=\"...\" attribute", file, line)
					}
					if selfClosing {
						curBody().WriteString(newlineFiller(src[i:tagEnd]))
						i = tagEnd
						continue
					}
					stack = append(stack, &xFrame{tag: "slot", slotName: slotName, startLine: line, startPos: i})
					i = tagEnd
					continue
				}

				// Built-in <x-datatable> and <x-carousel>
				if name == "datatable" {
					if selfClosing {
						call, err := emitDatatable(attrs, file, line)
						if err != nil {
							return "", err
						}
						curBody().WriteString(call)
						curBody().WriteString(newlineFiller(src[i:tagEnd]))
						i = tagEnd
						continue
					}
					stack = append(stack, &xFrame{tag: name, attrs: attrs, startLine: line, startPos: i})
					i = tagEnd
					continue
				}
				if name == "carousel" {
					if selfClosing {
						call, err := emitCarousel(attrs, file, line)
						if err != nil {
							return "", err
						}
						curBody().WriteString(call)
						curBody().WriteString(newlineFiller(src[i:tagEnd]))
						i = tagEnd
						continue
					}
					stack = append(stack, &xFrame{tag: name, attrs: attrs, startLine: line, startPos: i})
					i = tagEnd
					continue
				}

				// Component template lookup
				target, ok := resolveXTagTarget(name, known)
				if !ok {
					return "", fmt.Errorf("%s:%d: unknown component <x-%s>", file, line, name)
				}
				if selfClosing {
					curBody().WriteString(emitComponentCall(target, attrs, "", nil))
					curBody().WriteString(newlineFiller(src[i:tagEnd]))
					i = tagEnd
					continue
				}
				stack = append(stack, &xFrame{tag: name, target: target, attrs: attrs, startLine: line, startPos: i})
				i = tagEnd
				continue
			}
		}

		curBody().WriteByte(src[i])
		i++
	}

	if len(stack) > 1 {
		top := stack[len(stack)-1]
		return "", fmt.Errorf("%s:%d: unclosed tag <x-%s>", file, top.startLine, top.tag)
	}

	out := stack[0].body.String()
	if len(defs) > 0 {
		out += "\n" + strings.Join(defs, "\n")
	}
	return out, nil
}

func resolveXTagTarget(name string, known func(string) bool) (string, bool) {
	if known == nil {
		return "", false
	}
	if rest, ok := strings.CutPrefix(name, "components."); ok {
		t := "components/" + strings.ReplaceAll(rest, ".", "/")
		return t, known(t)
	}
	if rest, ok := strings.CutPrefix(name, "component."); ok {
		t := "components/" + strings.ReplaceAll(rest, ".", "/")
		return t, known(t)
	}
	slash := strings.ReplaceAll(name, ".", "/")
	if known("ui/" + slash) {
		return "ui/" + slash, true
	}
	if known("components/" + slash) {
		return "components/" + slash, true
	}
	return "", false
}

func emitComponentCall(target string, attrs []xAttr, defaultSlot string, named []xNamedSlot) string {
	var args []string
	hasRoot := false
	hasSlotAttr := false
	for _, a := range attrs {
		if a.name == "root" {
			hasRoot = true
		}
		if a.name == "slot" {
			hasSlotAttr = true
		}
		args = append(args, strconv.Quote(a.name), a.raw)
	}
	if !hasRoot {
		args = append(args, `"root"`, "$")
	}
	if defaultSlot != "" && !hasSlotAttr {
		args = append(args, `"slot"`, fmt.Sprintf(`(xrender %q .)`, defaultSlot))
	}
	for _, ns := range named {
		args = append(args, strconv.Quote(ns.name), fmt.Sprintf(`(xrender %q .)`, ns.def))
	}
	return fmt.Sprintf(`{{ xrender %q (dict %s) }}`, target, strings.Join(args, " "))
}

func emitMapStart(attrs []xAttr, tag, file string, line int) (string, error) {
	var itemsExpr string
	asName := "item"
	idxName := ""
	for _, a := range attrs {
		switch a.name {
		case "items":
			if !a.isRaw {
				return "", fmt.Errorf("%s:%d: <x-%s> items must be an expression, use :items=\"...\"", file, line, tag)
			}
			itemsExpr = a.raw
		case "as":
			if a.isRaw || !goIdentRe.MatchString(a.lit) {
				return "", fmt.Errorf("%s:%d: <x-%s> invalid as=%q identifier", file, line, tag, a.lit)
			}
			asName = a.lit
		case "index":
			if a.isRaw || !goIdentRe.MatchString(a.lit) {
				return "", fmt.Errorf("%s:%d: <x-%s> invalid index=%q identifier", file, line, tag, a.lit)
			}
			idxName = a.lit
		}
	}
	if itemsExpr == "" {
		return "", fmt.Errorf("%s:%d: <x-%s> requires :items=\"...\"", file, line, tag)
	}
	if idxName != "" {
		return fmt.Sprintf("{{ range $%s, $%s := %s }}", idxName, asName, itemsExpr), nil
	}
	return fmt.Sprintf("{{ range $%s := %s }}", asName, itemsExpr), nil
}

func emitDatatable(attrs []xAttr, file string, line int) (string, error) {
	dataExpr := "nil"
	colsExpr := `""`
	var opts []string
	for _, a := range attrs {
		switch a.name {
		case "rows", "data":
			dataExpr = a.raw
		case "columns":
			colsExpr = a.raw
		default:
			opts = append(opts, strconv.Quote(a.name), a.raw)
		}
	}
	if len(opts) > 0 {
		return fmt.Sprintf("{{ datatable %s %s (dict %s) }}", dataExpr, colsExpr, strings.Join(opts, " ")), nil
	}
	return fmt.Sprintf("{{ datatable %s %s }}", dataExpr, colsExpr), nil
}

func emitCarousel(attrs []xAttr, file string, line int) (string, error) {
	slidesExpr := "nil"
	var opts []string
	for _, a := range attrs {
		if a.name == "slides" {
			slidesExpr = a.raw
			continue
		}
		opts = append(opts, strconv.Quote(a.name), a.raw)
	}
	if len(opts) > 0 {
		return fmt.Sprintf("{{ carousel %s (dict %s) }}", slidesExpr, strings.Join(opts, " ")), nil
	}
	return fmt.Sprintf("{{ carousel %s }}", slidesExpr), nil
}

func scanGoAction(src string, start int) int {
	i := start + 2
	n := len(src)
	// Skip optional '-' trim marker and whitespace to check for comment.
	j := i
	if j < n && src[j] == '-' {
		j++
	}
	for j < n && isSpace(src[j]) {
		j++
	}
	if j+1 < n && src[j] == '/' && src[j+1] == '*' {
		k := strings.Index(src[j+2:], "*/")
		if k < 0 {
			return n
		}
		end := j + 2 + k + 2
		for end < n && isSpace(src[end]) {
			end++
		}
		if end < n && src[end] == '-' {
			end++
		}
		if end+1 < n && src[end] == '}' && src[end+1] == '}' {
			return end + 2
		}
		return end
	}

	var quote byte
	for i < n {
		c := src[i]
		if quote != 0 {
			if quote != '`' && c == '\\' {
				i += 2
				continue
			}
			if c == quote {
				quote = 0
			}
			i++
			continue
		}
		if c == '"' || c == '\'' || c == '`' {
			quote = c
			i++
			continue
		}
		if c == '}' && i+1 < n && src[i+1] == '}' {
			return i + 2
		}
		i++
	}
	return n
}

func parseClosingXTag(src string, start int) (name string, end int, ok bool) {
	i := start + 4 // after "</x-"
	nameStart := i
	if i >= len(src) || !isTagStartChar(src[i]) {
		return "", 0, false
	}
	i++
	for i < len(src) && isTagNameChar(src[i]) {
		i++
	}
	name = src[nameStart:i]
	for i < len(src) && isSpace(src[i]) {
		i++
	}
	if i < len(src) && src[i] == '>' {
		return name, i + 1, true
	}
	return "", 0, false
}

func parseOpeningXTag(src string, start int, file string) (name string, attrs []xAttr, end int, selfClosing bool, ok bool, err error) {
	i := start + 3 // after "<x-"
	if i >= len(src) || !isTagStartChar(src[i]) {
		return "", nil, 0, false, false, nil
	}
	nameStart := i
	i++
	for i < len(src) && isTagNameChar(src[i]) {
		i++
	}
	name = src[nameStart:i]
	if i >= len(src) || (!isSpace(src[i]) && src[i] != '/' && src[i] != '>') {
		return "", nil, 0, false, false, nil
	}

	line := lineAt(src, start)
	for i < len(src) {
		for i < len(src) && isSpace(src[i]) {
			i++
		}
		if i >= len(src) {
			return "", nil, 0, false, false, fmt.Errorf("%s:%d: unclosed <x-%s> tag", file, line, name)
		}
		if src[i] == '>' {
			return name, attrs, i + 1, false, true, nil
		}
		if src[i] == '/' && i+1 < len(src) && src[i+1] == '>' {
			return name, attrs, i + 2, true, true, nil
		}

		// Read attribute name
		aStart := i
		for i < len(src) && !isSpace(src[i]) && src[i] != '=' && src[i] != '>' && !(src[i] == '/' && i+1 < len(src) && src[i+1] == '>') {
			i++
		}
		rawAttr := src[aStart:i]
		if rawAttr == "" {
			return "", nil, 0, false, false, fmt.Errorf("%s:%d: unexpected character %q in <x-%s>", file, line, src[i], name)
		}

		bound := strings.HasPrefix(rawAttr, ":")
		attrName := strings.TrimPrefix(rawAttr, ":")

		for i < len(src) && isSpace(src[i]) {
			i++
		}
		if i >= len(src) || src[i] != '=' {
			// Bare boolean attribute
			attrs = append(attrs, xAttr{name: attrName, raw: "true", isRaw: true})
			continue
		}
		i++ // skip '='
		for i < len(src) && isSpace(src[i]) {
			i++
		}
		if i >= len(src) {
			return "", nil, 0, false, false, fmt.Errorf("%s:%d: expected value for attribute %q in <x-%s>", file, line, rawAttr, name)
		}

		var val string
		var quoted bool
		if src[i] == '"' || src[i] == '\'' {
			q := src[i]
			i++
			vStart := i
			for i < len(src) && src[i] != q {
				i++
			}
			if i >= len(src) {
				return "", nil, 0, false, false, fmt.Errorf("%s:%d: unterminated attribute %q in <x-%s>", file, line, rawAttr, name)
			}
			val = src[vStart:i]
			i++ // skip closing quote
			quoted = true
		} else {
			vStart := i
			for i < len(src) && !isSpace(src[i]) && src[i] != '>' && !(src[i] == '/' && i+1 < len(src) && src[i+1] == '>') {
				i++
			}
			val = src[vStart:i]
		}

		if bound {
			expr := strings.TrimSpace(val)
			if expr == "" {
				return "", nil, 0, false, false, fmt.Errorf("%s:%d: empty expression for :%s in <x-%s>", file, line, attrName, name)
			}
			attrs = append(attrs, xAttr{name: attrName, raw: "(" + expr + ")", isRaw: true})
			continue
		}

		if strings.Contains(val, "{{") {
			if expr, single := extractSingleAction(val); single {
				attrs = append(attrs, xAttr{name: attrName, raw: "(" + expr + ")", isRaw: true})
				continue
			}
			attr, err := compileInterpolatedAttr(val, file, line, attrName, name)
			if err != nil {
				return "", nil, 0, false, false, err
			}
			attrs = append(attrs, attr)
			continue
		}

		if !quoted && (val == "true" || val == "false" || isIntLiteral(val)) {
			attrs = append(attrs, xAttr{name: attrName, raw: val, isRaw: true})
			continue
		}

		attrs = append(attrs, xAttr{name: attrName, raw: strconv.Quote(val), lit: val, isRaw: false})
	}
	return "", nil, 0, false, false, fmt.Errorf("%s:%d: unclosed <x-%s> tag", file, line, name)
}

func extractSingleAction(val string) (string, bool) {
	t := strings.TrimSpace(val)
	if !strings.HasPrefix(t, "{{") || !strings.HasSuffix(t, "}}") {
		return "", false
	}
	end := scanGoAction(t, 0)
	if end != len(t) {
		return "", false
	}
	inner := strings.TrimSuffix(strings.TrimPrefix(t, "{{"), "}}")
	inner = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(inner, "-"), "-"))
	if inner == "" || strings.HasPrefix(inner, "/*") {
		return "", false
	}
	return inner, true
}

func compileInterpolatedAttr(val, file string, line int, attrName, tagName string) (xAttr, error) {
	var fmtBuf strings.Builder
	var litBuf strings.Builder
	var args []string

	i := 0
	n := len(val)
	for i < n {
		idx := strings.Index(val[i:], "{{")
		if idx < 0 {
			chunk := val[i:]
			litBuf.WriteString(chunk)
			fmtBuf.WriteString(strings.ReplaceAll(chunk, "%", "%%"))
			break
		}
		if idx > 0 {
			chunk := val[i : i+idx]
			litBuf.WriteString(chunk)
			fmtBuf.WriteString(strings.ReplaceAll(chunk, "%", "%%"))
		}
		start := i + idx
		end := scanGoAction(val, start)
		chunk := val[start:end]
		if !strings.HasSuffix(chunk, "}}") {
			return xAttr{}, fmt.Errorf("%s:%d: unterminated {{ in attribute %q of <x-%s>", file, line, attrName, tagName)
		}
		inner := strings.TrimSuffix(strings.TrimPrefix(chunk, "{{"), "}}")
		inner = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(inner, "-"), "-"))
		if strings.HasPrefix(inner, "/*") {
			i = end
			continue
		}
		if inner == "" {
			return xAttr{}, fmt.Errorf("%s:%d: empty {{}} in attribute %q of <x-%s>", file, line, attrName, tagName)
		}
		fmtBuf.WriteString("%v")
		args = append(args, "("+inner+")")
		i = end
	}

	if len(args) == 0 {
		lit := litBuf.String()
		return xAttr{name: attrName, raw: strconv.Quote(lit), lit: lit, isRaw: false}, nil
	}
	return xAttr{
		name:  attrName,
		raw:   fmt.Sprintf("(printf %s %s)", strconv.Quote(fmtBuf.String()), strings.Join(args, " ")),
		isRaw: true,
	}, nil
}

func isIntLiteral(s string) bool {
	if s == "" {
		return false
	}
	_, err := strconv.ParseInt(s, 10, 64)
	return err == nil
}

func isTagStartChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
}

func isTagNameChar(c byte) bool {
	return isTagStartChar(c) || c == '.' || c == '_' || c == '-'
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n'
}

func lineAt(s string, pos int) int {
	return 1 + strings.Count(s[:pos], "\n")
}

func newlineFiller(s string) string {
	n := strings.Count(s, "\n")
	if n == 0 {
		return ""
	}
	return "{{/*" + strings.Repeat("\n", n) + "*/}}"
}

func hasNonBlankBody(s string) bool {
	stripped := xSlotCommentRe.ReplaceAllString(s, "")
	return strings.TrimSpace(stripped) != ""
}
