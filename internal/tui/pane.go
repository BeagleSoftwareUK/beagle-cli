package tui

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/BeagleSoftwareUK/beagle-cli/internal/output"
)

// row is one line of a list. data is the record behind it, which decides
// what Enter opens and what the write keys act on.
type row struct {
	cells []string
	data  any
	// badge is the name whose initials lead the row, in a list with faces.
	badge string
	// tones colours cells, by column: a state, a reference number.
	tones []tone
	// due is the day (2026-11-26) an open record is due, shown in column
	// dueCol: it is coloured once that day has come.
	due    string
	dueCol int
	// pill is the column, counted from 1, whose text is shown as a filled pill
	// in its tone: a status.
	pill int
	// keepSpaces leaves the text as written (a line of a note or description).
	keepSpaces bool
}

func (r row) toneAt(col int, today string) tone {
	if r.due != "" && col == r.dueCol && today != "" {
		switch {
		case r.due < today:
			return toneBad
		case r.due == today:
			return toneWarn
		}
	}
	if col >= 0 && col < len(r.tones) {
		return r.tones[col]
	}
	return toneNone
}

// column is a list column. Width 0 takes whatever the fixed columns leave.
type column struct {
	title string
	width int
}

// fetchFunc loads one page of a list. search is the text typed into the
// filter when the list is searched on the server.
type fetchFunc func(ctx context.Context, page int, search string) (rows []row, more bool, err error)

// pane is a scrollable list that loads itself, a page at a time.
type pane struct {
	name  string
	cols  []column
	fetch fetchFunc // nil for a list filled from the record
	// serverSearch sends the filter to the server instead of narrowing the
	// rows already loaded.
	serverSearch bool
	// faces leads each row with the initials of its badge.
	faces bool
	// glance is the card for a row, shown beside the list when there is room.
	glance func(r row) (card, bool)

	rows    []row
	cursor  int
	top     int
	page    int
	more    bool
	loading bool
	loaded  bool
	err     error
	filter  string
	gen     int // bumped on reload, so an answer to an old request is dropped
}

// paneMsg is one page arriving.
type paneMsg struct {
	screen, pane, gen, page int
	rows                    []row
	more                    bool
	err                     error
	// replace: these rows are the whole list again, not one more page.
	replace bool
}

func (paneMsg) app() {}

// load fetches the next page, or the first if nothing is loaded.
func (p *pane) load(ctx context.Context, screen, index int) tea.Cmd {
	if p.fetch == nil || p.loading {
		return nil
	}
	p.loading = true
	page, gen, fetch, search := p.page+1, p.gen, p.fetch, ""
	if p.serverSearch {
		search = p.filter
	}
	return func() tea.Msg {
		rows, more, err := fetch(ctx, page, search)
		return paneMsg{screen: screen, pane: index, gen: gen, page: page, rows: rows, more: more, err: err}
	}
}

// reload throws the rows away and starts again from the first page.
func (p *pane) reload(ctx context.Context, screen, index int) tea.Cmd {
	if p.fetch == nil {
		return nil
	}
	p.gen++
	p.rows, p.page, p.more, p.loading, p.loaded, p.err = nil, 0, false, false, false, nil
	p.cursor, p.top = 0, 0
	return p.load(ctx, screen, index)
}

// refresh fetches again the pages already loaded and swaps them in when they
// arrive, so the list does not jump back to the top after a change.
func (p *pane) refresh(ctx context.Context, screen, index int) tea.Cmd {
	if p.fetch == nil {
		return nil
	}
	if p.page == 0 || p.err != nil {
		return p.reload(ctx, screen, index)
	}
	p.gen++
	p.loading = true
	pages, gen, fetch, search := p.page, p.gen, p.fetch, ""
	if p.serverSearch {
		search = p.filter
	}
	return func() tea.Msg {
		var all []row
		more := false
		for page := 1; page <= pages; page++ {
			rows, next, err := fetch(ctx, page, search)
			if err != nil {
				return paneMsg{screen: screen, pane: index, gen: gen, err: err, replace: true}
			}
			all, more = append(all, rows...), next
			if !next {
				pages = page
			}
		}
		return paneMsg{screen: screen, pane: index, gen: gen, page: pages, rows: all, more: more, replace: true}
	}
}

// receive takes a page in. It reports an error that could not be shown in
// place because the list still has rows worth keeping on screen.
func (p *pane) receive(msg paneMsg) (unshown error) {
	if msg.gen != p.gen {
		return nil
	}
	p.loading, p.loaded = false, true
	if msg.err != nil {
		if len(p.rows) > 0 {
			return msg.err
		}
		p.err = msg.err
		return nil
	}
	p.err = nil
	p.page, p.more = msg.page, msg.more
	if msg.replace {
		p.rows = msg.rows
		p.move(0) // the list may be shorter now
		return nil
	}
	p.rows = append(p.rows, msg.rows...)
	return nil
}

// visible is the rows the filter leaves.
func (p *pane) visible() []row {
	if p.filter == "" || p.serverSearch {
		return p.rows
	}
	want := strings.ToLower(p.filter)
	var out []row
	for _, r := range p.rows {
		if strings.Contains(strings.ToLower(strings.Join(r.cells, " ")), want) {
			out = append(out, r)
		}
	}
	return out
}

func (p *pane) selected() (row, bool) {
	rows := p.visible()
	if p.cursor < 0 || p.cursor >= len(rows) {
		return row{}, false
	}
	return rows[p.cursor], true
}

