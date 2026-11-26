package tui

import "charm.land/lipgloss/v2"

// styles are the few looks the TUI uses, picked for the terminal's background.
type styles struct {
	bar      lipgloss.Style // top line
	crumbs   lipgloss.Style
	header   lipgloss.Style // column titles
	selected lipgloss.Style
	dim      lipgloss.Style
	bold     lipgloss.Style
	tabOn    lipgloss.Style
	tabOff   lipgloss.Style
	good     lipgloss.Style
	bad      lipgloss.Style
	key      lipgloss.Style
	box      lipgloss.Style
}

func newStyles(dark bool) styles {
	pick := lipgloss.LightDark(dark)
	accent := pick(lipgloss.Color("#1d4ed8"), lipgloss.Color("#93c5fd"))
	muted := pick(lipgloss.Color("#64748b"), lipgloss.Color("#94a3b8"))
	return styles{
		bar:      lipgloss.NewStyle().Bold(true).Foreground(accent),
		crumbs:   lipgloss.NewStyle().Foreground(muted),
		header:   lipgloss.NewStyle().Bold(true).Foreground(muted),
		selected: lipgloss.NewStyle().Reverse(true),
		dim:      lipgloss.NewStyle().Foreground(muted),
		bold:     lipgloss.NewStyle().Bold(true),
		tabOn:    lipgloss.NewStyle().Bold(true).Underline(true).Foreground(accent),
		tabOff:   lipgloss.NewStyle().Foreground(muted),
		good:     lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#15803d"), lipgloss.Color("#86efac"))),
		bad:      lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#b91c1c"), lipgloss.Color("#fca5a5"))),
		key:      lipgloss.NewStyle().Bold(true).Foreground(accent),
		box:      lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(muted).Padding(0, 1),
	}
}
