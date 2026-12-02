package tui

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/BeagleSoftwareUK/beagle-cli/internal/api"
	"github.com/BeagleSoftwareUK/beagle-cli/internal/output"
	"github.com/BeagleSoftwareUK/beagle-cli/internal/parse"
)

// str reads an optional string from the server, without control characters.
func str(s *string) string { return output.Clean(output.Str(s)) }

// screen is one place in the navigation stack: a list, or a record with a
// header and tabs of lists about it.
type screen struct {
	id    int
	title string
	// What the screen is about, known from the moment it is opened: "customer",
	// "project" or "task" and that record's id. Empty for a list.
	kind, about string
	// stale is set when something was written while this screen was underneath.
	stale bool
	panes []*pane
	tab   int

	// A record screen loads its record, then fill puts it on the screen.
	fetch  func(ctx context.Context) (any, error)
	fill   func(s *screen, record any)
	record any
	// card heads a record: its name, its state and the facts about it.
	card *card
	// hero puts the logo and a greeting above the list.
	hero    bool
	loading bool
	err     error
}

// recordMsg is a record screen's record arriving.
type recordMsg struct {
	screen int
	record any
	err    error
}

func (recordMsg) app() {}

func (s *screen) pane() *pane { return s.panes[s.tab] }

// start loads the record and the tab in view.
func (s *screen) start(ctx context.Context) tea.Cmd {
	cmds := []tea.Cmd{s.showTab(ctx)}
	if s.fetch != nil {
		s.loading = true
		id, fetch := s.id, s.fetch
		cmds = append(cmds, func() tea.Msg {
			record, err := fetch(ctx)
			return recordMsg{screen: id, record: record, err: err}
		})
	}
	return tea.Batch(cmds...)
}

// showTab loads the tab in view the first time it is shown.
func (s *screen) showTab(ctx context.Context) tea.Cmd {
	p := s.pane()
	if p.loaded || p.loading {
		return nil
	}
	return p.load(ctx, s.id, s.tab)
}

// reload fetches everything on the screen again, keeping the place in the
// list in view. Tabs not in view are emptied and load when next shown.
func (s *screen) reload(ctx context.Context) tea.Cmd {
	s.stale = false
	for i, p := range s.panes {
		if i != s.tab && p.fetch != nil {
			p.gen++
			p.rows, p.page, p.more, p.loaded, p.loading, p.err = nil, 0, false, false, false, nil
			p.cursor, p.top = 0, 0
		}
	}
	cmds := []tea.Cmd{s.pane().refresh(ctx, s.id, s.tab)}
	if s.fetch != nil {
		id, fetch := s.id, s.fetch
		cmds = append(cmds, func() tea.Msg {
			record, err := fetch(ctx)
			return recordMsg{screen: id, record: record, err: err}
		})
	}
	return tea.Batch(cmds...)
}

func (s *screen) receive(msg recordMsg) {
	s.loading = false
	if msg.err != nil {
		s.err = msg.err
		return
	}
	s.err, s.record = nil, msg.record
	if s.fill != nil {
		s.fill(s, msg.record)
	}
}

// ---- lists ----

func paged[T any](page api.Page[T], err error, each func(T) row) ([]row, bool, error) {
	if err != nil {
		return nil, false, err
	}
	rows := make([]row, 0, len(page.Data))
	for _, item := range page.Data {
		rows = append(rows, each(item))
	}
	return rows, page.Pagination != nil && page.Pagination.HasNextPage, nil
}

func listOptions(page int, search string, filters url.Values) api.ListOptions {
	if filters == nil {
		filters = url.Values{}
	}
	if search != "" {
		filters.Set("search", search)
	}
	return api.ListOptions{Page: page, PageSize: 50, Filters: filters}
}

func customerName(c api.Customer) string {
	if name := str(c.BusinessName); name != "" {
		return name
	}
	return str(c.Name)
}

func refName(r *api.Ref) string {
	if r == nil {
		return ""
	}
	return output.Clean(r.Name)
}

