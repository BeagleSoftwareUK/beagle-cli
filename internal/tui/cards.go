package tui

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/BeagleSoftwareUK/beagle-cli/internal/parse"
)

// logo is the Beagle mark in braille dots, traced from the app icon.
var logo = []string{
	"⠀⠀⠀⠀⠀⠀⠀⠀⣠⠶⠛⠛⠛⠛⠶⢦⣄",
	"⣴⣶⡶⠶⠶⣤⣤⠞⢁⣄⠀⠀⠀⠀⠀⠀⠉⢳⣄",
	"⣿⠛⠃⠀⠀⠀⠀⠀⠀⠉⠀⠀⠀⣶⠀⠀⠀⠀⢹⡆",
	"⠘⣧⡀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⣿⠀⠀⠀⠀⠀⣿",
	"⠀⠈⠻⠦⣤⣤⣤⣤⣤⡶⠋⠀⠀⠸⣆⠀⠀⠀⠀⣿",
	"⠀⠀⠀⠀⠀⠀⠀⠀⠉⠻⣆⠀⠀⠀⠙⣶⣤⣤⠾⠃",
	"⠀⠀⠀⠀⠀⠀⠀⠀⠀⢠⡟⠀⠀⠀⠠⠟",
}

const logoWidth = 20

// initials is up to two letters standing for a name.
func initials(name string) string {
	var out []rune
	for _, word := range strings.Fields(name) {
		r, _ := utf8.DecodeRuneInString(word)
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			out = append(out, unicode.ToUpper(r))
		}
		if len(out) == 2 {
			break
		}
	}
	if len(out) == 0 || ansi.StringWidth(string(out)) > 2 {
		return "·"
	}
	return string(out)
}

// detail is one labelled value on a card.
type detail struct{ label, value string }

// card is a record at a glance: a customer, a contact, a project, a task.
type card struct {
	title    string
	subtitle string
	// tag is a short state, such as "Active"; tagGood colours it.
	tag     string
	tagGood bool
	// tagTone, when set, is the tag's colour, and the tag is shown as written.
	tagTone tone
	// mark stands in the face in place of initials, in the colour of markTone:
	// a task's tick.
	mark     string
	markTone tone
	// due is a day (2026-11-26) shown first among the fields under dueLabel.
	// While dueOpen, it says how far off it is and is coloured once it has come.
	due      string
	dueLabel string
	dueOpen  bool
	fields   []detail
	// extra is lines under the fields of the wide card: a project's progress.
	extra func(st styles, width int) []string
}

func (c card) tagText(st styles) string {
	switch {
	case c.tag == "":
		return ""
	case c.tagTone != toneNone:
		return st.tone(c.tagTone).Render(c.tag)
	case c.tagGood:
		return st.good.Render("● " + c.tag)
	}
	return st.dim.Render("○ " + c.tag)
}

// face is the square of colour with the initials in it, three lines high.
func (c card) face(st styles) []string {
	paint, text := st.avatar(c.title), initials(c.title)
	if c.mark != "" {
		text = c.mark
		if c.markTone != toneNone {
			paint = st.chip(c.markTone)
		}
	}
	return []string{paint.Render("      "), paint.Render("  " + pad(text, 2) + "  "), paint.Render("      ")}
}

// shown is the fields that have a value, the due day first.
func (c card) shown(st styles) []detail {
	var out []detail
	if c.due != "" {
		value := parse.ShowDate(c.due)
		if away, t := daysAway(c.due, st.today); c.dueOpen && away != "" {
			value = st.tone(t).Render(value + " · " + away)
		}
		out = append(out, detail{c.dueLabel, value})
	}
	for _, f := range c.fields {
		if f.value != "" {
			out = append(out, f)
		}
	}
	return out
}

// daysAway says how far day is from today, both as 2026-11-26, and the
// colour that deserves.
func daysAway(day, today string) (string, tone) {
	d, err1 := time.Parse(time.DateOnly, day)
	now, err2 := time.Parse(time.DateOnly, today)
	if err1 != nil || err2 != nil {
		return "", toneNone
	}
	switch n := int(d.Sub(now).Hours() / 24); {
	case n == 0:
		return "today", toneWarn
	case n == 1:
		return "tomorrow", toneNone
	case n == -1:
		return "1 day late", toneBad
	case n < 0:
		return fmt.Sprintf("%d days late", -n), toneBad
	default:
		return fmt.Sprintf("in %d days", n), toneNone
	}
}

// meter is a bar width long with done out of total filled in.
func meter(st styles, done, total, width int) string {
	filled := 0
	if total > 0 {
		filled = min(width, done*width/total)
	}
	return st.cursor.Render(strings.Repeat("━", filled)) + st.border.Render(strings.Repeat("━", width-filled))
}

// framed puts lines in a rounded outline exactly width wide.
func framed(st styles, lines []string, width int) []string {
	inner := max(1, width-4)
	edge := func(s string) string { return st.border.Render(s) }
	out := []string{edge("╭" + strings.Repeat("─", width-2) + "╮")}
	for _, line := range lines {
		out = append(out, edge("│")+" "+pad(ansi.Truncate(line, inner, "…"), inner)+" "+edge("│"))
	}
	return append(out, edge("╰"+strings.Repeat("─", width-2)+"╯"))
}

// wide is the card across the top of a record: the face, then the name and
// the fields running along lines beside it.
func (c card) wide(st styles, width int, roomy bool) []string {
	room := max(10, width-4-8)
	text := []string{ansi.Truncate(st.brand.Render(c.title), room-12, "…")}
	if tag := c.tagText(st); tag != "" {
		text[0] += "  " + tag
	}
	if c.subtitle != "" {
		text = append(text, c.subtitle)
	}
	line := ""
	for _, f := range c.shown(st) {
		piece := st.dim.Render(f.label) + " " + f.value
		switch {
		case line == "":
			line = piece
		case ansi.StringWidth(line)+3+ansi.StringWidth(piece) <= room:
			line += "   " + piece
		default:
			text = append(text, line)
			line = piece
		}
	}
	if line != "" {
		text = append(text, line)
	}
	if c.extra != nil && roomy {
		text = append(text, c.extra(st, room)...)
	}
	face := c.face(st)
	var lines []string
	for i := 0; i < max(len(face), len(text)); i++ {
		left, right := "      ", ""
		if i < len(face) {
			left = face[i]
		}
		if i < len(text) {
			right = text[i]
		}
		lines = append(lines, left+"  "+right)
	}
	return framed(st, lines, width)
}

// tall is the card beside a list, for the row under the cursor: the fields
// one under another. It is exactly height lines.
func (c card) tall(st styles, width, height int) []string {
	inner := max(8, width-4)
	face := c.face(st)
	name := strings.Split(ansi.Wordwrap(c.title, max(4, inner-8), ""), "\n")
	beside := []string{"", st.brand.Render(name[0]), ""}
	switch {
	case len(name) > 1:
		beside[2] = st.brand.Render(name[1])
	case c.subtitle != "":
		beside[2] = st.dim.Render(c.subtitle)
	}
	var lines []string
	for i := range face {
		lines = append(lines, face[i]+"  "+beside[i])
	}
	if tag := c.tagText(st); tag != "" {
		lines = append(lines, "", tag)
	}
	for _, f := range c.shown(st) {
		lines = append(lines, "", st.dim.Render(strings.ToUpper(f.label)))
		lines = append(lines, strings.Split(ansi.Wrap(f.value, inner, ""), "\n")...)
	}
	body := max(1, height-2)
	for len(lines) < body {
		lines = append(lines, "")
	}
	return framed(st, lines[:body], width)
}
