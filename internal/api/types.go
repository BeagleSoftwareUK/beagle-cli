package api

import "encoding/json"

// The records below carry the fields this client shows or sends. They follow
// docs/api/openapi.yaml in the beagle_crm repository; testdata/ holds real
// responses that the tests decode strictly, so a field renamed on the server
// fails here first.

// Ref is the short form of a linked record.
type Ref struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Pagination accompanies a paged list.
type Pagination struct {
	CurrentPage     int  `json:"current_page"`
	PageSize        int  `json:"page_size"`
	TotalCount      int  `json:"total_count"`
	TotalPages      int  `json:"total_pages"`
	HasNextPage     bool `json:"has_next_page"`
	HasPreviousPage bool `json:"has_previous_page"`
}

// Page is a list answer. Pagination is nil for the unpaged lists, and
// Truncated is set only by a project's task list.
type Page[T any] struct {
	Data       []T         `json:"data"`
	Pagination *Pagination `json:"pagination,omitempty"`
	Truncated  *bool       `json:"truncated,omitempty"`
}

// UnmarshalJSON decodes the list and hands each record its own JSON, so
// --json can print what the server sent, not only the fields modelled here.
func (p *Page[T]) UnmarshalJSON(b []byte) error {
	var aux struct {
		Data       []json.RawMessage `json:"data"`
		Pagination *Pagination       `json:"pagination"`
		Truncated  *bool             `json:"truncated"`
	}
	if err := json.Unmarshal(b, &aux); err != nil {
		return err
	}
	p.Pagination, p.Truncated = aux.Pagination, aux.Truncated
	p.Data = make([]T, len(aux.Data))
	for i, raw := range aux.Data {
		if err := decodeRecord(raw, &p.Data[i]); err != nil {
			return err
		}
	}
	return nil
}

// One wraps a single record.
type One[T any] struct {
	Data T `json:"data"`
}

func (o *One[T]) UnmarshalJSON(b []byte) error {
	var aux struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(b, &aux); err != nil {
		return err
	}
	return decodeRecord(aux.Data, &o.Data)
}

func decodeRecord[T any](raw json.RawMessage, into *T) error {
	if err := json.Unmarshal(raw, into); err != nil {
		return err
	}
	if keeper, ok := any(into).(interface{ keep(json.RawMessage) }); ok {
		keeper.keep(raw)
	}
	return nil
}

// record is embedded in every type the server sends. It keeps the JSON the
// record was decoded from and prints that back, so a field this client does
// not model still reaches a script using --json.
type record struct{ raw json.RawMessage }

func (r *record) keep(raw json.RawMessage) { r.raw = append(r.raw[:0], raw...) }

// MarshalJSON is promoted to the embedding type.
func (r record) MarshalJSON() ([]byte, error) {
	if r.raw == nil {
		return []byte("null"), nil
	}
	return r.raw, nil
}

// Tokens is the answer to sign-in, refresh and switch-org.
type Tokens struct {
	AccessToken      string `json:"access_token"`
	RefreshToken     string `json:"refresh_token"`
	AccessExpiresAt  string `json:"access_expires_at"`
	RefreshExpiresAt string `json:"refresh_expires_at"`
	TokenType        string `json:"token_type"`
	Status           string `json:"status"`
}

// Organisation is one the member belongs to.
type Organisation struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
}

// Me is who the session belongs to.
type Me struct {
	Beagle struct {
		ID    string `json:"id"`
		Email string `json:"email"`
		Name  string `json:"name"`
	} `json:"beagle"`
	Organisation  *Organisation  `json:"organisation"`
	Organisations []Organisation `json:"organisations"`
	Role          *string        `json:"role"`
	Writer        bool           `json:"writer"`
}

// Meta is the unauthenticated description of the server.
type Meta struct {
	APIVersion             string  `json:"api_version"`
	MinSupportedCLIVersion *string `json:"min_supported_cli_version"`
}

