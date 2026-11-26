package cli

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/BeagleSoftwareUK/beagle-cli/internal/api"
	"github.com/BeagleSoftwareUK/beagle-cli/internal/output"
)

var uuidPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// resolve turns what the person typed into a record id. An id is used as it
// is; anything else (a reference such as PR-00012, or a name) is looked up
// with the server's search and must match exactly one record of that kind.
func (a *App) resolve(ctx context.Context, client *api.Client, kind, ref string) (string, error) {
	if uuidPattern.MatchString(ref) {
		return ref, nil
	}
	found, err := client.Search(ctx, ref, kind)
	if err != nil {
		return "", err
	}
	var hits []api.SearchHit
	for _, group := range found.Data {
		if group.Entity == kind {
			hits = group.Results
		}
	}
	if len([]rune(ref)) < found.MinLength {
		return "", usagef("%q is too short to look up; give at least %d characters or the id", ref, found.MinLength)
	}
	// A reference or full name typed exactly wins over other partial matches,
	// unless more than one record carries it: then only those are offered.
	var exact []api.SearchHit
	for _, h := range hits {
		if strings.EqualFold(output.Str(h.Title), ref) || strings.EqualFold(alternateName(kind, h), ref) {
			exact = append(exact, h)
		}
	}
	if len(exact) > 0 {
		hits = exact
	}
	switch len(hits) {
	case 1:
		return hits[0].ID, nil
	case 0:
		return "", &api.Error{Status: 404, Detail: fmt.Sprintf("no %s matches %q", kind, ref)}
	default:
		names := make([]string, 0, len(hits))
		for _, h := range hits {
			names = append(names, strings.TrimSpace(output.Str(h.Title)+" "+output.Str(h.Subtitle)))
		}
		return "", usagef("%q matches more than one %s: %s. Be more specific, or use the id from --json",
			ref, kind, strings.Join(names, "; "))
	}
}

// alternateName is the other thing a record of this kind is known by, read
// from the search hit's subtitle: a project's reference, a task's number (the
// subtitle is "TSK-00042 · To Do"), a customer's second name. A contact's
// subtitle is a job title, which names nobody.
func alternateName(kind string, h api.SearchHit) string {
	switch kind {
	case "project", "task", "customer":
		name, _, _ := strings.Cut(output.Str(h.Subtitle), " · ")
		return strings.TrimSpace(name)
	}
	return ""
}

// paging holds the flags every paged list takes.
type paging struct {
	page, size int
	all        bool
}

func (p *paging) register(cmd *cobra.Command) {
	cmd.Flags().IntVar(&p.page, "page", 0, "page number")
	cmd.Flags().IntVar(&p.size, "page-size", 0, "rows per page (at most 200)")
	cmd.Flags().BoolVar(&p.all, "all", false, "fetch every page")
}

// fetch runs a paged list, following every page under --all.
func fetch[T any](p paging, filters url.Values, call func(api.ListOptions) (api.Page[T], error)) (api.Page[T], error) {
	if !p.all {
		return call(api.ListOptions{Page: p.page, PageSize: p.size, Filters: filters})
	}
	// Never nil: with --json an empty list must print as [], not null.
	out := api.Page[T]{Data: []T{}}
	for page := 1; ; page++ {
		got, err := call(api.ListOptions{Page: page, PageSize: 200, Filters: filters})
		if err != nil {
			return out, err
		}
		out.Data = append(out.Data, got.Data...)
		if got.Pagination == nil || !got.Pagination.HasNextPage {
			break
		}
	}
	return out, nil
}

// footer says how much of a paged list was shown.
func (a *App) footer(p *api.Pagination, shown int) {
	if p != nil && p.TotalCount > shown {
		fmt.Fprintf(a.Err, "Showing %d of %d (page %d of %d). Use --page or --all for more.\n",
			shown, p.TotalCount, p.CurrentPage, p.TotalPages)
	}
}

func set(v url.Values, key, value string) {
	if value != "" {
		v.Set(key, value)
	}
}

