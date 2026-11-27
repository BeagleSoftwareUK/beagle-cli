// Package tui is `beagle tui`: Beagle CRM as a full-screen terminal program.
package tui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"

	"github.com/BeagleSoftwareUK/beagle-cli/internal/api"
	"github.com/BeagleSoftwareUK/beagle-cli/internal/output"
)

// Model is the whole program: a stack of screens, at most one overlay on
// top, and the lines around them.
type Model struct {
	ctx    context.Context
	client *api.Client
	host   string
	me     api.Me

	st styles
	// band is the looks for text on the navy header band and the rail, which
	// are dark whatever the terminal's background is.
	band   styles
	width  int
	height int

	stack   []*screen
	nextID  int
	overlay overlay

	// filter is the line typed after `f`, narrowing the list in view.
	filtering bool
	filter    textinput.Model

	// searches numbers every search request, across overlays, so an answer to
	// an old one is never taken for the current one.
	searches int

	notice    string
	noticeBad bool
	offline   bool

	// Replaced in tests.
	now       func() time.Time
	debounce  time.Duration
	runEditor func(path string, done func(error) tea.Msg) tea.Cmd
}

// New builds the program for a signed-in client.
func New(ctx context.Context, client *api.Client, host string, me api.Me) *Model {
	m := &Model{
		ctx: ctx, client: client, host: host, me: me,
		st: newStyles(true), band: newStyles(true), width: 100, height: 30,
		now: time.Now, debounce: 250 * time.Millisecond,
		runEditor: func(path string, done func(error) tea.Msg) tea.Cmd {
			return tea.ExecProcess(editorCommand(path), done)
		},
	}
	m.filter = newInput("")
	m.stack = []*screen{m.adopt(homeScreen(client))}
	return m
}

// Run shows the program until the person quits.
func Run(ctx context.Context, client *api.Client, host string, me api.Me) error {
	_, err := tea.NewProgram(New(ctx, client, host, me), tea.WithContext(ctx)).Run()
	if errors.Is(err, tea.ErrProgramKilled) && ctx.Err() != nil {
		return nil // Ctrl-C from outside
	}
	return err
}

// HasTerminal reports whether there is a terminal to draw on and read keys from.
func HasTerminal() bool {
	return term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd())
}

func (m *Model) adopt(s *screen) *screen {
	m.nextID++
	s.id = m.nextID
	return s
}

func (m *Model) top() *screen { return m.stack[len(m.stack)-1] }

// push opens a screen on top of the current one.
func (m *Model) push(s *screen) tea.Cmd {
	m.stack = append(m.stack, m.adopt(s))
	m.endFilter()
	return s.start(m.ctx)
}

// root replaces the whole stack with one of the top-level lists.
func (m *Model) root(s *screen) tea.Cmd {
	m.stack = []*screen{m.adopt(s)}
	m.endFilter()
	return s.start(m.ctx)
}

func (m *Model) endFilter() {
	m.filtering = false
	m.filter.Blur()
}

func (m *Model) say(text string)  { m.notice, m.noticeBad = text, false }
func (m *Model) warn(text string) { m.notice, m.noticeBad = text, true }

// Init implements tea.Model.
func (m *Model) Init() tea.Cmd {
	return tea.Batch(tea.RequestBackgroundColor, m.top().start(m.ctx))
}

// appMsg marks the messages this package sends itself.
type appMsg interface{ app() }

// doneMsg ends a write: text to show, or the error. form is the form that
// sent it, or nil for a write made straight from a key.
type doneMsg struct {
	text string
	err  error
	form *form
}

// A filter over rows held here pulls in at most this many pages of 50.
const maxFilterPages = 20

func (doneMsg) app() {}