func customerRow(c api.Customer) row {
	phone := str(c.Telephone)
	if phone == "" {
		phone = str(c.Mobile)
	}
	return row{cells: []string{customerName(c), str(c.Email), phone, str(c.Postcode)}, data: c}
}

var customerCols = []column{{"CUSTOMER", 0}, {"EMAIL", 30}, {"PHONE", 16}, {"POSTCODE", 9}}

func customerCard(c api.Customer) card {
	out := card{
		title: customerName(c),
		fields: []detail{
			{"email", str(c.Email)},
			{"phone", str(c.Telephone)},
			{"mobile", str(c.Mobile)},
			{"web", str(c.Website)},
			{"address", joinNonEmpty(", ", oneLine(str(c.Address)), str(c.County), str(c.Postcode), str(c.Country))},
		},
	}
	if c.Active != nil {
		out.tag, out.tagTone = "Inactive", toneDim
		if *c.Active {
			out.tag, out.tagTone = "Active", toneGood
		}
	}
	return out
}

func glanceCustomer(r row) (card, bool) {
	c, ok := r.data.(api.Customer)
	return customerCard(c), ok
}

func contactName(k api.Contact) string {
	return strings.TrimSpace(str(k.FirstName) + " " + str(k.LastName))
}

func contactCard(k api.Contact) card {
	return card{
		title:    contactName(k),
		subtitle: joinNonEmpty(" · ", str(k.JobTitle), refName(k.Customer)),
		fields: []detail{
			{"email", str(k.PrimaryEmail)},
			{"phone", str(k.PrimaryPhone)},
			{"mobile", str(k.MobilePhone)},
		},
	}
}

func glanceContact(r row) (card, bool) {
	k, ok := r.data.(api.Contact)
	return contactCard(k), ok
}

func contactPhone(k api.Contact) string {
	if phone := str(k.PrimaryPhone); phone != "" {
		return phone
	}
	return str(k.MobilePhone)
}

var contactCols = []column{{"NAME", 0}, {"CUSTOMER", 26}, {"JOB TITLE", 22}, {"EMAIL", 30}, {"PHONE", 16}}

func contactRow(k api.Contact) row {
	return row{cells: []string{contactName(k), refName(k.Customer), str(k.JobTitle), str(k.PrimaryEmail), contactPhone(k)}, data: k}
}

// label is a status as the app writes it: "waiting_on_customer" is
// "Waiting on customer".
func label(status string) string {
	status = strings.ReplaceAll(output.Clean(status), "_", " ")
	if status == "" {
		return ""
	}
	return strings.ToUpper(status[:1]) + status[1:]
}

// projectState is where a project stands and the colour the app gives that.
func projectState(p api.Project) (string, tone) {
	if p.Blocked {
		return "Blocked", toneBad
	}
	switch p.Status {
	case "active":
		return "Active", toneGood
	case "planned":
		return "Planned", toneIndigo
	case "waiting_on_customer", "waiting_on_internal":
		return label(p.Status), toneWarn
	case "ready_to_invoice":
		return label(p.Status), toneInfo
	}
	return label(p.Status), toneDim
}

func projectOpen(p api.Project) bool { return p.Status != "completed" && p.Status != "cancelled" }

func projectRow(p api.Project) row {
	state, colour := projectState(p)
	r := row{
		cells: []string{str(p.Reference), p.Name, state, parse.ShowDate(str(p.TargetDate)), refName(p.Customer)},
		tones: []tone{toneDim, toneNone, colour},
		pill:  3,
		data:  p,
	}
	if projectOpen(p) {
		r.due, r.dueCol = str(p.TargetDate), 3
	}
	return r
}

// The customer is last: it is the first to go when the card is beside the list.
var projectCols = []column{{"REF", 9}, {"PROJECT", 0}, {"STATUS", 23}, {"TARGET", 10}, {"CUSTOMER", 24}}