func (a *App) customersCmd() *cobra.Command {
	cmd := group("customers", "Customers")

	var search string
	var p paging
	list := &cobra.Command{
		Use:   "list",
		Short: "List customers",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := a.API()
			if err != nil {
				return err
			}
			filters := url.Values{}
			set(filters, "search", search)
			page, err := fetch(p, filters, func(o api.ListOptions) (api.Page[api.Customer], error) {
				return client.Customers(cmd.Context(), o)
			})
			if err != nil {
				return err
			}
			return a.printer().Result(page, func() {
				rows := make([][]string, 0, len(page.Data))
				for _, c := range page.Data {
					rows = append(rows, []string{customerName(c), output.Str(c.Email), output.Str(c.Telephone), output.Str(c.Postcode)})
				}
				a.printer().Table([]string{"NAME", "EMAIL", "TELEPHONE", "POSTCODE"}, rows)
				a.footer(page.Pagination, len(page.Data))
			})
		},
	}
	list.Flags().StringVar(&search, "search", "", "only customers matching this text")
	p.register(list)

	show := &cobra.Command{
		Use:   "show <name or id>",
		Short: "Show one customer",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.API()
			if err != nil {
				return err
			}
			id, err := a.resolve(cmd.Context(), client, "customer", args[0])
			if err != nil {
				return err
			}
			c, err := client.Customer(cmd.Context(), id)
			if err != nil {
				return err
			}
			return a.printer().Result(c, func() {
				a.printer().Fields("Name", customerName(c), "Email", output.Str(c.Email),
					"Telephone", output.Str(c.Telephone), "Mobile", output.Str(c.Mobile),
					"Website", output.Str(c.Website), "Address", output.Truncate(output.Str(c.Address), 80),
					"Postcode", output.Str(c.Postcode), "Country", output.Str(c.Country), "Id", c.ID)
			})
		},
	}

	cmd.AddCommand(list, show)
	return cmd
}

func customerName(c api.Customer) string {
	if name := output.Str(c.BusinessName); name != "" {
		return name
	}
	return output.Str(c.Name)
}

func (a *App) contactsCmd() *cobra.Command {
	cmd := group("contacts", "Contacts")

	var search string
	var p paging
	list := &cobra.Command{
		Use:   "list",
		Short: "List contacts",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := a.API()
			if err != nil {
				return err
			}
			// Contacts default to a very large page on the server; a terminal
			// wants a screenful unless told otherwise.
			if p.size == 0 && !p.all {
				p.size = 50
			}
			filters := url.Values{}
			set(filters, "search", search)
			page, err := fetch(p, filters, func(o api.ListOptions) (api.Page[api.Contact], error) {
				return client.Contacts(cmd.Context(), o)
			})
			if err != nil {
				return err
			}
			return a.printer().Result(page, func() {
				rows := make([][]string, 0, len(page.Data))
				for _, c := range page.Data {
					name := strings.TrimSpace(output.Str(c.FirstName) + " " + output.Str(c.LastName))
					rows = append(rows, []string{name, refName(c.Customer), output.Str(c.PrimaryEmail), output.Str(c.PrimaryPhone)})
				}
				a.printer().Table([]string{"NAME", "CUSTOMER", "EMAIL", "PHONE"}, rows)
				a.footer(page.Pagination, len(page.Data))
			})
		},
	}
	list.Flags().StringVar(&search, "search", "", "only contacts matching this text")
	p.register(list)

	cmd.AddCommand(list)
	return cmd
}

func refName(r *api.Ref) string {
	if r == nil {
		return ""
	}
	return r.Name
}

