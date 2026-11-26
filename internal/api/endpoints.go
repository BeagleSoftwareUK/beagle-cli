package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// ListOptions are the paging and filter parameters a list accepts. Zero
// values are left off the request.
type ListOptions struct {
	Page     int
	PageSize int
	Filters  url.Values
}

func (o ListOptions) query() url.Values {
	q := url.Values{}
	for k, v := range o.Filters {
		q[k] = v
	}
	if o.Page > 0 {
		q.Set("page", strconv.Itoa(o.Page))
	}
	if o.PageSize > 0 {
		q.Set("page_size", strconv.Itoa(o.PageSize))
	}
	return q
}

func list[T any](ctx context.Context, c *Client, path string, o ListOptions) (Page[T], error) {
	var page Page[T]
	err := c.Do(ctx, Request{Method: http.MethodGet, Path: path, Query: o.query(), Out: &page})
	return page, err
}

func get[T any](ctx context.Context, c *Client, path string) (T, error) {
	var one One[T]
	err := c.Do(ctx, Request{Method: http.MethodGet, Path: path, Out: &one})
	return one.Data, err
}

func post[T any](ctx context.Context, c *Client, path string, body any, idempotent bool) (T, error) {
	var one One[T]
	err := c.Do(ctx, Request{Method: http.MethodPost, Path: path, Body: body, Out: &one, Idempotent: idempotent})
	return one.Data, err
}

// Meta describes the server. It needs no session.
func (c *Client) Meta(ctx context.Context) (Meta, error) {
	var one One[Meta]
	err := c.Do(ctx, Request{Method: http.MethodGet, Path: "/meta", Out: &one, NoAuth: true})
	return one.Data, err
}

// Me returns who is signed in.
func (c *Client) Me(ctx context.Context) (Me, error) {
	var me Me
	err := c.Do(ctx, Request{Method: http.MethodGet, Path: "/me", Out: &me})
	return me, err
}

// Logout ends this device's session on the server.
func (c *Client) Logout(ctx context.Context) error {
	return c.Do(ctx, Request{Method: http.MethodPost, Path: "/auth/logout"})
}

// SwitchOrganisation moves the session to another of the member's
// organisations and returns the new token pair.
func (c *Client) SwitchOrganisation(ctx context.Context, organisationID string) (Tokens, error) {
	var tokens Tokens
	err := c.Do(ctx, Request{
		Method: http.MethodPost,
		Path:   "/auth/switch-org",
		Body:   map[string]string{"organisation_id": organisationID},
		Out:    &tokens,
	})
	return tokens, err
}

// ExchangeCode redeems a sign-in code for a session.
func (c *Client) ExchangeCode(ctx context.Context, code, verifier, redirectURI, appVersion string) (Tokens, error) {
	var tokens Tokens
	err := c.Do(ctx, Request{
		Method: http.MethodPost,
		Path:   "/auth/cli/token",
		NoAuth: true,
		Body: map[string]any{
			"code":          code,
			"code_verifier": verifier,
			"redirect_uri":  redirectURI,
			"device":        map[string]string{"app_version": appVersion},
		},
		Out: &tokens,
	})
	return tokens, err
}

// RefreshTokens trades a refresh token for a new pair. The old one is spent.
func (c *Client) RefreshTokens(ctx context.Context, refreshToken string) (Tokens, error) {
	var tokens Tokens
	err := c.Do(ctx, Request{
		Method: http.MethodPost,
		Path:   "/auth/refresh",
		NoAuth: true,
		Body:   map[string]string{"refresh_token": refreshToken},
		Out:    &tokens,
	})
	return tokens, err
}

func (c *Client) Customers(ctx context.Context, o ListOptions) (Page[Customer], error) {
	return list[Customer](ctx, c, "/customers", o)
}

func (c *Client) Customer(ctx context.Context, id string) (Customer, error) {
	return get[Customer](ctx, c, "/customers/"+url.PathEscape(id))
}

func (c *Client) Contacts(ctx context.Context, o ListOptions) (Page[Contact], error) {
	return list[Contact](ctx, c, "/contacts", o)
}

// CustomerContacts is one customer's contacts, newest first, unpaged. The
// contact list itself cannot be narrowed to a customer.
func (c *Client) CustomerContacts(ctx context.Context, customerID string) (Page[Contact], error) {
	return list[Contact](ctx, c, "/customers/"+url.PathEscape(customerID)+"/contacts", ListOptions{})
}

func (c *Client) Projects(ctx context.Context, o ListOptions) (Page[Project], error) {
	return list[Project](ctx, c, "/projects", o)
}

func (c *Client) Project(ctx context.Context, id string) (Project, error) {
	return get[Project](ctx, c, "/projects/"+url.PathEscape(id))
}

// ProjectTasks is a project's tasks in phase order: at most 200, with
// Truncated set when there are more.
func (c *Client) ProjectTasks(ctx context.Context, projectID string) (Page[Task], error) {
	return list[Task](ctx, c, "/projects/"+url.PathEscape(projectID)+"/tasks", ListOptions{})
}

func (c *Client) Tasks(ctx context.Context, o ListOptions) (Page[Task], error) {
	return list[Task](ctx, c, "/tasks", o)
}