// Customer is a customer account.
type Customer struct {
	record
	ID           string  `json:"id"`
	Name         *string `json:"name"`
	BusinessName *string `json:"business_name"`
	Email        *string `json:"email"`
	Telephone    *string `json:"telephone"`
	Mobile       *string `json:"mobile"`
	Website      *string `json:"website"`
	Address      *string `json:"address"`
	County       *string `json:"county"`
	Postcode     *string `json:"postcode"`
	Country      *string `json:"country"`
	Active       *bool   `json:"active"`
	UpdatedAt    string  `json:"updated_at"`
}

// Contact is a person at a customer or supplier.
type Contact struct {
	record
	ID           string  `json:"id"`
	FirstName    *string `json:"first_name"`
	LastName     *string `json:"last_name"`
	JobTitle     *string `json:"job_title"`
	PrimaryEmail *string `json:"primary_email"`
	PrimaryPhone *string `json:"primary_phone"`
	MobilePhone  *string `json:"mobile_phone"`
	CustomerID   *string `json:"customer_id"`
	Customer     *Ref    `json:"customer"`
}

// Project is a project; Phases is filled only when one project is fetched.
type Project struct {
	record
	ID            string  `json:"id"`
	Reference     *string `json:"reference"`
	Name          string  `json:"name"`
	Summary       *string `json:"summary"`
	Status        string  `json:"status"`
	Visibility    string  `json:"visibility"`
	Blocked       bool    `json:"blocked"`
	BlockerReason *string `json:"blocker_reason"`
	WaitingOn     *string `json:"waiting_on"`
	StartDate     *string `json:"start_date"`
	TargetDate    *string `json:"target_date"`
	CompletedAt   *string `json:"completed_at"`
	Customer      *Ref    `json:"customer"`
	Owner         *Ref    `json:"owner"`
	Phases        []Phase `json:"phases,omitempty"`
	UpdatedAt     string  `json:"updated_at"`
}

// Phase is a stage of a project.
type Phase struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Status     string  `json:"status"`
	Position   *int    `json:"position"`
	Blocked    bool    `json:"blocked"`
	TargetDate *string `json:"target_date"`
}

// Task is a task, in or out of a project.
type Task struct {
	record
	ID          string  `json:"id"`
	TaskNumber  *string `json:"task_number"`
	Name        *string `json:"name"`
	Description *string `json:"description"`
	Status      *string `json:"status"`
	Priority    *bool   `json:"priority"`
	Completed   *bool   `json:"completed"`
	Blocked     *bool   `json:"blocked"`
	DueDate     *string `json:"due_date"`
	DueTime     *string `json:"due_time"`
	ProjectID   *string `json:"project_id"`
	Customer    *Ref    `json:"customer"`
	Owner       *Ref    `json:"owner"`
	AssignedTo  *Ref    `json:"assigned_to"`
	LockVersion int     `json:"lock_version"`
	UpdatedAt   string  `json:"updated_at"`
}

// Note is a note on a customer, supplier, case or project.
type Note struct {
	record
	ID         string  `json:"id"`
	Content    *string `json:"content"`
	Pinned     *bool   `json:"pinned"`
	Visibility *string `json:"visibility"`
	CreatedBy  *Ref    `json:"created_by"`
	InsertedAt string  `json:"inserted_at"`
}

// TimeEntry is time logged on a project.
type TimeEntry struct {
	record
	ID        string  `json:"id"`
	EntryDate string  `json:"entry_date"`
	Minutes   int     `json:"minutes"`
	Note      *string `json:"note"`
	Billable  bool    `json:"billable"`
	ProjectID string  `json:"project_id"`
	Project   *struct {
		ID        string  `json:"id"`
		Name      string  `json:"name"`
		Reference *string `json:"reference"`
	} `json:"project"`
	Task *struct {
		ID   string  `json:"id"`
		Name *string `json:"name"`
	} `json:"task"`
	Beagle *Ref `json:"beagle"`
}

// SearchGroup is the hits for one kind of record.
type SearchGroup struct {
	Entity  string      `json:"entity"`
	Results []SearchHit `json:"results"`
}

// SearchHit is one search result.
type SearchHit struct {
	ID       string  `json:"id"`
	Title    *string `json:"title"`
	Subtitle *string `json:"subtitle"`
}