func (a *App) projectsCmd() *cobra.Command {
	cmd := group("projects", "Projects")

	var status, search, customer string
	var p paging
	list := &cobra.Command{
		Use:   "list",
		Short: "List projects",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			client, err := a.API()
			if err != nil {
				return err
			}
			filters := url.Values{}
			set(filters, "status", status)
			set(filters, "search", search)
			if customer != "" {
				id, err := a.resolve(ctx, client, "customer", customer)
				if err != nil {
					return err
				}
				filters.Set("customer_id", id)
			}
			page, err := fetch(p, filters, func(o api.ListOptions) (api.Page[api.Project], error) {
				return client.Projects(ctx, o)
			})
			if err != nil {
				return err
			}
			return a.printer().Result(page, func() {
				rows := make([][]string, 0, len(page.Data))
				for _, pr := range page.Data {
					rows = append(rows, []string{output.Str(pr.Reference), projectStatus(pr),
						output.Truncate(pr.Name, 48), refName(pr.Customer), output.Str(pr.TargetDate)})
				}
				a.printer().Table([]string{"REF", "STATUS", "NAME", "CUSTOMER", "TARGET"}, rows)
				a.footer(page.Pagination, len(page.Data))
			})
		},
	}
	list.Flags().StringVar(&status, "status", "", "draft, planned, active, waiting_on_customer, waiting_on_internal, completed or cancelled")
	list.Flags().StringVar(&search, "search", "", "only projects matching this text")
	list.Flags().StringVar(&customer, "customer", "", "only this customer's projects")
	p.register(list)

	show := &cobra.Command{
		Use:   "show <reference, name or id>",
		Short: "Show one project and its phases",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.API()
			if err != nil {
				return err
			}
			id, err := a.resolve(cmd.Context(), client, "project", args[0])
			if err != nil {
				return err
			}
			pr, err := client.Project(cmd.Context(), id)
			if err != nil {
				return err
			}
			return a.printer().Result(pr, func() {
				a.printer().Fields("Reference", output.Str(pr.Reference), "Name", pr.Name,
					"Status", projectStatus(pr), "Blocked by", output.Str(pr.BlockerReason),
					"Customer", refName(pr.Customer), "Owner", refName(pr.Owner),
					"Start", output.Str(pr.StartDate), "Target", output.Str(pr.TargetDate),
					"Visibility", pr.Visibility, "Summary", output.Str(pr.Summary), "Id", pr.ID)
				if len(pr.Phases) > 0 {
					a.printer().Line("")
					rows := make([][]string, 0, len(pr.Phases))
					for _, ph := range pr.Phases {
						rows = append(rows, []string{ph.Name, ph.Status, output.Str(ph.TargetDate)})
					}
					a.printer().Table([]string{"PHASE", "STATUS", "TARGET"}, rows)
				}
			})
		},
	}

	cmd.AddCommand(list, show)
	return cmd
}

func projectStatus(p api.Project) string {
	if p.Blocked {
		return p.Status + " (blocked)"
	}
	return p.Status
}

