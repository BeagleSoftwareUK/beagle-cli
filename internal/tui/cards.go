package tui

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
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

// card is a record at a glance: a customer or a contact.
type card struct {
	title    string
	subtitle string
	// tag is a short state, such as "Active"; tagGood colours it.
	tag     string
	tagGood bool
	fields  []detail
}

func (c card) tagText(st styles) string {
	switch {
	case c.tag == "":
		return ""
	case c.tagGood:
		return st.good.Render("● " + c.tag)
	}
	return st.dim.Render("○ " + c.tag)
}

// face is the square of colour with the initials in it, three lines high.
func (c card) face(st styles) []string {
	paint := st.avatar(c.title)
	return []string{paint.Render("      "), paint.Render("  " + pad(initials(c.title), 2) + "  "), paint.Render("      ")}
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
func (c card) wide(st styles, width int) []string {
	room := max(10, width-4-8)
	text := []string{ansi.Truncate(st.brand.Render(c.title), room-12, "…")}
	if tag := c.tagText(st); tag != "" {
		text[0] += "  " + tag
	}
	if c.subtitle != "" {
		text = append(text, c.subtitle)
	}
	line := ""
	for _, f := range c.fields {
		if f.value == "" {
			continue
		}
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
	for _, f := range c.fields {
		if f.value == "" {
			continue
		}
		lines = append(lines, "", st.dim.Render(strings.ToUpper(f.label)))
		lines = append(lines, strings.Split(ansi.Wrap(f.value, inner, ""), "\n")...)
	}
	body := max(1, height-2)
	for len(lines) < body {
		lines = append(lines, "")
	}
	return framed(st, lines[:body], width)
}
