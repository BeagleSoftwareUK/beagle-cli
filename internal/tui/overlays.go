package tui

import (
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/BeagleSoftwareUK/beagle-cli/internal/api"
)

// overlay is something shown over the screen that takes the keys: a form,
// the search, the command list, the help.
type overlay interface {
	update(m *Model, msg tea.Msg) tea.Cmd
	view(m *Model, width, height int) string
}

func newInput(placeholder string) textinput.Model {
	in := textinput.New()
	in.Prompt = ""
	in.Placeholder = placeholder
	in.SetWidth(56)
	// A steady cursor: nothing to animate, and nothing ticking in the
	// background while the program is idle.
	look := in.Styles()
	look.Cursor.Blink = false
	in.SetStyles(look)
	return in
}

// boxed draws an overlay's lines in a border. When the window is too short
// it drops lines from the end but keeps the last one, which names the keys.
func boxed(m *Model, width, height int, lines []string) string {
	if room := max(3, height-2); len(lines) > room {
		lines = append(lines[:room-1:room-1], lines[len(lines)-1])
	}
	// A line that wrapped would push the border off the window.
	for i, line := range lines {
		if !strings.Contains(line, "\n") {
			lines[i] = ansi.Truncate(line, width-4, "…")
		}
	}
	return m.st.box.Width(width).Render(strings.Join(lines, "\n"))
}

// window is the slice of n rows to draw in room lines so that the cursor's
// row is always one of them.
func window(cursor, n, room int) (first, end int) {
	room = max(1, room)
	if cursor >= room {
		first = cursor - room + 1
	}
	return first, min(n, first+room)
}

// ---- form ----

type formField struct {
	label    string
	input    textinput.Model
	required bool
}

func field(label, placeholder string, required bool) *formField {
	return &formField{label: label, input: newInput(placeholder), required: required}
}

// form collects a few lines of text and hands them to submit, which either
// refuses them (the message is shown and the form stays) or returns the
// command that does the work.
type form struct {
	title  string
	fields []*formField
	focus  int
	err    string
	busy   bool
	submit func(values []string) (tea.Cmd, error)
}

func newForm(title string, submit func([]string) (tea.Cmd, error), fields ...*formField) *form {
	f := &form{title: title, fields: fields, submit: submit}
	f.fields[0].input.Focus()
	return f
}

func (f *form) move(delta int) {
	f.fields[f.focus].input.Blur()
	f.focus = (f.focus + delta + len(f.fields)) % len(f.fields)
	f.fields[f.focus].input.Focus()
}

func (f *form) send() tea.Cmd {
	values := make([]string, len(f.fields))
	for i, fl := range f.fields {
		values[i] = strings.TrimSpace(fl.input.Value())
		if fl.required && values[i] == "" {
			f.err = fl.label + " is needed."
			return nil
		}
	}
	cmd, err := f.submit(values)
	if err != nil {
		f.err = err.Error()
		return nil
	}
	f.err, f.busy = "", true
	return func() tea.Msg {
		msg := cmd()
		if done, ok := msg.(doneMsg); ok {
			done.form = f
			return done
		}
		return msg
	}
}

func (f *form) update(m *Model, msg tea.Msg) tea.Cmd {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		if f.busy {
			return nil
		}
		switch key.String() {
		case "esc":
			m.overlay = nil
			return nil
		case "tab", "down":
			f.move(1)
			return nil
		case "shift+tab", "up":
			f.move(-1)
			return nil
		case "ctrl+s":
			return f.send()
		case "enter":
			if f.focus < len(f.fields)-1 {
				f.move(1)
				return nil
			}
			return f.send()
		}
	}
	var cmd tea.Cmd
	f.fields[f.focus].input, cmd = f.fields[f.focus].input.Update(msg)
	return cmd
}