func (a *App) tasksCmd() *cobra.Command {
	cmd := group("tasks", "Tasks")

	var project, customer string
	var today bool
	var p paging
	list := &cobra.Command{
		Use:   "list",
		Short: "List tasks",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			client, err := a.API()
			if err != nil {
				return err
			}
			filters := url.Values{}
			if today {
				// The server answers "today" with one unpaged list and reads
				// no other filter, so combining them would silently lie.
				if project != "" || customer != "" || p.page != 0 || p.size != 0 {
					return usagef("--today cannot be combined with --project, --customer, --page or --page-size")
				}
				filters.Set("scope", "today")
			}
			if project != "" {
				id, err := a.resolve(ctx, client, "project", project)
				if err != nil {
					return err
				}
				filters.Set("project_id", id)
			}
			if customer != "" {
				id, err := a.resolve(ctx, client, "customer", customer)
				if err != nil {
					return err
				}
				filters.Set("customer_id", id)
			}
			page, err := fetch(p, filters, func(o api.ListOptions) (api.Page[api.Task], error) {
				return client.Tasks(ctx, o)
			})
			if err != nil {
				return err
			}
			return a.printer().Result(page, func() {
				a.taskTable(page.Data)
				a.footer(page.Pagination, len(page.Data))
			})
		},
	}
	list.Flags().StringVar(&project, "project", "", "only this project's tasks")
	list.Flags().StringVar(&customer, "customer", "", "only this customer's tasks")
	list.Flags().BoolVar(&today, "today", false, "only tasks due today")
	p.register(list)

	show := &cobra.Command{
		Use:   "show <number, name or id>",
		Short: "Show one task",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.API()
			if err != nil {
				return err
			}
			id, err := a.resolve(cmd.Context(), client, "task", args[0])
			if err != nil {
				return err
			}
			t, err := client.Task(cmd.Context(), id)
			if err != nil {
				return err
			}
			return a.printer().Result(t, func() { a.taskFields(t) })
		},
	}

	var due, description, addProject, addCustomer string
	add := &cobra.Command{
		Use:   "add <name>",
		Short: "Add a task",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			client, err := a.API()
			if err != nil {
				return err
			}
			task := api.NewTask{Name: args[0], Status: "todo", Description: description}
			if due != "" {
				if task.DueDate, err = parseDate(due); err != nil {
					return err
				}
			}
			if addProject != "" {
				if task.ProjectID, err = a.resolve(ctx, client, "project", addProject); err != nil {
					return err
				}
			}
			if addCustomer != "" {
				if task.CustomerID, err = a.resolve(ctx, client, "customer", addCustomer); err != nil {
					return err
				}
			}
			t, err := client.CreateTask(ctx, task)
			if err != nil {
				return err
			}
			return a.printer().Result(t, func() { a.printer().Line("Added %s.", taskLabel(t)) })
		},
	}
	add.Flags().StringVar(&due, "due", "", "due date: YYYY-MM-DD, today or tomorrow")
	add.Flags().StringVar(&description, "description", "", "longer description")
	add.Flags().StringVar(&addProject, "project", "", "put the task in this project")
	add.Flags().StringVar(&addCustomer, "customer", "", "link the task to this customer")

	change := func(use, short, done string, call func(*api.Client, context.Context, string) (api.Task, error)) *cobra.Command {
		return &cobra.Command{
			Use:   use + " <number, name or id>",
			Short: short,
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				client, err := a.API()
				if err != nil {
					return err
				}
				id, err := a.resolve(cmd.Context(), client, "task", args[0])
				if err != nil {
					return err
				}
				t, err := call(client, cmd.Context(), id)
				if err != nil {
					return err
				}
				return a.printer().Result(t, func() { a.printer().Line("%s %s.", done, taskLabel(t)) })
			},
		}
	}

	cmd.AddCommand(list, show, add,
		change("done", "Mark a task done", "Completed", (*api.Client).CompleteTask),
		change("reopen", "Reopen a completed task", "Reopened", (*api.Client).ReopenTask))
	return cmd
}

func taskLabel(t api.Task) string {
	if n := output.Str(t.TaskNumber); n != "" {
		return n + " " + output.Str(t.Name)
	}
	return output.Str(t.Name)
}

func (a *App) taskTable(tasks []api.Task) {
	rows := make([][]string, 0, len(tasks))
	for _, t := range tasks {
		rows = append(rows, []string{output.Str(t.TaskNumber), output.Str(t.Status), output.Str(t.DueDate),
			output.Truncate(output.Str(t.Name), 56), refName(t.AssignedTo)})
	}
	a.printer().Table([]string{"NUMBER", "STATUS", "DUE", "NAME", "ASSIGNED"}, rows)
}

func (a *App) taskFields(t api.Task) {
	a.printer().Fields("Number", output.Str(t.TaskNumber), "Name", output.Str(t.Name),
		"Status", output.Str(t.Status), "Due", strings.TrimSpace(output.Str(t.DueDate)+" "+output.Str(t.DueTime)),
		"Assigned to", refName(t.AssignedTo), "Owner", refName(t.Owner), "Customer", refName(t.Customer),
		"Description", output.Str(t.Description), "Id", t.ID)
}

// notable reads the flags that say which record a note belongs to.
type notable struct{ customer, project string }

func (n *notable) register(cmd *cobra.Command) {
	cmd.Flags().StringVar(&n.customer, "customer", "", "the customer the notes are on")
	cmd.Flags().StringVar(&n.project, "project", "", "the project the notes are on")
}