// Update implements tea.Model.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil
	case tea.BackgroundColorMsg:
		m.st = newStyles(msg.IsDark())
		return m, nil
	case paneMsg:
		m.noteConnection(msg.err)
		var cmd tea.Cmd
		for _, s := range m.stack {
			if s.id != msg.screen || msg.pane >= len(s.panes) {
				continue
			}
			p := s.panes[msg.pane]
			if err := p.receive(msg); err != nil {
				m.warn(errText(err)) // the rows already there stay on screen
			}
			// A filter over rows held here needs all of them: keep fetching.
			if !p.serverSearch && p.filter != "" && p.more && p.page < maxFilterPages {
				cmd = p.load(m.ctx, s.id, msg.pane)
			}
		}
		return m, cmd
	case recordMsg:
		m.noteConnection(msg.err)
		for _, s := range m.stack {
			if s.id == msg.screen {
				s.receive(msg)
			}
		}
		return m, nil
	case doneMsg:
		return m, m.finish(msg)
	case editedMsg:
		return m, m.edited(msg)
	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			return m, tea.Quit
		}
		if m.overlay != nil {
			return m, m.overlay.update(m, msg)
		}
		if m.filtering {
			return m, m.filterKey(msg)
		}
		return m, m.key(msg)
	}
	// Anything else (a paste, a search answer) belongs to whatever has the keys.
	if m.overlay != nil {
		return m, m.overlay.update(m, msg)
	}
	if m.filtering {
		var cmd tea.Cmd
		m.filter, cmd = m.filter.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m *Model) noteConnection(err error) {
	var network *api.NetworkError
	switch {
	case err == nil:
		m.offline = false
	case errors.As(err, &network):
		m.offline = true
	}
}

// finish handles the end of a write.
func (m *Model) finish(msg doneMsg) tea.Cmd {
	m.noteConnection(msg.err)
	// Only the form that sent this is closed or told of the error. Another
	// form opened since is left alone.
	f := msg.form
	inForm := f != nil && m.overlay == overlay(f)
	if f != nil {
		f.busy = false
	}
	if msg.err == nil {
		if inForm {
			m.overlay = nil
		}
		m.say(msg.text)
		// The screens underneath show the old state until they are seen again.
		for _, s := range m.stack[:len(m.stack)-1] {
			s.stale = true
		}
		return m.top().reload(m.ctx)
	}
	var apiErr *api.Error
	if errors.As(msg.err, &apiErr) && apiErr.Status == http.StatusConflict {
		// Someone changed it first. Show what is there now.
		if inForm {
			m.overlay = nil
		}
		m.warn("That was changed by someone else just now. Showing it as it stands; try again if it still applies.")
		return m.top().reload(m.ctx)
	}
	if inForm {
		f.err = errText(msg.err)
		return nil
	}
	m.warn(errText(msg.err))
	return nil
}

// ---- keys ----

func (m *Model) key(msg tea.KeyPressMsg) tea.Cmd {
	s := m.top()
	p := s.pane()
	m.notice = ""
	key := msg.String()
	switch key {
	case "up", "k":
		return m.moved(p.move(-1))
	case "down", "j":
		return m.moved(p.move(1))
	case "pgup", "ctrl+u":
		return m.moved(p.move(-m.rowsShown()))
	case "pgdown", "ctrl+d", "space":
		return m.moved(p.move(m.rowsShown()))
	case "g", "home":
		return m.moved(p.move(-len(p.rows)))
	case "G", "end":
		return m.moved(p.move(len(p.rows)))
	case "enter", "right", "l":
		if r, ok := p.selected(); ok {
			if next := open(m.client, r.data); next != nil {
				return m.push(next)
			}
		}
		return nil
	case "esc", "left", "h", "backspace":
		if p.filter != "" {
			return m.setFilter("")
		}
		if len(m.stack) > 1 {
			m.stack = m.stack[:len(m.stack)-1]
			if back := m.top(); back.stale {
				return back.reload(m.ctx)
			}
		}
		return nil
	case "tab", "]":
		s.tab = (s.tab + 1) % len(s.panes)
		return s.showTab(m.ctx)
	case "shift+tab", "[":
		s.tab = (s.tab + len(s.panes) - 1) % len(s.panes)
		return s.showTab(m.ctx)
	}
	for _, c := range m.commands() {
		for _, k := range c.keys {
			if k == key {
				return c.run(m)
			}
		}
	}
	return nil
}