func projectCard(p api.Project) card {
	state, colour := projectState(p)
	blocker, status := "", ""
	if p.Blocked {
		blocker, status = oneLine(str(p.BlockerReason)), label(p.Status)
	}
	return card{
		title:    output.Clean(p.Name),
		subtitle: joinNonEmpty(" · ", str(p.Reference), refName(p.Customer)),
		tag:      state,
		tagTone:  colour,
		due:      str(p.TargetDate),
		dueLabel: "target",
		dueOpen:  projectOpen(p),
		fields: []detail{
			{"status", status},
			{"owner", refName(p.Owner)},
			{"started", parse.ShowDate(str(p.StartDate))},
			{"waiting on", strings.ReplaceAll(oneLine(str(p.WaitingOn)), "_", " ")},
			{"blocked by", blocker},
			{"summary", oneLine(str(p.Summary))},
		},
	}
}

func glanceProject(r row) (card, bool) {
	p, ok := r.data.(api.Project)
	return projectCard(p), ok
}

// phaseState is a phase's status, its colour, and its sign in the row of
// phases under a project's name.
func phaseState(ph api.Phase) (state string, colour tone, mark string) {
	if ph.Blocked {
		return "Blocked", toneBad, "⊘"
	}
	switch ph.Status {
	case "completed":
		return "Completed", toneGood, "✓"
	case "active":
		return "Active", toneInfo, "●"
	case "skipped":
		return "Skipped", toneDim, "–"
	}
	return label(ph.Status), toneDim, "○"
}

// projectProgress is the lines under a project's facts: how many of its
// tasks and phases are done, and the phases in order.
func projectProgress(p api.Project, tasks *pane) func(st styles, width int) []string {
	return func(st styles, width int) []string {
		var bars []string
		if tasks.loaded && tasks.err == nil && len(tasks.rows) > 0 {
			done := 0
			for _, r := range tasks.rows {
				if t, ok := r.data.(api.Task); ok && taskDone(t) {
					done++
				}
			}
			of := fmt.Sprint(len(tasks.rows))
			if tasks.more {
				of += "+"
			}
			bars = append(bars, st.dim.Render("tasks ")+meter(st, done, len(tasks.rows), 14)+fmt.Sprintf(" %d/%s", done, of))
		}
		var steps []string
		done := 0
		for _, ph := range p.Phases {
			_, colour, mark := phaseState(ph)
			name := st.dim.Render(output.Clean(ph.Name))
			switch ph.Status {
			case "completed", "skipped":
				done++
			case "active":
				name = st.bold.Render(output.Clean(ph.Name))
			}
			steps = append(steps, st.tone(colour).Render(mark)+" "+name)
		}
		if len(steps) > 0 {
			bars = append(bars, st.dim.Render("phases ")+meter(st, done, len(steps), 14)+fmt.Sprintf(" %d/%d", done, len(steps)))
		}
		var lines []string
		if len(bars) > 0 {
			lines = append(lines, "", strings.Join(bars, "   "))
		}
		if len(steps) > 0 {
			lines = append(lines, strings.Join(steps, st.border.Render(" ── ")))
		}
		return lines
	}
}

func taskDone(t api.Task) bool {
	return (t.Completed != nil && *t.Completed) || str(t.Status) == "done"
}

// taskState is where a task stands, the colour the app's board gives that,
// and a sign for it.
func taskState(t api.Task) (state string, colour tone, mark string) {
	switch {
	case taskDone(t):
		return "Done", toneGood, "✓"
	case t.Blocked != nil && *t.Blocked:
		return "Blocked", toneBad, "⊘"
	}
	switch str(t.Status) {
	case "todo":
		return "To do", toneInfo, "○"
	case "in_progress":
		return "In progress", toneWarn, "◐"
	case "on_hold":
		return "On hold", toneOrange, "◑"
	case "recurring":
		return "Recurring", toneDim, "↻"
	}
	return label(str(t.Status)), toneDim, "◌"
}

// taskCells makes a task's row, with its number, status and due day in the
// columns given.
func taskCells(t api.Task, cells []string, number, status, due int) row {
	state, colour, _ := taskState(t)
	cells[status] = state
	r := row{cells: cells, tones: make([]tone, len(cells)), pill: status + 1, data: t}
	r.tones[number], r.tones[status] = toneDim, colour
	if !taskDone(t) {
		r.due, r.dueCol = str(t.DueDate), due
	}
	return r
}