func (n *notable) resolve(ctx context.Context, a *App, client *api.Client) (kind, id string, err error) {
	switch {
	case n.customer != "" && n.project != "":
		return "", "", usagef("give --customer or --project, not both")
	case n.customer != "":
		id, err = a.resolve(ctx, client, "customer", n.customer)
		return "customer", id, err
	case n.project != "":
		id, err = a.resolve(ctx, client, "project", n.project)
		return "project", id, err
	}
	return "", "", usagef("say which record: --customer <name> or --project <reference>")
}

func (a *App) notesCmd() *cobra.Command {
	cmd := group("notes", "Notes on a customer or project")

	var on notable
	list := &cobra.Command{
		Use:   "list",
		Short: "List the notes on a customer or project",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := a.API()
			if err != nil {
				return err
			}
			kind, id, err := on.resolve(cmd.Context(), a, client)
			if err != nil {
				return err
			}
			page, err := client.Notes(cmd.Context(), kind, id)
			if err != nil {
				return err
			}
			return a.printer().Result(page, func() {
				rows := make([][]string, 0, len(page.Data))
				for _, n := range page.Data {
					rows = append(rows, []string{shortTime(n.InsertedAt), refName(n.CreatedBy), output.Truncate(output.Str(n.Content), 80)})
				}
				a.printer().Table([]string{"WHEN", "BY", "NOTE"}, rows)
			})
		},
	}
	on.register(list)

	var addOn notable
	add := &cobra.Command{
		Use:   "add <text>",
		Short: "Add a note to a customer or project (use - to read the text from standard input)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.API()
			if err != nil {
				return err
			}
			content := args[0]
			if content == "-" {
				raw, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), 1<<20))
				if err != nil {
					return err
				}
				content = strings.TrimSpace(string(raw))
			}
			if content == "" {
				return usagef("the note is empty")
			}
			kind, id, err := addOn.resolve(cmd.Context(), a, client)
			if err != nil {
				return err
			}
			n, err := client.CreateNote(cmd.Context(), kind, id, content)
			if err != nil {
				return err
			}
			return a.printer().Result(n, func() { a.printer().Line("Note added.") })
		},
	}
	addOn.register(add)

	cmd.AddCommand(list, add)
	return cmd
}

func (a *App) timeCmd() *cobra.Command {
	cmd := group("time", "Time logged on projects")

	var project string
	var limit int
	list := &cobra.Command{
		Use:   "list",
		Short: "List your recent time, or the time logged on one project",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			client, err := a.API()
			if err != nil {
				return err
			}
			var page api.Page[api.TimeEntry]
			if project == "" {
				page, err = client.MyTimeEntries(ctx, limit)
			} else {
				var id string
				if id, err = a.resolve(ctx, client, "project", project); err != nil {
					return err
				}
				page, err = client.ProjectTimeEntries(ctx, id, limit)
			}
			if err != nil {
				return err
			}
			return a.printer().Result(page, func() {
				rows := make([][]string, 0, len(page.Data))
				for _, e := range page.Data {
					name := ""
					if e.Project != nil {
						name = e.Project.Name
					}
					rows = append(rows, []string{e.EntryDate, formatMinutes(e.Minutes), refName(e.Beagle),
						output.Truncate(name, 32), output.Truncate(output.Str(e.Note), 48)})
				}
				a.printer().Table([]string{"DATE", "TIME", "WHO", "PROJECT", "NOTE"}, rows)
			})
		},
	}
	list.Flags().StringVar(&project, "project", "", "time logged on this project, by anyone")
	list.Flags().IntVar(&limit, "limit", 0, "how many entries (at most 200)")

	var date, note, task string
	var nonBillable bool
	add := &cobra.Command{
		Use:   "add <project> <duration>",
		Short: "Log time on a project, e.g. `beagle time add PR-00012 1h30m --note \"Site visit\"`",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			minutes, err := parseMinutes(args[1])
			if err != nil {
				return err
			}
			entry := api.NewTimeEntry{Minutes: minutes, Note: note}
			if entry.EntryDate, err = parseDate(date); err != nil {
				return err
			}
			if nonBillable {
				no := false
				entry.Billable = &no
			}
			client, err := a.API()
			if err != nil {
				return err
			}
			projectID, err := a.resolve(ctx, client, "project", args[0])
			if err != nil {
				return err
			}
			if task != "" {
				if entry.TaskID, err = a.resolve(ctx, client, "task", task); err != nil {
					return err
				}
			}
			e, err := client.CreateTimeEntry(ctx, projectID, entry)
			if err != nil {
				return err
			}
			return a.printer().Result(e, func() {
				a.printer().Line("Logged %s on %s.", formatMinutes(e.Minutes), e.EntryDate)
			})
		},
	}
	add.Flags().StringVar(&date, "date", "today", "the day worked: YYYY-MM-DD, today or yesterday")
	add.Flags().StringVar(&note, "note", "", "what the time was spent on")
	add.Flags().StringVar(&task, "task", "", "the task the time was spent on")
	add.Flags().BoolVar(&nonBillable, "non-billable", false, "mark the time as not billable")

	cmd.AddCommand(list, add)
	return cmd
}