func (m *Model) moved(wantMore bool) tea.Cmd {
	if !wantMore {
		return nil
	}
	s := m.top()
	return s.pane().load(m.ctx, s.id, s.tab)
}

func (m *Model) filterKey(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case "esc":
		m.endFilter()
		return m.setFilter("")
	case "enter":
		m.endFilter()
		return m.setFilter(strings.TrimSpace(m.filter.Value()))
	}
	var cmd tea.Cmd
	m.filter, cmd = m.filter.Update(msg)
	if p := m.top().pane(); !p.serverSearch {
		// Rows already here are narrowed as the text is typed.
		p.filter, p.cursor, p.top = strings.TrimSpace(m.filter.Value()), 0, 0
	}
	return cmd
}

func (m *Model) setFilter(text string) tea.Cmd {
	s := m.top()
	p := s.pane()
	changed := p.filter != text
	p.filter, p.cursor, p.top = text, 0, 0
	if p.serverSearch && changed {
		return p.reload(m.ctx, s.id, s.tab)
	}
	if text != "" && p.more {
		return p.load(m.ctx, s.id, s.tab) // the rest follow as each page lands
	}
	return nil
}

// command is something the person can do from anywhere: by its key, or by
// name from the command list. The help is printed from the same table.
type command struct {
	name string
	keys []string
	run  func(m *Model) tea.Cmd
}

func (m *Model) commands() []command {
	return []command{
		{"Home: my tasks", []string{"1"}, func(m *Model) tea.Cmd { return m.root(homeScreen(m.client)) }},
		{"Customers", []string{"2"}, func(m *Model) tea.Cmd { return m.root(customersScreen(m.client)) }},
		{"Projects", []string{"3"}, func(m *Model) tea.Cmd { return m.root(projectsScreen(m.client)) }},
		{"Tasks", []string{"4"}, func(m *Model) tea.Cmd { return m.root(tasksScreen(m.client)) }},
		{"Contacts", []string{"5"}, func(m *Model) tea.Cmd { return m.root(contactsScreen(m.client)) }},
		{"Search everything", []string{"/"}, func(m *Model) tea.Cmd { m.overlay = newSearch(); return nil }},
		{"Filter this list", []string{"f"}, (*Model).startFilter},
		{"New task", []string{"n"}, (*Model).newTask},
		{"Complete or reopen task", []string{"x"}, (*Model).toggleTask},
		{"Add note", []string{"a"}, (*Model).addNote},
		{"Add note in your editor", []string{"e"}, (*Model).editNote},
		{"Log time", []string{"t"}, (*Model).logTime},
		{"Refresh", []string{"r"}, func(m *Model) tea.Cmd { return m.top().reload(m.ctx) }},
		{"Commands", []string{":", "ctrl+k"}, func(m *Model) tea.Cmd { m.overlay = newPalette(); return nil }},
		{"Help", []string{"?"}, func(m *Model) tea.Cmd { m.overlay = help{}; return nil }},
		{"Quit", []string{"q"}, func(*Model) tea.Cmd { return tea.Quit }},
	}
}

func (m *Model) startFilter() tea.Cmd {
	m.filtering = true
	m.filter.SetValue(m.top().pane().filter)
	m.filter.CursorEnd()
	return m.filter.Focus()
}

// ---- view ----

// View implements tea.Model.
func (m *Model) View() tea.View {
	view := tea.NewView(m.render())
	view.AltScreen = true
	view.WindowTitle = "beagle"
	return view
}

// chrome is the lines that are not the list: the two at the top and the two
// at the bottom.
const chrome = 4

// railWidth is the navigation down the left side, as the app has it.
const railWidth = 15

// railed reports whether the window has room for the rail.
func (m *Model) railed() bool { return m.width >= 100 && m.height >= 14 }

// contentWidth is the width of everything to the right of the rail.
func (m *Model) contentWidth() int {
	width := max(40, m.width)
	if m.railed() {
		width -= railWidth + 1
	}
	return width
}

