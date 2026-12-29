// Package sheet writes lists as CSV files, which spreadsheets open.
package sheet

import (
	"encoding/csv"
	"io"
	"iter"
	"strings"
	"time"
	"unicode/utf8"
)

// Write writes a row of columns' names and one for each of rows, whose cells it makes harmless.
func Write(w io.Writer, columns []string, rows iter.Seq[[]string]) error {
	out := csv.NewWriter(w)
	if err := out.Write(columns); err != nil {
		return err
	}
	cells := make([]string, 0, len(columns))
	for row := range rows {
		if cap(cells) < len(row) {
			cells = make([]string, len(row))
		} else {
			cells = cells[:len(row)]
		}
		for i, cell := range row {
			cells[i] = Harmless(cell)
		}
		if err := out.Write(cells); err != nil {
			return err
		}
	}
	out.Flush()
	return out.Error()
}

// Harmless keeps a spreadsheet from running a cell: what a list holds may be other people's choice, and a cell that begins like a formula would run as the file opens.
func Harmless(cell string) string {
	if cell == "" {
		return ""
	}
	if b := cell[0]; b > ' ' && b < 0x80 {
		if b == '=' || b == '+' || b == '-' || b == '@' {
			return "'" + cell
		}
		return cell
	}
	if cell[0] == '\t' || cell[0] == '\r' || cell[0] == '\n' {
		return "'" + cell
	}
	first, _ := utf8.DecodeRuneInString(strings.TrimSpace(cell))
	if strings.ContainsRune("=+-@＝＋－＠", first) {
		return "'" + cell
	}
	return cell
}

// Time is t for a cell, empty when it was never set.
func Time(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
