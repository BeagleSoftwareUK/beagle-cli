package tui

import (
	"hash/fnv"
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// styles are the few looks the TUI uses, picked for the terminal's background.
type styles struct {
	brand    lipgloss.Style // brand colour as text: the logo, a card's title
	crumbs   lipgloss.Style
	header   lipgloss.Style // column titles
	selected lipgloss.Style // the row under the cursor
	cursor   lipgloss.Style // the bar beside it
	dim      lipgloss.Style
	bold     lipgloss.Style
	tabOn    lipgloss.Style
	tabOff   lipgloss.Style
	good     lipgloss.Style
	bad      lipgloss.Style
	warn     lipgloss.Style
	info     lipgloss.Style
	indigo   lipgloss.Style
	orange   lipgloss.Style
	button   lipgloss.Style // the main action in a header band
	chipOff  lipgloss.Style // a quiet pill in a header band
	key      lipgloss.Style
	box      lipgloss.Style
	border   lipgloss.Style // a card's outline
	avatars  []lipgloss.Style
	onTone   color.Color // text on a square of a tone's colour
	// today is the day the screen is drawn on, as 2026-11-26: what a due date
	// is late against. Set at each draw.
	today string
}

// tone is the colour a state is shown in.
type tone int

const (
	toneNone tone = iota
	toneGood
	toneWarn
	toneBad
	toneDim
	toneBrand
	toneInfo
	toneIndigo
	toneOrange
)

func (st styles) tone(t tone) lipgloss.Style {
	switch t {
	case toneGood:
		return st.good
	case toneWarn:
		return st.warn
	case toneBad:
		return st.bad
	case toneDim:
		return st.dim
	case toneBrand:
		return st.cursor
	case toneInfo:
		return st.info
	case toneIndigo:
		return st.indigo
	case toneOrange:
		return st.orange
	}
	return lipgloss.NewStyle()
}

// chip is text on a tone's colour: a status pill, a card's face.
func (st styles) chip(t tone) lipgloss.Style {
	if t == toneNone {
		t = toneDim
	}
	return lipgloss.NewStyle().Bold(true).Background(st.tone(t).GetForeground()).Foreground(st.onTone)
}

func newStyles(dark bool) styles {
	pick := lipgloss.LightDark(dark)
	// The cyan of the Beagle logo, and the navy it sits on.
	accent := pick(lipgloss.Color("#0369a1"), lipgloss.Color("#5bd0f5"))
	onAccent := pick(lipgloss.Color("#ffffff"), lipgloss.Color("#04214a"))
	muted := pick(lipgloss.Color("#64748b"), lipgloss.Color("#94a3b8"))
	faint := pick(lipgloss.Color("#cbd5e1"), lipgloss.Color("#334155"))
	chosen := pick(lipgloss.Color("#dbeafe"), lipgloss.Color("#12365f"))
	ink := lipgloss.Color("#0b1220")

	st := styles{
		brand:    lipgloss.NewStyle().Bold(true).Foreground(accent),
		crumbs:   lipgloss.NewStyle().Foreground(muted),
		header:   lipgloss.NewStyle().Bold(true).Foreground(muted),
		selected: lipgloss.NewStyle().Bold(true).Background(chosen),
		cursor:   lipgloss.NewStyle().Foreground(accent),
		dim:      lipgloss.NewStyle().Foreground(muted),
		bold:     lipgloss.NewStyle().Bold(true),
		tabOn:    lipgloss.NewStyle().Bold(true).Background(accent).Foreground(onAccent).Padding(0, 1),
		tabOff:   lipgloss.NewStyle().Foreground(muted).Padding(0, 1),
		good:     lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#15803d"), lipgloss.Color("#86efac"))),
		bad:      lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#b91c1c"), lipgloss.Color("#fca5a5"))),
		warn:     lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#b45309"), lipgloss.Color("#fcd34d"))),
		info:     lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#1d4ed8"), lipgloss.Color("#93c5fd"))),
		indigo:   lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#4338ca"), lipgloss.Color("#a5b4fc"))),
		orange:   lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#c2410c"), lipgloss.Color("#fdba74"))),
		button:   lipgloss.NewStyle().Bold(true).Background(lipgloss.Color("#f8fafc")).Foreground(lipgloss.Color("#04214a")).Padding(0, 1),
		chipOff:  lipgloss.NewStyle().Background(lipgloss.Color("#1e3a66")).Foreground(lipgloss.Color("#e2e8f0")).Padding(0, 1),
		key:      lipgloss.NewStyle().Bold(true).Foreground(accent),
		box:      lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(muted).Padding(0, 1),
		border:   lipgloss.NewStyle().Foreground(faint),
		onTone:   onAccent,
	}
	// One colour per name, the same every time, so a face is recognised.
	for _, hex := range []string{"#5bd0f5", "#f9a8d4", "#fcd34d", "#86efac", "#c4b5fd", "#fdba74", "#67e8f9", "#fca5a5"} {
		st.avatars = append(st.avatars, lipgloss.NewStyle().Bold(true).Background(lipgloss.Color(hex)).Foreground(ink))
	}
	return st
}

// avatar is the style for name's initials.
func (st styles) avatar(name string) lipgloss.Style {
	h := fnv.New32a()
	h.Write([]byte(name))
	return st.avatars[int(h.Sum32()%uint32(len(st.avatars)))]
}

// bandOn starts the navy of the app's header band, with light text on it.
const bandOn = "\x1b[48;2;4;33;74m\x1b[38;2;226;232;240m"

// onBand lays a line on the navy band, exactly width wide. Text drawn for it
// uses the dark-background looks, whatever the terminal's own background.
func onBand(line string, width int) string {
	line = pad(ansi.Truncate(line, width, "…"), width)
	return bandOn + strings.ReplaceAll(line, "\x1b[m", "\x1b[m"+bandOn) + "\x1b[m"
}

// spaced is a title as the app letters its page labels: P R O J E C T S.
func spaced(s string) string {
	return strings.Join(strings.Split(strings.ToUpper(s), ""), " ")
}