// railLine is line i of the rail, counted from the line under the top bar.
func (m *Model) railLine(i int) string {
	names := []string{"Home", "Customers", "Projects", "Tasks", "Contacts"}
	// A line between the items when the window is tall enough for it.
	step := 1
	if m.height >= 2*len(names)+8 {
		step = 2
	}
	item := (i - 1) / step
	if i < 1 || (i-1)%step != 0 || item >= len(names) {
		return onBand("", railWidth)
	}
	text := fmt.Sprintf(" %d %s", item+1, names[item])
	if m.stack[0].title == names[item] {
		return onBand(" "+m.band.tabOn.Padding(0).Render(pad(text, railWidth-2)), railWidth)
	}
	return onBand(" "+m.band.dim.Render(text), railWidth)
}

func (m *Model) headLines() []string {
	s, width, b := m.top(), m.contentWidth(), m.band
	banded := func(lines []string, roomy bool) []string {
		var out []string
		if roomy {
			out = append(out, onBand("", width))
		}
		for _, line := range lines {
			out = append(out, onBand("  "+line, width))
		}
		if roomy {
			out = append(out, onBand("", width))
		}
		return append(out, "")
	}
	var lines []string
	if s.err != nil {
		lines = append(lines, m.st.bad.Render(errText(s.err)), "")
	} else if s.card != nil && m.height >= 20 {
		lines = banded(s.card.wide(b, width-2, m.height >= 28), m.height >= 28)
	} else if s.card != nil {
		lines = banded([]string{b.bold.Render(s.card.title) + "  " + s.card.tagText(b)}, false)
	} else if s.hero && m.height >= 24 && width >= 64 {
		lines = banded(m.heroLines(), false)
	} else if len(m.stack) == 1 && m.height >= 20 {
		lines = banded(m.listHero(width-4), false)
	} else if s.loading {
		lines = append(lines, m.st.dim.Render("Loading…"), "")
	}
	if len(s.panes) > 1 {
		tabs := make([]string, len(s.panes))
		for i, p := range s.panes {
			label := p.name
			if p.loaded && p.err == nil {
				// How many, once known: "Contacts 3", or "Tasks 50+".
				label += fmt.Sprintf(" %d", len(p.rows))
				if p.more {
					label += "+"
				}
			}
			if i == s.tab {
				tabs[i] = m.st.tabOn.Render(label)
			} else {
				tabs[i] = m.st.tabOff.Render(label)
			}
		}
		lines = append(lines, strings.Join(tabs, " "))
	}
	return lines
}

// listHero heads a list the way the app heads a page: its name in small
// spaced capitals, the organisation, how many there are, and the main action.
func (m *Model) listHero(width int) []string {
	s, b := m.top(), m.band
	p := s.pane()
	org := "Beagle CRM"
	if m.me.Organisation != nil {
		org = output.Clean(m.me.Organisation.Name)
	}
	title := b.bold.Render(org)
	actions := b.button.Render("+ New task  n") + " " + b.chipOff.Render("Search  /")
	if gap := width - ansi.StringWidth(title) - ansi.StringWidth(actions); gap >= 2 {
		title += strings.Repeat(" ", gap) + actions
	}
	var chips []string
	switch {
	case p.err != nil:
	case p.loaded:
		count := fmt.Sprint(len(p.rows))
		if p.more {
			count += "+"
		}
		chips = append(chips, b.chipOff.Render(count+" "+strings.ToLower(p.name)))
	default:
		chips = append(chips, b.chipOff.Render("Loading…"))
	}
	if p.filter != "" {
		chips = append(chips, b.chipOff.Render("Matching “"+p.filter+"”"))
	}
	return []string{b.cursor.Render(spaced(s.title)), title, strings.Join(chips, " ")}
}

