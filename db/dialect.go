package db

import (
	"fmt"
	"regexp"
	"strings"
)

var identRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)?$`)

// ValidIdent reports whether s is a safe SQL identifier (column, table or
// table.column). Used to reject user input in column positions.
func ValidIdent(s string) bool { return identRe.MatchString(s) }

// Quote quotes an identifier for the dialect ("col" or `col`). It panics on
// invalid identifiers: identifiers must never come from user input.
func (d *DB) Quote(ident string) string { return QuoteIdent(d.dialect, ident) }

// QuoteIdent quotes an identifier for a dialect.
func QuoteIdent(dialect, ident string) string {
	if !ValidIdent(ident) {
		panic(fmt.Sprintf("db: invalid identifier %q", ident))
	}
	q := `"`
	if dialect == MySQL {
		q = "`"
	}
	parts := strings.Split(ident, ".")
	for i, p := range parts {
		parts[i] = q + p + q
	}
	return strings.Join(parts, ".")
}

// Placeholder returns the n-th (1-based) placeholder.
func (d *DB) Placeholder(n int) string {
	if d.dialect == Postgres {
		return fmt.Sprintf("$%d", n)
	}
	return "?"
}

// LikeEscape escapes % and _ (and the escape char). Use it with LikeEscapeClause:
//
//	"name LIKE ?"+d.LikeEscapeClause(), "%"+db.LikeEscape(text)+"%"
func LikeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// LikeEscapeClause returns the ESCAPE clause for a pattern built with
// LikeEscape. MySQL reads the backslash as an escape inside string literals.
func (d *DB) LikeEscapeClause() string {
	if d.dialect == MySQL {
		return ` ESCAPE '\\'`
	}
	return ` ESCAPE '\'`
}

// LikeOp returns the case-insensitive LIKE operator (ILIKE on Postgres).
func (d *DB) LikeOp() string {
	if d.dialect == Postgres {
		return "ILIKE"
	}
	return "LIKE"
}
