package tui

import (
	"context"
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
	head   []string
	// card replaces head for a record that has a face: a customer, a contact.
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
		out.tag, out.tagGood = "Inactive", *c.Active
		if *c.Active {
			out.tag = "Active"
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

func projectRow(p api.Project) row {
	status := strings.ReplaceAll(p.Status, "_", " ")
	if p.Blocked {
		status += " (blocked)"
	}
	return row{cells: []string{str(p.Reference), p.Name, refName(p.Customer), status, parse.ShowDate(str(p.TargetDate))}, data: p}
}

var projectCols = []column{{"REF", 9}, {"PROJECT", 0}, {"CUSTOMER", 24}, {"STATUS", 22}, {"TARGET", 10}}

func taskRow(t api.Task) row {
	return row{cells: []string{str(t.TaskNumber), str(t.Name), taskStatus(t), parse.ShowDate(str(t.DueDate)), refName(t.AssignedTo)}, data: t}
}

func taskStatus(t api.Task) string {
	status := strings.ReplaceAll(str(t.Status), "_", " ")
	if t.Blocked != nil && *t.Blocked {
		status += " (blocked)"
	}
	return status
}

var taskCols = []column{{"NO", 9}, {"TASK", 0}, {"STATUS", 16}, {"DUE", 10}, {"ASSIGNED", 18}}

func noteRow(n api.Note) row {
	when := parse.ShowDate(n.InsertedAt)
	return row{cells: []string{when, refName(n.CreatedBy), str(n.Content)}, data: n}
}

var noteCols = []column{{"DATE", 10}, {"BY", 18}, {"NOTE", 0}}

func homeScreen(c *api.Client) *screen {
	agenda := &pane{
		name: "My tasks",
		cols: []column{{"WHEN", 9}, {"NO", 9}, {"TASK", 0}, {"DUE", 10}, {"STATUS", 16}},
		fetch: func(ctx context.Context, _ int, _ string) ([]row, bool, error) {
			a, err := c.Agenda(ctx)
			if err != nil {
				return nil, false, err
			}
			var rows []row
			add := func(when string, tasks []api.Task) {
				for _, t := range tasks {
					rows = append(rows, row{cells: []string{when, str(t.TaskNumber), str(t.Name), parse.ShowDate(str(t.DueDate)), taskStatus(t)}, data: t})
				}
			}
			add("Overdue", a.Overdue)
			add("Today", a.DueToday)
			add("Soon", a.Upcoming)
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
		name: "Projects", cols: projectCols, serverSearch: true,
		fetch: func(ctx context.Context, page int, search string) ([]row, bool, error) {
			got, err := c.Projects(ctx, listOptions(page, search, nil))
			return paged(got, err, projectRow)
		},
	}}}
}

func tasksScreen(c *api.Client) *screen {
	return &screen{title: "Tasks", panes: []*pane{{
		name: "Tasks", cols: taskCols,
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
			{name: "Projects", cols: projectCols,
				fetch: func(ctx context.Context, page int, _ string) ([]row, bool, error) {
					got, err := c.Projects(ctx, listOptions(page, "", only()))
					return paged(got, err, projectRow)
				}},
			{name: "Tasks", cols: taskCols,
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
	phases := &pane{name: "Phases", cols: []column{{"PHASE", 0}, {"STATUS", 18}, {"TARGET", 10}}, loaded: true}
	return &screen{
		title: output.Clean(title), kind: "project", about: id,
		fetch: func(ctx context.Context) (any, error) { return c.Project(ctx, id) },
		fill: func(s *screen, record any) {
			p := record.(api.Project)
			s.title = joinNonEmpty(" ", str(p.Reference), p.Name)
			status := strings.ReplaceAll(p.Status, "_", " ")
			if p.Blocked {
				status += " (blocked: " + str(p.BlockerReason) + ")"
			}
			s.head = []string{
				s.title,
				joinNonEmpty(" · ", status, refName(p.Customer), prefixed("owner ", refName(p.Owner)), prefixed("target ", parse.ShowDate(str(p.TargetDate)))),
				oneLine(str(p.Summary)),
			}
			phases.rows = nil
			for _, ph := range p.Phases {
				phases.rows = append(phases.rows, row{cells: []string{ph.Name, strings.ReplaceAll(ph.Status, "_", " "), parse.ShowDate(str(ph.TargetDate))}, data: ph})
			}
		},
		panes: []*pane{
			{name: "Tasks", cols: taskCols,
				fetch: func(ctx context.Context, _ int, _ string) ([]row, bool, error) {
					got, err := c.ProjectTasks(ctx, id)
					return paged(got, err, taskRow)
				}},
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
			s.head = []string{
				s.title,
				joinNonEmpty(" · ", taskStatus(t), prefixed("due ", parse.ShowDate(str(t.DueDate))), prefixed("assigned to ", refName(t.AssignedTo)), refName(t.Customer)),
			}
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

func prefixed(prefix, value string) string {
	if value == "" {
		return ""
	}
	return prefix + value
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