// heroLines is the logo with a greeting and the day's count beside it.
func (m *Model) heroLines() []string {
	b := m.band
	name := m.me.Beagle.Name
	if first := strings.Fields(name); len(first) > 0 {
		name = first[0]
	}
	greeting := "Good evening"
	switch hour := m.now().Hour(); {
	case hour < 12:
		greeting = "Good morning"
	case hour < 18:
		greeting = "Good afternoon"
	}
	if name != "" {
		greeting += ", " + output.Clean(name)
	}
	where := strings.TrimPrefix(strings.TrimPrefix(m.host, "https://"), "http://")
	if m.me.Organisation != nil {
		where = joinNonEmpty(" · ", m.me.Organisation.Name, where)
	}

	p := m.top().panes[0]
	count := map[string]int{}
	for _, r := range p.rows {
		if len(r.cells) > 0 {
			count[r.cells[0]]++
		}
	}
	day := b.dim.Render("Loading your tasks…")
	switch {
	case p.err != nil:
		day = ""
	case p.loaded && len(p.rows) == 0:
		day = b.good.Render("Nothing due. Enjoy it.")
	case p.loaded:
		day = strings.Join([]string{
			b.chip(toneBad).Render(fmt.Sprintf(" %d overdue ", count["Overdue"])),
			b.chip(toneWarn).Render(fmt.Sprintf(" %d due today ", count["Today"])),
			b.chipOff.Render(fmt.Sprintf("%d coming up", count["Soon"])),
		}, " ")
	}

	beside := []string{"", b.cursor.Render(spaced("Beagle CRM")), b.bold.Render(greeting), b.dim.Render(where), "", day, ""}
	lines := make([]string, len(logo))
	for i, mark := range logo {
		lines[i] = b.brand.Render(pad(mark, logoWidth)) + "   " + beside[i]
	}
	return lines
}

func (m *Model) bodyHeight() int {
	return max(3, m.height-chrome-len(m.headLines()))
}

// rowsShown is how many rows of the list fit, under its column titles.
func (m *Model) rowsShown() int { return max(1, m.bodyHeight()-1) }

func (m *Model) render() string {
	m.st.today = m.now().Format(time.DateOnly)
	m.band.today = m.st.today
	b := m.band
	full, width := max(40, m.width), m.contentWidth()
	who := m.me.Beagle.Name
	if who == "" {
		who = m.me.Beagle.Email
	}
	left := " " + b.brand.Render("Beagle")
	if m.me.Organisation != nil {
		left += "  " + b.bold.Render(m.me.Organisation.Name)
	}
	left += b.dim.Render("  " + who)
	// The four lists, with the one the stack starts from marked.
	var nav []string
	for i, name := range []string{"Home", "Customers", "Projects", "Tasks", "Contacts"} {
		label := fmt.Sprintf("%d %s", i+1, name)
		if m.stack[0].title == name {
			nav = append(nav, b.brand.Render(label))
		} else {
			nav = append(nav, b.dim.Render(label))
		}
	}
	right := strings.Join(nav, "  ") + " "
	if m.railed() {
		// The lists are down the side, so the bar has room for the two keys
		// that work everywhere.
		right = b.chipOff.Render("Search  /") + " " + b.chipOff.Render("Help  ?") + " "
	}
	if ansi.StringWidth(left)+ansi.StringWidth(right)+2 > full {
		right = ""
	}
	if m.offline {
		right = b.bad.Render("cannot reach the server") + " "
	}
	gap := max(1, full-ansi.StringWidth(left)-ansi.StringWidth(right))
	bar := onBand(left+strings.Repeat(" ", gap)+right, full)
	var lines []string

	titles := make([]string, len(m.stack))
	for i, s := range m.stack {
		titles[i] = s.title
	}
	lines = append(lines, m.st.crumbs.Render(ansi.Truncate(strings.Join(titles, " › "), width, "…")))

	body := max(3, m.height-chrome)
	if m.overlay != nil {
		lines = append(lines, fit(m.overlay.view(m, width, body), body)...)
	} else {
		head := m.headLines()
		for _, line := range head {
			lines = append(lines, ansi.Truncate(line, width, "…"))
		}
		p, height := m.top().pane(), max(3, body-len(head))
		// Beside a list of people or companies, the one under the cursor.
		const side = 38
		var glance []string
		if r, ok := p.selected(); ok && p.glance != nil && width >= 96 {
			if c, ok := p.glance(r); ok {
				glance = c.tall(m.st, side, height)
			}
		}
		if glance == nil {
			lines = append(lines, strings.Split(p.view(m.st, width, height), "\n")...)
		} else {
			list := width - side - 2
			for i, line := range strings.Split(p.view(m.st, list, height), "\n") {
				lines = append(lines, pad(line, list)+"  "+glance[i])
			}
		}
	}

	switch {
	case m.filtering:
		lines = append(lines, m.st.key.Render("Filter ")+m.filter.View())
	case m.notice != "" && m.noticeBad:
		lines = append(lines, m.st.bad.Render(ansi.Truncate(m.notice, width, "…")))
	case m.notice != "":
		lines = append(lines, m.st.good.Render(ansi.Truncate(m.notice, width, "…")))
	case m.top().pane().filter != "":
		lines = append(lines, m.st.dim.Render("Filtered by “"+m.top().pane().filter+"” · esc clears"))
	default:
		lines = append(lines, "")
	}
	lines = append(lines, m.st.dim.Render(ansi.Truncate(m.hints(), width, "…")))
	if m.railed() {
		for i, line := range lines {
			lines[i] = m.railLine(i) + " " + line
		}
	}
	return bar + "\n" + strings.Join(lines, "\n")
}

