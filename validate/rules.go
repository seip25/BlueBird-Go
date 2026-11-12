package validate

import (
	"net"
	"net/mail"
	"net/url"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

var builtin map[string]RuleFunc

func init() {
	builtin = map[string]RuleFunc{
		"min": func(v reflect.Value, p string, _ reflect.Value) bool {
			return compareSize(v, p, func(a, b float64) bool { return a >= b })
		},
		"max": func(v reflect.Value, p string, _ reflect.Value) bool {
			return compareSize(v, p, func(a, b float64) bool { return a <= b })
		},
		"len": func(v reflect.Value, p string, _ reflect.Value) bool {
			return compareSize(v, p, func(a, b float64) bool { return a == b })
		},
		"gt": func(v reflect.Value, p string, _ reflect.Value) bool {
			return compareNum(v, p, func(a, b float64) bool { return a > b })
		},
		"gte": func(v reflect.Value, p string, _ reflect.Value) bool {
			return compareNum(v, p, func(a, b float64) bool { return a >= b })
		},
		"lt": func(v reflect.Value, p string, _ reflect.Value) bool {
			return compareNum(v, p, func(a, b float64) bool { return a < b })
		},
		"lte": func(v reflect.Value, p string, _ reflect.Value) bool {
			return compareNum(v, p, func(a, b float64) bool { return a <= b })
		},
		"email":   strRule(isEmail),
		"url":     strRule(isURL),
		"number":  strOrNum(func(s string) bool { _, err := strconv.ParseFloat(s, 64); return err == nil }),
		"numeric": strOrNum(func(s string) bool { _, err := strconv.ParseFloat(s, 64); return err == nil }),
		"integer": strOrNum(func(s string) bool { _, err := strconv.ParseInt(s, 10, 64); return err == nil }),
		"alpha":   strRule(func(s string) bool { return all(s, unicode.IsLetter) }),
		"alphanumeric": strRule(func(s string) bool {
			return all(s, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) })
		}),
		"alpha_dash": strRule(func(s string) bool {
			return all(s, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' })
		}),
		"alpha_space": strRule(func(s string) bool {
			return all(s, func(r rune) bool { return unicode.IsLetter(r) || r == ' ' })
		}),
		"boolean": func(v reflect.Value, _ string, _ reflect.Value) bool {
			if v.Kind() == reflect.Bool {
				return true
			}
			switch strings.ToLower(asString(v)) {
			case "1", "0", "true", "false", "on", "off", "yes", "no":
				return true
			}
			return false
		},
		"date": func(v reflect.Value, _ string, _ reflect.Value) bool {
			if _, ok := v.Interface().(time.Time); ok {
				return true
			}
			_, err := time.Parse("2006-01-02", asString(v))
			return err == nil
		},
		"datetime": func(v reflect.Value, _ string, _ reflect.Value) bool {
			if _, ok := v.Interface().(time.Time); ok {
				return true
			}
			s := asString(v)
			for _, layout := range []string{time.RFC3339, "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
				if _, err := time.Parse(layout, s); err == nil {
					return true
				}
			}
			return false
		},
		"uuid": strRule(func(s string) bool { return uuidRe.MatchString(s) }),
		"ip":   strRule(func(s string) bool { return net.ParseIP(s) != nil }),
		"in": func(v reflect.Value, p string, _ reflect.Value) bool {
			return inList(v, p)
		},
		"not_in": func(v reflect.Value, p string, _ reflect.Value) bool {
			return !inList(v, p)
		},
		"equals": func(v reflect.Value, p string, _ reflect.Value) bool { return asString(v) == p },
		"match": func(v reflect.Value, p string, parent reflect.Value) bool {
			other := findField(parent, p)
			return other.IsValid() && asString(deref(other)) == asString(v)
		},
		"password": func(v reflect.Value, p string, _ reflect.Value) bool {
			s := asString(v)
			min := 8
			if n, err := strconv.Atoi(p); err == nil && n > 0 {
				min = n
			}
			var upper, lower, digit bool
			for _, r := range s {
				switch {
				case unicode.IsUpper(r):
					upper = true
				case unicode.IsLower(r):
					lower = true
				case unicode.IsDigit(r):
					digit = true
				}
			}
			return utf8.RuneCountInString(s) >= min && upper && lower && digit
		},
		"pattern": func(v reflect.Value, p string, _ reflect.Value) bool {
			re := compile(p)
			return re != nil && re.MatchString(asString(v))
		},
		"phone": strRule(func(s string) bool { return phoneRe.MatchString(s) }),
		"slug":  strRule(func(s string) bool { return slugRe.MatchString(s) }),
	}
	builtin["regex"] = builtin["pattern"]
}