func taskRow(t api.Task) row {
	return taskCells(t, []string{str(t.TaskNumber), str(t.Name), "", parse.ShowDate(str(t.DueDate)), refName(t.AssignedTo)}, 0, 2, 3)
}

var taskCols = []column{{"NO", 9}, {"TASK", 0}, {"STATUS", 13}, {"DUE", 10}, {"ASSIGNED", 18}}

// taskCard is a task at a glance. The description is left off the card that
// heads the task's own screen, where it is the body.
func taskCard(t api.Task, describe bool) card {
	state, colour, mark := taskState(t)
	c := card{
		title:    str(t.Name),
		subtitle: joinNonEmpty(" · ", str(t.TaskNumber), refName(t.Customer)),
		tag:      state,
		tagTone:  colour,
		mark:     mark,
		markTone: colour,
		due:      str(t.DueDate),
		dueLabel: "due",
		dueOpen:  !taskDone(t),
		fields:   []detail{{"assigned to", refName(t.AssignedTo)}},
	}
	if t.Blocked != nil && *t.Blocked && !taskDone(t) {
		c.fields = append(c.fields, detail{"status", label(str(t.Status))})
	}
	if t.Priority != nil && *t.Priority {
		c.fields = append(c.fields, detail{"priority", "▲ High"})
	}
	if describe {
		c.fields = append(c.fields, detail{"description", oneLine(str(t.Description))})
	}
	c.fields = append(c.fields, detail{"owner", refName(t.Owner)})
	return c
}

func glanceTask(r row) (card, bool) {
	t, ok := r.data.(api.Task)
	return taskCard(t, true), ok
}

func noteRow(n api.Note) row {
	when := parse.ShowDate(n.InsertedAt)
	return row{cells: []string{when, refName(n.CreatedBy), str(n.Content)}, data: n}
}

var noteCols = []column{{"DATE", 10}, {"BY", 18}, {"NOTE", 0}}

func homeScreen(c *api.Client) *screen {
	agenda := &pane{
		name: "My tasks",
		cols: []column{{"WHEN", 9}, {"NO", 9}, {"TASK", 0}, {"DUE", 10}, {"STATUS", 13}}, glance: glanceTask,
		fetch: func(ctx context.Context, _ int, _ string) ([]row, bool, error) {
			a, err := c.Agenda(ctx)
			if err != nil {
				return nil, false, err
			}
			var rows []row
			add := func(when string, colour tone, tasks []api.Task) {
				for _, t := range tasks {
					r := taskCells(t, []string{when, str(t.TaskNumber), str(t.Name), parse.ShowDate(str(t.DueDate)), ""}, 1, 4, 3)
					r.tones[0] = colour
					rows = append(rows, r)
				}
			}
			add("Overdue", toneBad, a.Overdue)
			add("Today", toneWarn, a.DueToday)
			add("Soon", toneDim, a.Upcoming)
			return rows, false, nil
		},
	}
	return &screen{title: "Home", hero: true, panes: []*pane{agenda}}
}

func customersScreen(c *api.Client) *screen {
	return &screen{title: "Customers", panes: []*pane{{
		name: "Customers", cols: customerCols, serverSearch: true, faces: true, glance: glanceCustomer,
		fetch: func(ctx context.Context, page int, search string) ([]row, bool, error) {
			got, err := c.Customers(ctx, listOptions(page, search, nil))
			return paged(got, err, customerRow)
		},
	}}}
}

func contactsScreen(c *api.Client) *screen {
	return &screen{title: "Contacts", panes: []*pane{{
		name: "Contacts", cols: contactCols, serverSearch: true, faces: true, glance: glanceContact,
		fetch: func(ctx context.Context, page int, search string) ([]row, bool, error) {
			got, err := c.Contacts(ctx, listOptions(page, search, nil))
			return paged(got, err, contactRow)
		},
	}}}
}