// fit makes text exactly height lines.
func fit(text string, height int) []string {
	lines := strings.Split(text, "\n")
	for len(lines) < height {
		lines = append(lines, "")
	}
	return lines[:height]
}

func (m *Model) hints() string {
	if m.overlay != nil {
		return "ctrl+c quit"
	}
	if m.filtering {
		return "enter apply · esc clear"
	}
	hints := []string{"↑↓ move", "enter open"}
	if len(m.stack) > 1 {
		hints = append(hints, "esc back")
	}
	if len(m.top().panes) > 1 {
		hints = append(hints, "tab next tab")
	}
	t := m.target()
	if t.task != nil {
		hints = append(hints, "x done/reopen")
	}
	if t.noteKind != "" {
		hints = append(hints, "a note")
	}
	if t.projectID != "" {
		hints = append(hints, "t time")
	}
	return strings.Join(append(hints, "n new task", "/ search", "? help", "q quit"), " · ")
}

// errText says what went wrong in words for a person.
func errText(err error) string {
	var apiErr *api.Error
	var network *api.NetworkError
	switch {
	case errors.Is(err, api.ErrSignedOut), errors.Is(err, api.ErrSessionEnded):
		return "Your session has ended. Quit (q) and run `beagle login`."
	case errors.As(err, &network):
		return "Cannot reach the server. Press r to try again."
	case errors.As(err, &apiErr):
		switch apiErr.Status {
		case http.StatusUnauthorized:
			return "Your session has ended. Quit (q) and run `beagle login`."
		case http.StatusForbidden:
			return "You are not allowed to do that here."
		case http.StatusNotFound:
			return "That is not there any more, or you cannot see it."
		case http.StatusTooManyRequests:
			return "Too many requests. Wait a moment and press r."
		case http.StatusUnprocessableEntity:
			if len(apiErr.Fields) > 0 {
				names := make([]string, 0, len(apiErr.Fields))
				for name := range apiErr.Fields {
					names = append(names, name)
				}
				sort.Strings(names)
				parts := make([]string, 0, len(names))
				for _, name := range names {
					parts = append(parts, strings.ReplaceAll(name, "_", " ")+" "+strings.Join(apiErr.Fields[name], ", "))
				}
				return "Not saved: " + strings.Join(parts, "; ") + "."
			}
		}
		return fmt.Sprintf("The server said no: %s.", err)
	}
	return err.Error()
}

func editorCommand(path string) *exec.Cmd {
	editor := strings.TrimSpace(os.Getenv("VISUAL"))
	if editor == "" {
		editor = strings.TrimSpace(os.Getenv("EDITOR"))
	}
	if runtime.GOOS == "windows" {
		if editor == "" {
			editor = "notepad"
		}
		parts := strings.Fields(editor)
		return exec.Command(parts[0], append(parts[1:], path)...)
	}
	if editor == "" {
		editor = "vi"
	}
	// Through the shell, as git does, so that EDITOR may carry arguments
	// ("code --wait") or a quoted path with spaces in it.
	return exec.Command("sh", "-c", editor+` "$1"`, "sh", path)
}