// Agenda is the signed-in member's open tasks: overdue, due today and due in
// the next few days, by the organisation's date. The server answers 403 when
// the member's tasks module is off.
type Agenda struct {
	Overdue  []Task `json:"overdue"`
	DueToday []Task `json:"due_today"`
	Upcoming []Task `json:"upcoming"`
}

func (c *Client) Agenda(ctx context.Context) (Agenda, error) {
	var out struct {
		Data Agenda `json:"data"`
	}
	err := c.Do(ctx, Request{Method: http.MethodGet, Path: "/tasks", Query: url.Values{"scope": {"agenda"}}, Out: &out})
	return out.Data, err
}

func (c *Client) Task(ctx context.Context, id string) (Task, error) {
	return get[Task](ctx, c, "/tasks/"+url.PathEscape(id))
}

// NewTask is what `tasks add` sends.
type NewTask struct {
	Name        string `json:"name"`
	Status      string `json:"status"`
	Description string `json:"description,omitempty"`
	DueDate     string `json:"due_date,omitempty"`
	ProjectID   string `json:"project_id,omitempty"`
	CustomerID  string `json:"customer_id,omitempty"`
}

func (c *Client) CreateTask(ctx context.Context, t NewTask) (Task, error) {
	return post[Task](ctx, c, "/tasks", map[string]any{"task": t}, true)
}

func (c *Client) CompleteTask(ctx context.Context, id string) (Task, error) {
	return post[Task](ctx, c, "/tasks/"+url.PathEscape(id)+"/complete", nil, true)
}

func (c *Client) ReopenTask(ctx context.Context, id string) (Task, error) {
	return post[Task](ctx, c, "/tasks/"+url.PathEscape(id)+"/reopen", nil, true)
}

// Notes lists the notes on one record. notableType is customer, supplier,
// service_case or project.
func (c *Client) Notes(ctx context.Context, notableType, notableID string) (Page[Note], error) {
	return list[Note](ctx, c, "/notes", ListOptions{Filters: url.Values{
		"notable_type": {notableType},
		"notable_id":   {notableID},
	}})
}

func (c *Client) CreateNote(ctx context.Context, notableType, notableID, content string) (Note, error) {
	return post[Note](ctx, c, "/notes", map[string]any{
		"notable_type": notableType,
		"notable_id":   notableID,
		"note":         map[string]string{"content": content},
	}, true)
}

// MyTimeEntries is the caller's own recent time across projects.
func (c *Client) MyTimeEntries(ctx context.Context, limit int) (Page[TimeEntry], error) {
	return list[TimeEntry](ctx, c, "/time_entries", limitOptions(limit))
}

// ProjectTimeEntries is the newest time logged on one project.
func (c *Client) ProjectTimeEntries(ctx context.Context, projectID string, limit int) (Page[TimeEntry], error) {
	return list[TimeEntry](ctx, c, "/projects/"+url.PathEscape(projectID)+"/time_entries", limitOptions(limit))
}

func limitOptions(limit int) ListOptions {
	if limit <= 0 {
		return ListOptions{}
	}
	return ListOptions{Filters: url.Values{"limit": {strconv.Itoa(limit)}}}
}

// NewTimeEntry is what `time add` sends. The entry is always the caller's.
type NewTimeEntry struct {
	EntryDate string `json:"entry_date"`
	Minutes   int    `json:"minutes"`
	Note      string `json:"note,omitempty"`
	TaskID    string `json:"task_id,omitempty"`
	Billable  *bool  `json:"billable,omitempty"`
}

// CreateTimeEntry logs time. This endpoint takes no Idempotency-Key, so it is
// not retried after a lost response.
func (c *Client) CreateTimeEntry(ctx context.Context, projectID string, e NewTimeEntry) (TimeEntry, error) {
	return post[TimeEntry](ctx, c, "/projects/"+url.PathEscape(projectID)+"/time_entries",
		map[string]any{"time_entry": e}, false)
}

// SearchResult is the answer to a search.
type SearchResult struct {
	Data      []SearchGroup `json:"data"`
	MinLength int           `json:"min_length"`
}

// Search looks across record kinds. types narrows it, e.g. "project,task".
func (c *Client) Search(ctx context.Context, q, types string) (SearchResult, error) {
	query := url.Values{"q": {q}}
	if types != "" {
		query.Set("type", types)
	}
	var out SearchResult
	err := c.Do(ctx, Request{Method: http.MethodGet, Path: "/search", Query: query, Out: &out})
	return out, err
}

// UpdateTask changes a task. lockVersion is the lock_version the caller last
// read: if someone else has saved since, the server answers 409 stale_record
// with the record as it now stands (Error.Current), and nothing is changed.
func (c *Client) UpdateTask(ctx context.Context, id string, lockVersion int, changes map[string]any) (Task, error) {
	var one One[Task]
	err := c.Do(ctx, Request{
		Method: http.MethodPatch,
		Path:   "/tasks/" + url.PathEscape(id),
		Body:   map[string]any{"task": changes, "lock_version": lockVersion},
		Out:    &one,
	})
	return one.Data, err
}