func projectsScreen(c *api.Client) *screen {
	return &screen{title: "Projects", panes: []*pane{{
		name: "Projects", cols: projectCols, serverSearch: true, glance: glanceProject,
		fetch: func(ctx context.Context, page int, search string) ([]row, bool, error) {
			got, err := c.Projects(ctx, listOptions(page, search, nil))
			return paged(got, err, projectRow)
		},
	}}}
}

func tasksScreen(c *api.Client) *screen {
	return &screen{title: "Tasks", panes: []*pane{{
		name: "Tasks", cols: taskCols, glance: glanceTask,
		fetch: func(ctx context.Context, page int, _ string) ([]row, bool, error) {
			got, err := c.Tasks(ctx, listOptions(page, "", nil))
			return paged(got, err, taskRow)
		},
	}}}
}

// ---- records ----

func notesPane(c *api.Client, kind, id string) *pane {
	return &pane{name: "Notes", cols: noteCols,
		fetch: func(ctx context.Context, _ int, _ string) ([]row, bool, error) {
			got, err := c.Notes(ctx, kind, id)
			return paged(got, err, noteRow)
		}}
}

func customerScreen(c *api.Client, id, title string) *screen {
	only := func() url.Values { return url.Values{"customer_id": {id}} }
	return &screen{
		title: output.Clean(title), kind: "customer", about: id,
		fetch: func(ctx context.Context) (any, error) { return c.Customer(ctx, id) },
		fill: func(s *screen, record any) {
			cust := record.(api.Customer)
			s.title = customerName(cust)
			face := customerCard(cust)
			s.card = &face
		},
		panes: []*pane{
			{name: "Contacts", cols: []column{{"NAME", 0}, {"JOB TITLE", 24}, {"EMAIL", 30}, {"PHONE", 16}},
				faces: true, glance: glanceContact,
				fetch: func(ctx context.Context, _ int, _ string) ([]row, bool, error) {
					got, err := c.CustomerContacts(ctx, id)
					return paged(got, err, func(k api.Contact) row {
						return row{cells: []string{contactName(k), str(k.JobTitle), str(k.PrimaryEmail), contactPhone(k)}, data: k}
					})
				}},
			{name: "Projects", cols: projectCols, glance: glanceProject,
				fetch: func(ctx context.Context, page int, _ string) ([]row, bool, error) {
					got, err := c.Projects(ctx, listOptions(page, "", only()))
					return paged(got, err, projectRow)
				}},
			{name: "Tasks", cols: taskCols, glance: glanceTask,
				fetch: func(ctx context.Context, page int, _ string) ([]row, bool, error) {
					got, err := c.Tasks(ctx, listOptions(page, "", only()))
					return paged(got, err, taskRow)
				}},
			notesPane(c, "customer", id),
		},
	}
}

// contactScreen is one person, from what the list already holds. Enter on
// the customer line goes to the customer.
func contactScreen(k api.Contact) *screen {
	details := &pane{name: "Details", cols: []column{{"DETAIL", 10}, {"", 0}}, loaded: true}
	add := func(label, value string, data any) {
		if value != "" {
			details.rows = append(details.rows, row{cells: []string{label, value}, data: data})
		}
	}
	add("Email", str(k.PrimaryEmail), nil)
	add("Phone", str(k.PrimaryPhone), nil)
	add("Mobile", str(k.MobilePhone), nil)
	add("Job title", str(k.JobTitle), nil)
	if k.Customer != nil && k.Customer.ID != "" {
		name := k.Customer.Name
		add("Customer", refName(k.Customer), api.Customer{ID: k.Customer.ID, BusinessName: &name})
	}
	face := contactCard(k)
	return &screen{title: face.title, card: &face, panes: []*pane{details}}
}