// move shifts the cursor and reports whether the end is near enough that the
// next page should be fetched.
func (p *pane) move(delta int) (wantMore bool) {
	n := len(p.visible())
	p.cursor += delta
	if p.cursor >= n {
		p.cursor = n - 1
	}
	if p.cursor < 0 {
		p.cursor = 0
	}
	return p.more && !p.loading && p.cursor >= n-5
}

func (p *pane) view(st styles, width, height int) string {
	if height < 2 {
		height = 2
	}
	// Two columns at the left for the cursor's bar, and five for a face.
	indent := 2
	if p.faces {
		indent += 5
	}
	margin := strings.Repeat(" ", indent)
	width = max(1, width-indent)
	widths := p.widths(width)
	lines := []string{margin + st.header.Render(p.line(widths, titles(p.cols), nil))}

	rows := p.visible()
	body := height - 1
	switch {
	case p.err != nil:
		lines = append(lines, "  "+st.bad.Render(ansi.Truncate(errText(p.err), width, "…")))
	case len(rows) == 0 && (p.loading || (!p.loaded && p.fetch != nil)):
		lines = append(lines, "  "+st.dim.Render("Loading…"))
	case len(rows) == 0 && p.filter != "":
		lines = append(lines, "  "+st.dim.Render(ansi.Truncate("Nothing matches “"+p.filter+"”.", width, "…")))
	case len(rows) == 0:
		lines = append(lines, "  "+st.dim.Render("Nothing here."))
	}
	if p.err == nil && len(rows) > 0 {
		// Keep the cursor on screen.
		if p.cursor < p.top {
			p.top = p.cursor
		}
		if p.cursor >= p.top+body {
			p.top = p.cursor - body + 1
		}
		for i := p.top; i < len(rows) && i < p.top+body; i++ {
			r, chosen := rows[i], i == p.cursor
			line := p.line(widths, r.cells, func(col int, s string) string {
				look := lipgloss.NewStyle()
				if chosen {
					look = st.selected
				}
				if col >= 0 && r.pill == col+1 {
					text := strings.TrimRight(s, " ")
					if gap := ansi.StringWidth(s) - ansi.StringWidth(text) - 2; text != "" && gap >= 0 {
						return st.chip(r.toneAt(col, st.today)).Render(" "+text+" ") + look.Render(strings.Repeat(" ", gap))
					}
				}
				if t := r.toneAt(col, st.today); t != toneNone {
					look = look.Foreground(st.tone(t).GetForeground())
				} else if !chosen {
					return s
				}
				return look.Render(s)
			})
			if r.keepSpaces && len(r.cells) == 1 {
				line = ansi.Truncate(strings.ReplaceAll(output.Clean(r.cells[0]), "\t", "    "), width, "…")
				if chosen {
					line = st.selected.Render(line)
				}
			}
			face := ""
			if p.faces {
				name := rows[i].badge
				if name == "" && len(rows[i].cells) > 0 {
					name = rows[i].cells[0]
				}
				face = st.avatar(name).Render(" "+pad(initials(name), 2)+" ") + " "
			}
			if chosen {
				rest := strings.Repeat(" ", max(0, width-ansi.StringWidth(line)))
				line = st.cursor.Render("▌") + " " + face + line + st.selected.Render(rest)
			} else {
				line = "  " + face + line
			}
			lines = append(lines, line)
		}
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	return strings.Join(lines[:height], "\n")
}

func titles(cols []column) []string {
	out := make([]string, len(cols))
	for i, c := range cols {
		out[i] = c.title
	}
	return out
}

// widths shares the line between the columns. A column that does not fit is
// hidden (width -1), from the right, and never the one that stretches.
func (p *pane) widths(total int) []int {
	// The stretching column is the name: keep it readable before the others.
	const minFlex = 24
	out := make([]int, len(p.cols))
	for i, c := range p.cols {
		out[i] = c.width
	}
	for {
		fixed, flex, shown, lastFixed := 0, 0, 0, -1
		for i, w := range out {
			switch {
			case w < 0:
				continue
			case w == 0:
				flex++
			default:
				fixed += w
				lastFixed = i
			}
			shown++
		}
		room := total - fixed - 2*(shown-1)
		if flex == 0 || room >= minFlex*flex || lastFixed < 0 {
			for i, w := range out {
				if w == 0 {
					out[i] = max(1, room/max(1, flex))
				}
			}
			return out
		}
		out[lastFixed] = -1
	}
}

// line lays the cells out in their columns. paint, if given, colours each
// cell and (as column -1) the gap between two.
func (p *pane) line(widths []int, cells []string, paint func(col int, s string) string) string {
	var parts []string
	for i, w := range widths {
		if w < 0 {
			continue
		}
		cell := ""
		if i < len(cells) {
			cell = oneLine(cells[i])
		}
		cell = pad(ansi.Truncate(cell, w, "…"), w)
		if paint != nil {
			cell = paint(i, cell)
		}
		parts = append(parts, cell)
	}
	if paint != nil {
		return strings.Join(parts, paint(-1, "  "))
	}
	return strings.TrimRight(strings.Join(parts, "  "), " ")
}

func pad(s string, width int) string {
	if gap := width - ansi.StringWidth(s); gap > 0 {
		return s + strings.Repeat(" ", gap)
	}
	return s
}

// oneLine makes text safe for a single table cell.
func oneLine(s string) string {
	return strings.Join(strings.Fields(output.Clean(s)), " ")
}