func (a *App) searchCmd() *cobra.Command {
	var types string
	cmd := &cobra.Command{
		Use:   "search <text>",
		Short: "Search customers, contacts, projects, tasks and more",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.API()
			if err != nil {
				return err
			}
			found, err := client.Search(cmd.Context(), strings.Join(args, " "), types)
			if err != nil {
				return err
			}
			return a.printer().Result(found, func() {
				var rows [][]string
				for _, group := range found.Data {
					for _, h := range group.Results {
						rows = append(rows, []string{group.Entity, output.Truncate(output.Str(h.Title), 48), output.Truncate(output.Str(h.Subtitle), 48)})
					}
				}
				if len(rows) == 0 {
					a.printer().Line("Nothing found.")
					return
				}
				a.printer().Table([]string{"KIND", "TITLE", "DETAIL"}, rows)
			})
		},
	}
	cmd.Flags().StringVar(&types, "type", "", "only these kinds, comma separated: customer, contact, lead, project, task, note, case, ...")
	return cmd
}

// now is replaced in tests.
var now = time.Now

// parseDate accepts YYYY-MM-DD, today, tomorrow and yesterday, in local time.
func parseDate(s string) (string, error) {
	const layout = "2006-01-02"
	switch strings.ToLower(s) {
	case "today":
		return now().Format(layout), nil
	case "tomorrow":
		return now().AddDate(0, 0, 1).Format(layout), nil
	case "yesterday":
		return now().AddDate(0, 0, -1).Format(layout), nil
	}
	if _, err := time.Parse(layout, s); err != nil {
		return "", usagef("%q is not a date; use YYYY-MM-DD, today, tomorrow or yesterday", s)
	}
	return s, nil
}

var durationPattern = regexp.MustCompile(`^(?:(\d+(?:\.\d+)?)h)?(?:(\d+)m)?$`)

// parseMinutes accepts 90, 45m, 2h, 1h30m and 1.5h.
func parseMinutes(s string) (int, error) {
	bad := usagef("%q is not a duration; use minutes (90) or hours and minutes (1h30m, 1.5h)", s)
	if n, err := strconv.Atoi(s); err == nil {
		if n <= 0 {
			return 0, bad
		}
		return n, nil
	}
	m := durationPattern.FindStringSubmatch(strings.ToLower(s))
	if m == nil || (m[1] == "" && m[2] == "") {
		return 0, bad
	}
	total := 0.0
	if m[1] != "" {
		hours, _ := strconv.ParseFloat(m[1], 64)
		total += hours * 60
	}
	if m[2] != "" {
		minutes, _ := strconv.Atoi(m[2])
		total += float64(minutes)
	}
	if total < 1 {
		return 0, bad
	}
	return int(total + 0.5), nil
}

func formatMinutes(m int) string {
	switch {
	case m < 60:
		return fmt.Sprintf("%dm", m)
	case m%60 == 0:
		return fmt.Sprintf("%dh", m/60)
	default:
		return fmt.Sprintf("%dh%02dm", m/60, m%60)
	}
}

// shortTime shows a timestamp as a local date and time.
func shortTime(iso string) string {
	t, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		return iso
	}
	return t.Local().Format("2006-01-02 15:04")
}