func projectScreen(c *api.Client, id, title string) *screen {
	phases := &pane{name: "Phases", cols: []column{{"PHASE", 0}, {"STATUS", 13}, {"TARGET", 10}}, loaded: true}
	tasks := &pane{name: "Tasks", cols: taskCols, glance: glanceTask,
		fetch: func(ctx context.Context, _ int, _ string) ([]row, bool, error) {
			got, err := c.ProjectTasks(ctx, id)
			return paged(got, err, taskRow)
		}}
	return &screen{
		title: output.Clean(title), kind: "project", about: id,
		fetch: func(ctx context.Context) (any, error) { return c.Project(ctx, id) },
		fill: func(s *screen, record any) {
			p := record.(api.Project)
			s.title = joinNonEmpty(" ", str(p.Reference), p.Name)
			face := projectCard(p)
			face.extra = projectProgress(p, tasks)
			s.card = &face
			phases.rows = nil
			for _, ph := range p.Phases {
				state, colour, _ := phaseState(ph)
				r := row{cells: []string{ph.Name, state, parse.ShowDate(str(ph.TargetDate))}, tones: []tone{toneNone, colour}, pill: 2, data: ph}
				if ph.Status == "planned" || ph.Status == "active" {
					r.due, r.dueCol = str(ph.TargetDate), 2
				}
				phases.rows = append(phases.rows, r)
			}
		},
		panes: []*pane{
			tasks,
			phases,
			notesPane(c, "project", id),
			{name: "Time", cols: []column{{"DATE", 10}, {"TIME", 7}, {"WHO", 18}, {"TASK", 24}, {"NOTE", 0}},
				fetch: func(ctx context.Context, _ int, _ string) ([]row, bool, error) {
					got, err := c.ProjectTimeEntries(ctx, id, 100)
					return paged(got, err, func(e api.TimeEntry) row {
						task := ""
						if e.Task != nil {
							task = str(e.Task.Name)
						}
						return row{cells: []string{parse.ShowDate(e.EntryDate), parse.FormatMinutes(e.Minutes), refName(e.Beagle), task, str(e.Note)}, data: e}
					})
				}},
		},
	}
}

func taskScreen(c *api.Client, id, title string) *screen {
	body := &pane{name: "Description", cols: []column{{"DESCRIPTION", 0}}, loaded: true}
	return &screen{
		title: output.Clean(title), kind: "task", about: id,
		fetch: func(ctx context.Context) (any, error) { return c.Task(ctx, id) },
		fill: func(s *screen, record any) {
			t := record.(api.Task)
			s.title = joinNonEmpty(" ", str(t.TaskNumber), str(t.Name))
			face := taskCard(t, false)
			s.card = &face
			body.rows = textRows(str(t.Description))
		},
		panes: []*pane{body},
	}
}

// textScreen shows a long piece of text, such as one note in full.
func textScreen(title, text string) *screen {
	return &screen{title: title, panes: []*pane{{name: title, cols: []column{{strings.ToUpper(title), 0}}, loaded: true, rows: textRows(text)}}}
}

func textRows(text string) []row {
	var rows []row
	for _, paragraph := range strings.Split(strings.TrimSpace(output.Clean(text)), "\n") {
		// Wrapped here, to a width any terminal this is usable in has.
		for _, line := range strings.Split(ansi.Wordwrap(paragraph, 76, ""), "\n") {
			rows = append(rows, row{cells: []string{line}, keepSpaces: true})
		}
	}
	return rows
}

func joinNonEmpty(sep string, parts ...string) string {
	var kept []string
	for _, p := range parts {
		if p = output.Clean(p); strings.TrimSpace(p) != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, sep)
}

// open is the screen Enter leads to from a row, or nil.
func open(c *api.Client, data any) *screen {
	switch v := data.(type) {
	case api.Customer:
		return customerScreen(c, v.ID, customerName(v))
	case api.Contact:
		return contactScreen(v)
	case api.Project:
		return projectScreen(c, v.ID, joinNonEmpty(" ", str(v.Reference), v.Name))
	case api.Task:
		return taskScreen(c, v.ID, joinNonEmpty(" ", str(v.TaskNumber), str(v.Name)))
	case api.Note:
		return textScreen("Note", str(v.Content))
	}
	return nil
}
