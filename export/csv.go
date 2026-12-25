// Package export provides streaming CSV exports with UTF-8 BOM (for Excel) and
// CSV Formula Injection protection (OWASP-safe neutralization of leading
// '=', '+', '-', '@', '\t', '\r').
package export

import (
	"encoding/csv"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// CSVOptions configures CSV output.
type CSVOptions struct {
	// Filename sets the Content-Disposition download filename (default "export.csv").
	Filename string
	// Delimiter overrides the field separator (default ',').
	Delimiter rune
	// BOM writes the UTF-8 byte order mark (0xEF 0xBB 0xBF) so Microsoft Excel
	// opens UTF-8 accented characters without corruption. Defaults to true when nil.
	BOM *bool
	// NeutralizeFormulas prefixes cells starting with =, +, -, @, \t, or \r with
	// a single quote (') to prevent spreadsheet formula injection. Defaults to true when nil.
	NeutralizeFormulas *bool
}

// SanitizeCell neutralizes spreadsheet formula injection triggers.
func SanitizeCell(s string) string {
	if s == "" {
		return s
	}
	trimmed := strings.TrimLeft(s, " ")
	if trimmed == "" {
		return s
	}
	switch trimmed[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	return s
}

// StreamWriter streams CSV rows directly to an io.Writer (such as http.ResponseWriter)
// without buffering the whole dataset in memory.
type StreamWriter struct {
	cw         *csv.Writer
	flush      func()
	neutralize bool
	count      int
}

// NewCSVWriter initializes a streaming CSV writer on w, writing the UTF-8 BOM
// (unless disabled) and optional header row.
func NewCSVWriter(w io.Writer, headers []string, opts ...CSVOptions) (*StreamWriter, error) {
	var o CSVOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	useBOM := o.BOM == nil || *o.BOM
	neutralize := o.NeutralizeFormulas == nil || *o.NeutralizeFormulas

	if useBOM {
		if _, err := w.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
			return nil, err
		}
	}

	cw := csv.NewWriter(w)
	if o.Delimiter != 0 {
		cw.Comma = o.Delimiter
	}
	flush := func() {}
	if rw, ok := w.(http.ResponseWriter); ok { // also behind middlewares
		rc := http.NewResponseController(rw)
		flush = func() { _ = rc.Flush() }
	} else if f, ok := w.(http.Flusher); ok {
		flush = f.Flush
	}

	sw := &StreamWriter{
		cw:         cw,
		flush:      flush,
		neutralize: neutralize,
	}
	if len(headers) > 0 {
		if err := sw.WriteRow(headers); err != nil {
			return nil, err
		}
	}
	return sw, nil
}

// WriteRow writes a single row and periodically flushes the underlying writer.
func (s *StreamWriter) WriteRow(cells []string) error {
	row := make([]string, len(cells))
	for i, c := range cells {
		if s.neutralize {
			row[i] = SanitizeCell(c)
		} else {
			row[i] = c
		}
	}
	if err := s.cw.Write(row); err != nil {
		return err
	}
	s.count++
	if s.count%100 == 0 {
		s.cw.Flush()
		if err := s.cw.Error(); err != nil {
			return err
		}
		s.flush()
	}
	return nil
}

// WriteAny converts arbitrary Go values to strings and writes a row.
func (s *StreamWriter) WriteAny(cells ...any) error {
	str := make([]string, len(cells))
	for i, v := range cells {
		if v == nil {
			str[i] = ""
		} else {
			str[i] = fmt.Sprint(v)
		}
	}
	return s.WriteRow(str)
}

// Flush flushes buffered CSV output and returns any write error.
func (s *StreamWriter) Flush() error {
	s.cw.Flush()
	if err := s.cw.Error(); err != nil {
		return err
	}
	s.flush()
	return nil
}

// StreamHTTP sets download headers on w and invokes produce to stream rows
// incrementally to the HTTP client.
func StreamHTTP(w http.ResponseWriter, filename string, headers []string, produce func(sw *StreamWriter) error, opts ...CSVOptions) error {
	var o CSVOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	if filename == "" {
		filename = o.Filename
	}
	if filename == "" {
		filename = "export.csv"
	}
	if !strings.HasSuffix(strings.ToLower(filename), ".csv") {
		filename += ".csv"
	}
	safeName := sanitizeFilename(filename)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, safeName))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")

	sw, err := NewCSVWriter(w, headers, o)
	if err != nil {
		return err
	}
	if err := produce(sw); err != nil {
		return err
	}
	return sw.Flush()
}

// WriteCSV writes a slice of string rows to w with BOM and formula protection.
func WriteCSV(w io.Writer, headers []string, rows [][]string, opts ...CSVOptions) error {
	sw, err := NewCSVWriter(w, headers, opts...)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if err := sw.WriteRow(r); err != nil {
			return err
		}
	}
	return sw.Flush()
}

func sanitizeFilename(name string) string {
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "export.csv"
	}
	return b.String()
}