var (
	uuidRe  = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	phoneRe = regexp.MustCompile(`^\+?[0-9 ()\-]{6,20}$`)
	slugRe  = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	reCache sync.Map
)

func compile(p string) *regexp.Regexp {
	if re, ok := reCache.Load(p); ok {
		return re.(*regexp.Regexp)
	}
	re, err := regexp.Compile(p)
	if err != nil {
		return nil
	}
	reCache.Store(p, re)
	return re
}

func strRule(fn func(string) bool) RuleFunc {
	return func(v reflect.Value, _ string, _ reflect.Value) bool { return fn(asString(v)) }
}

func strOrNum(fn func(string) bool) RuleFunc {
	return func(v reflect.Value, _ string, _ reflect.Value) bool {
		switch v.Kind() {
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
			reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
			reflect.Float32, reflect.Float64:
			return true
		}
		return fn(strings.TrimSpace(asString(v)))
	}
}

func all(s string, fn func(rune) bool) bool {
	for _, r := range s {
		if !fn(r) {
			return false
		}
	}
	return true
}

func asString(v reflect.Value) string {
	switch v.Kind() {
	case reflect.String:
		return v.String()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(v.Int(), 10)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(v.Uint(), 10)
	case reflect.Float32, reflect.Float64:
		return strconv.FormatFloat(v.Float(), 'f', -1, 64)
	case reflect.Bool:
		return strconv.FormatBool(v.Bool())
	case reflect.Invalid:
		return ""
	}
	if s, ok := v.Interface().(interface{ String() string }); ok {
		return s.String()
	}
	return ""
}

func number(v reflect.Value) (float64, bool) {
	switch v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return float64(v.Int()), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return float64(v.Uint()), true
	case reflect.Float32, reflect.Float64:
		return v.Float(), true
	}
	return 0, false
}

// compareSize: strings → rune count, lists → length, numbers → value.
func compareSize(v reflect.Value, p string, cmp func(a, b float64) bool) bool {
	limit, err := strconv.ParseFloat(p, 64)
	if err != nil {
		return false
	}
	switch v.Kind() {
	case reflect.String:
		return cmp(float64(utf8.RuneCountInString(v.String())), limit)
	case reflect.Slice, reflect.Map, reflect.Array:
		return cmp(float64(v.Len()), limit)
	}
	if n, ok := number(v); ok {
		return cmp(n, limit)
	}
	return false
}

func compareNum(v reflect.Value, p string, cmp func(a, b float64) bool) bool {
	limit, err := strconv.ParseFloat(p, 64)
	if err != nil {
		return false
	}
	if n, ok := number(v); ok {
		return cmp(n, limit)
	}
	n, err := strconv.ParseFloat(strings.TrimSpace(asString(v)), 64)
	return err == nil && cmp(n, limit)
}

func inList(v reflect.Value, p string) bool {
	opts := strings.Split(p, "|")
	if v.Kind() == reflect.Slice {
		for i := 0; i < v.Len(); i++ {
			if !contains(opts, asString(deref(v.Index(i)))) {
				return false
			}
		}
		return true
	}
	return contains(opts, asString(v))
}

func contains(list []string, s string) bool {
	for _, o := range list {
		if o == s {
			return true
		}
	}
	return false
}

func isEmail(s string) bool {
	if len(s) > 254 || strings.ContainsAny(s, " <>") {
		return false
	}
	addr, err := mail.ParseAddress(s)
	if err != nil || addr.Address != s {
		return false
	}
	at := strings.LastIndexByte(s, '@')
	domain := s[at+1:]
	return at > 0 && strings.Contains(domain, ".") && !strings.HasPrefix(domain, ".") && !strings.HasSuffix(domain, ".")
}

func isURL(s string) bool {
	u, err := url.ParseRequestURI(s)
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// findField finds a sibling field by Go name or by its json/form name.
func findField(parent reflect.Value, name string) reflect.Value {
	if !parent.IsValid() || parent.Kind() != reflect.Struct {
		return reflect.Value{}
	}
	if f := parent.FieldByName(name); f.IsValid() {
		return f
	}
	t := parent.Type()
	for i := 0; i < t.NumField(); i++ {
		if FieldName(t.Field(i)) == name {
			return parent.Field(i)
		}
	}
	return reflect.Value{}
}