func (f *form) view(m *Model, width, height int) string {
	lines := []string{m.st.bold.Render(f.title), ""}
	for i, fl := range f.fields {
		label := pad(fl.label, 12)
		if i == f.focus {
			label = m.st.key.Render(label)
		} else {
			label = m.st.dim.Render(label)
		}
		lines = append(lines, label+" "+fl.input.View())
	}
	lines = append(lines, "")
	switch {
	case f.busy:
		lines = append(lines, m.st.dim.Render("Saving…"))
	case f.err != "":
		lines = append(lines, m.st.bad.Render(ansi.Wordwrap(f.err, 64, "")))
	default:
		lines = append(lines, m.st.dim.Render("tab next field · enter save · esc cancel"))
	}
	return boxed(m, min(72, width), height, lines)
}

// ---- search ----

type hit struct{ entity, id, title, subtitle string }

type searchOverlay struct {
	input   textinput.Model
	seq     int
	hits    []hit
	cursor  int
	loading bool
	asked   string
	err     error
}

type searchTickMsg struct{ seq int }
type searchMsg struct {
	seq    int
	result api.SearchResult
	err    error
}

func (searchTickMsg) app() {}
func (searchMsg) app()     {}

// The kinds of record search can open.
const searchKinds = "customer,project,task"

func newSearch() *searchOverlay {
	s := &searchOverlay{input: newInput("customer, project or task")}
	s.input.Focus()
	return s
}

func (s *searchOverlay) update(m *Model, msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case searchTickMsg:
		q := strings.TrimSpace(s.input.Value())
		if msg.seq != s.seq || len([]rune(q)) < 2 {
			return nil
		}
		s.loading, s.asked = true, q
		seq, client, ctx := s.seq, m.client, m.ctx
		return func() tea.Msg {
			result, err := client.Search(ctx, q, searchKinds)
			return searchMsg{seq: seq, result: result, err: err}
		}
	case searchMsg:
		if msg.seq != s.seq {
			return nil
		}
		s.loading, s.err, s.hits, s.cursor = false, msg.err, nil, 0
		for _, group := range msg.result.Data {
			for _, h := range group.Results {
				s.hits = append(s.hits, hit{group.Entity, h.ID, oneLine(str(h.Title)), oneLine(str(h.Subtitle))})
			}
		}
		return nil
	case tea.KeyPressMsg:
		switch msg.String() {
		case "esc":
			m.overlay = nil
			return nil
		case "up", "ctrl+p":
			s.cursor = max(0, s.cursor-1)
			return nil
		case "down", "ctrl+n":
			s.cursor = min(len(s.hits)-1, s.cursor+1)
			return nil
		case "enter":
			if s.cursor < 0 || s.cursor >= len(s.hits) {
				return nil
			}
			h := s.hits[s.cursor]
			m.overlay = nil
			switch h.entity {
			case "customer":
				return m.push(customerScreen(m.client, h.id, h.title))
			case "project":
				return m.push(projectScreen(m.client, h.id, h.title))
			case "task":
				return m.push(taskScreen(m.client, h.id, h.title))
			}
			return nil
		}
	}
	before := s.input.Value()
	var cmd tea.Cmd
	s.input, cmd = s.input.Update(msg)
	if s.input.Value() == before {
		return cmd
	}
	// Wait for a pause in the typing before asking the server.
	m.searches++
	s.seq = m.searches
	seq := s.seq
	if len([]rune(strings.TrimSpace(s.input.Value()))) < 2 {
		s.hits, s.loading, s.err = nil, false, nil
	}
	return tea.Batch(cmd, tea.Tick(m.debounce, func(time.Time) tea.Msg { return searchTickMsg{seq} }))
}

