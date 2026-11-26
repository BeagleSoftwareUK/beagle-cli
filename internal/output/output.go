// Package output prints results for people (aligned text) or for scripts
// (--json).
package output

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
)

// Printer writes a command's result.
type Printer struct {
	JSON bool
	Out  io.Writer
}

// Result prints v as JSON under --json, and otherwise calls human.
func (p Printer) Result(v any, human func()) error {
	if p.JSON {
		enc := json.NewEncoder(p.Out)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		return enc.Encode(v)
	}
	human()
	return nil
}

// Table prints rows under headers, in aligned columns, or says there are none.
func (p Printer) Table(headers []string, rows [][]string) {
	if len(rows) == 0 {
		fmt.Fprintln(p.Out, "Nothing to show.")
		return
	}
	w := tabwriter.NewWriter(p.Out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, strings.Join(headers, "\t"))
	for _, row := range rows {
		cells := make([]string, len(row))
		for i, cell := range row {
			// One line per row, and nothing from the server that the terminal
			// would act on.
			cells[i] = strings.Join(strings.Fields(Clean(cell)), " ")
		}
		fmt.Fprintln(w, strings.Join(cells, "\t"))
	}
	w.Flush()
}

// Fields prints label and value pairs, skipping empty values.
func (p Printer) Fields(pairs ...string) {
	w := tabwriter.NewWriter(p.Out, 0, 4, 2, ' ', 0)
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] != "" {
			fmt.Fprintf(w, "%s\t%s\n", pairs[i], Clean(pairs[i+1]))
		}
	}
	w.Flush()
}

// Line prints one line of text.
func (p Printer) Line(format string, args ...any) {
	fmt.Fprintf(p.Out, format+"\n", args...)
}

// Str returns the string a nullable field holds, or "".
// Clean removes control characters from text that came from the server, so a
// record's name cannot send escape sequences to the terminal. Newlines and
// tabs stay; a carriage return goes (CRLF text becomes LF).
func Clean(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0):
			return -1
		}
		return r
	}, s)
}

func Str(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// Truncate shortens s to at most n characters for a table cell, on one line.
func Truncate(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
