package table

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"reflect"
	"strings"
	"time"

	"github.com/seip25/bluebird-go/model"
)

// CSVBOM is the UTF-8 Byte Order Mark expected by Microsoft Excel.
var CSVBOM = []byte{0xEF, 0xBB, 0xBF}

// Column defines one column in a CSV export.
type Column[T any] struct {
	Header string
	Value  func(T) string
}

// Col creates a CSV column with header and value extractor.
func Col[T any](header string, value func(T) string) Column[T] {
	return Column[T]{Header: header, Value: value}
}

// CSVOptions customize CSV encoding.
type CSVOptions struct {
	Comma         rune // field delimiter (default ';')
	NoBOM         bool // omit UTF-8 BOM
	AllowFormulas bool // do not escape leading formula characters (=, +, -, @, \t, \r)
}

// WriteCSV writes rows to w encoded as Excel-friendly CSV (UTF-8 BOM + ';' delimiter + CRLF).
// When cols is empty, exported struct fields are serialized automatically.
func WriteCSV[T any](w io.Writer, rows []T, cols ...Column[T]) error {
	return WriteCSVWith(w, rows, CSVOptions{}, cols...)
}

// WriteCSVWith writes rows to w with custom CSVOptions.
func WriteCSVWith[T any](w io.Writer, rows []T, opts CSVOptions, cols ...Column[T]) error {
	if opts.Comma == 0 {
		opts.Comma = ';'
	}
	if len(cols) == 0 {
		cols = defaultColumns[T]()
	}
	if !opts.NoBOM {
		if _, err := w.Write(CSVBOM); err != nil {
			return err
		}
	}
	cw := csv.NewWriter(w)
	cw.Comma = opts.Comma
	cw.UseCRLF = true

	headers := make([]string, len(cols))
	for i, c := range cols {
		headers[i] = sanitizeCSVCell(c.Header, opts.AllowFormulas)
	}
	if err := cw.Write(headers); err != nil {
		return err
	}

	record := make([]string, len(cols))
	for _, row := range rows {
		for i, c := range cols {
			val := ""
			if c.Value != nil {
				val = c.Value(row)
			}
			record[i] = sanitizeCSVCell(val, opts.AllowFormulas)
		}
		if err := cw.Write(record); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

// ToCSV encodes rows as Excel-friendly CSV bytes (UTF-8 BOM + ';' delimiter).
func ToCSV[T any](rows []T, cols ...Column[T]) ([]byte, error) {
	return ToCSVWith(rows, CSVOptions{}, cols...)
}

// ToCSVWith encodes rows with custom CSVOptions.
func ToCSVWith[T any](rows []T, opts CSVOptions, cols ...Column[T]) ([]byte, error) {
	var buf bytes.Buffer
	if err := WriteCSVWith(&buf, rows, opts, cols...); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ExportCSV applies search, filters and sorting from tq (without pagination limits)
// on model T and returns UTF-8 BOM + ';' CSV bytes ready for Excel.
func ExportCSV[T any](ctx context.Context, tq Query, cols []Column[T], searchable ...string) ([]byte, error) {
	return ExportQueryCSV(model.Query[T](ctx), tq, cols, searchable...)
}

// ExportQueryCSV runs tq on a prepared model query (fixed scope/tenant) without
// pagination limits and encodes all matching rows as Excel-friendly CSV bytes.
func ExportQueryCSV[T any](mq *model.Q[T], tq Query, cols []Column[T], searchable ...string) ([]byte, error) {
	rows, err := Apply(mq, tq, searchable...).All()
	if err != nil {
		return nil, err
	}
	return ToCSV(rows, cols...)
}

type csvField struct {
	header string
	index  []int
}

func defaultColumns[T any]() []Column[T] {
	var zero T
	t := reflect.TypeOf(zero)
	if t == nil {
		return nil
	}
	ptr := false
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
		ptr = true
	}
	if t.Kind() != reflect.Struct {
		return []Column[T]{{
			Header: "value",
			Value:  func(v T) string { return formatCSVValue(reflect.ValueOf(v)) },
		}}
	}

	var fields []csvField
	collectStructFields(t, nil, &fields)
	cols := make([]Column[T], len(fields))
	for i, cf := range fields {
		idx := cf.index
		cols[i] = Column[T]{
			Header: cf.header,
			Value: func(row T) string {
				rv := reflect.ValueOf(row)
				if ptr {
					for rv.Kind() == reflect.Pointer {
						if rv.IsNil() {
							return ""
						}
						rv = rv.Elem()
					}
				}
				return formatCSVValue(fieldByIndexSafe(rv, idx))
			},
		}
	}
	return cols
}

func collectStructFields(t reflect.Type, prefix []int, out *[]csvField) {
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		if f.Tag.Get("csv") == "-" || f.Tag.Get("json") == "-" ||
			strings.Contains(f.Tag.Get("db"), "hidden") || strings.Contains(f.Tag.Get("model"), "hidden") {
			continue
		}
		idx := append(append([]int(nil), prefix...), i)
		if f.Anonymous && f.Type.Kind() == reflect.Struct && f.Tag.Get("csv") == "" {
			collectStructFields(f.Type, idx, out)
			continue
		}
		header := f.Tag.Get("csv")
		if header == "" {
			header = f.Tag.Get("label")
		}
		if header == "" {
			header = f.Name
		}
		*out = append(*out, csvField{header: header, index: idx})
	}
}

func fieldByIndexSafe(rv reflect.Value, idx []int) reflect.Value {
	for _, i := range idx {
		if !rv.IsValid() {
			return reflect.Value{}
		}
		for rv.Kind() == reflect.Pointer {
			if rv.IsNil() {
				return reflect.Value{}
			}
			rv = rv.Elem()
		}
		rv = rv.Field(i)
	}
	return rv
}

func formatCSVValue(rv reflect.Value) string {
	if !rv.IsValid() {
		return ""
	}
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return ""
		}
		rv = rv.Elem()
	}
	if rv.Type() == reflect.TypeOf(time.Time{}) {
		tm := rv.Interface().(time.Time)
		if tm.IsZero() {
			return ""
		}
		return tm.Format("2006-01-02 15:04:05")
	}
	return fmt.Sprint(rv.Interface())
}

func sanitizeCSVCell(s string, allowFormulas bool) string {
	if allowFormulas || s == "" {
		return s
	}
	switch s[0] {
	case '=', '@', '\t', '\r':
		return "'" + s
	case '+', '-':
		if isSignedNumber(s) {
			return s
		}
		return "'" + s
	}
	return s
}

func isSignedNumber(s string) bool {
	if len(s) < 2 {
		return false
	}
	hasDigit := false
	for i := 1; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			hasDigit = true
		case c == '.' || c == ',':
		default:
			return false
		}
	}
	return hasDigit
}