func (s *searchOverlay) view(m *Model, width, height int) string {
	lines := []string{m.st.bold.Render("Search") + "  " + s.input.View(), ""}
	q := strings.TrimSpace(s.input.Value())
	switch {
	case s.err != nil:
		lines = append(lines, m.st.bad.Render(errText(s.err)))
	case len([]rune(q)) < 2:
		lines = append(lines, m.st.dim.Render("Type at least two characters."))
	case len(s.hits) == 0 && (s.loading || s.asked != q):
		lines = append(lines, m.st.dim.Render("Searching…"))
	case len(s.hits) == 0:
		lines = append(lines, m.st.dim.Render("Nothing matches “"+q+"”."))
	}
	inner := min(72, width) - 4
	first, end := window(s.cursor, len(s.hits), height-7)
	for i := first; i < end; i++ {
		h := s.hits[i]
		line := pad(h.entity, 9) + " " + h.title
		if h.subtitle != "" {
			line += "  " + h.subtitle
		}
		line = ansi.Truncate(line, inner, "…")
		if i == s.cursor {
			line = m.st.selected.Render(pad(line, inner))
		}
		lines = append(lines, line)
	}
	lines = append(lines, "", m.st.dim.Render("↑↓ choose · enter open · esc close"))
	return boxed(m, min(72, width), height, lines)
}

// ---- command list ----

type palette struct {
	input  textinput.Model
	cursor int
}

func newPalette() *palette {
	p := &palette{input: newInput("type to narrow")}
	p.input.Focus()
	return p
}

func (p *palette) matches(m *Model) []command {
	want := strings.ToLower(strings.TrimSpace(p.input.Value()))
	var out []command
	for _, c := range m.commands() {
		if strings.Contains(strings.ToLower(c.name), want) {
			out = append(out, c)
		}
	}
	return out
}

func (p *palette) update(m *Model, msg tea.Msg) tea.Cmd {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		matches := p.matches(m)
		switch key.String() {
		case "esc":
			m.overlay = nil
			return nil
		case "up", "ctrl+p":
			p.cursor = max(0, p.cursor-1)
			return nil
		case "down", "ctrl+n":
			p.cursor = min(len(matches)-1, p.cursor+1)
			return nil
		case "enter":
			if p.cursor < 0 || p.cursor >= len(matches) {
				return nil
			}
			m.overlay = nil
			return matches[p.cursor].run(m)
		}
	}
	var cmd tea.Cmd
	p.input, cmd = p.input.Update(msg)
	p.cursor = 0
	return cmd
}

func (p *palette) view(m *Model, width, height int) string {
	lines := []string{m.st.bold.Render("Commands") + "  " + p.input.View(), ""}
	inner := min(60, width) - 4
	matches := p.matches(m)
	first, end := window(p.cursor, len(matches), height-7)
	for i := first; i < end; i++ {
		c := matches[i]
		line := pad(c.name, inner-8) + pad(strings.Join(c.keys, " "), 8)
		if i == p.cursor {
			line = m.st.selected.Render(line)
		}
		lines = append(lines, line)
	}
	lines = append(lines, "", m.st.dim.Render("↑↓ choose · enter run · esc close"))
	return boxed(m, min(60, width), height, lines)
}

// ---- help ----

type help struct{}

func (help) update(m *Model, msg tea.Msg) tea.Cmd {
	if _, ok := msg.(tea.KeyPressMsg); ok {
		m.overlay = nil
	}
	return nil
}

var movementKeys = [][2]string{
	{"↑ ↓  j k", "move"},
	{"g  G", "first, last"},
	{"pgup pgdn", "a screen at a time"},
	{"enter  →  l", "open"},
	{"esc  ←  h", "back"},
	{"tab  shift+tab", "next, previous tab"},
}

func (help) view(m *Model, width, height int) string {
	lines := []string{m.st.bold.Render("Keys"), ""}
	for _, k := range movementKeys {
		lines = append(lines, m.st.key.Render(pad(k[0], 16))+" "+k[1])
	}
	lines = append(lines, "")
	lines = append(lines, m.st.key.Render(pad("1  2  3  4", 16))+" Home, Customers, Projects, Tasks")
	for _, c := range m.commands() {
		if strings.Contains("1234", c.keys[0]) || c.name == "Help" {
			continue
		}
		lines = append(lines, m.st.key.Render(pad(strings.Join(c.keys, "  "), 16))+" "+c.name)
	}
	lines = append(lines, m.st.dim.Render("Signed in to "+m.host), m.st.dim.Render("Any key closes this."))
	return boxed(m, min(60, width), height, lines)
}
