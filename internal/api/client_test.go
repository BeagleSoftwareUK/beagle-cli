package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type fakeTokens struct {
	token     string
	refreshed atomic.Int32
	refreshTo string
	err       error
}

func (f *fakeTokens) Token(context.Context) (string, error) { return f.token, f.err }
func (f *fakeTokens) Refresh(_ context.Context, stale string) (string, error) {
	f.refreshed.Add(1)
	if f.refreshTo == "" {
		return "", ErrSessionEnded
	}
	return f.refreshTo, nil
}

func newTestClient(t *testing.T, tokens TokenSource, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c := New(srv.URL, tokens)
	c.sleep = func(context.Context, time.Duration) error { return nil }
	return c
}

func TestDoSendsTheTokenAndDecodesTheAnswer(t *testing.T) {
	c := newTestClient(t, &fakeTokens{token: "tok"}, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/tasks/abc" || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("unexpected request: %s auth=%q", r.URL.Path, r.Header.Get("Authorization"))
		}
		if !strings.HasPrefix(r.Header.Get("User-Agent"), "beagle-cli/") {
			t.Errorf("user agent = %q", r.Header.Get("User-Agent"))
		}
		io.WriteString(w, `{"data":{"id":"abc","name":"Order cable","lock_version":3,"extra":"kept"}}`)
	})

	task, err := c.Task(context.Background(), "abc")
	if err != nil {
		t.Fatal(err)
	}
	if task.ID != "abc" || *task.Name != "Order cable" || task.LockVersion != 3 {
		t.Fatalf("decoded %+v", task)
	}
	// --json prints what the server sent, including fields not modelled here.
	raw, _ := json.Marshal(task)
	if !strings.Contains(string(raw), `"extra":"kept"`) {
		t.Fatalf("the record's own JSON was not kept: %s", raw)
	}
}

func TestDoRenewsTheTokenOnceAfterA401(t *testing.T) {
	tokens := &fakeTokens{token: "old", refreshTo: "new"}
	var calls atomic.Int32
	c := newTestClient(t, tokens, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") == "Bearer new" {
			io.WriteString(w, `{"data":{"api_version":"v1"}}`)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"errors":{"detail":"unauthorized"}}`)
	})

	if err := c.Do(context.Background(), Request{Method: "GET", Path: "/x"}); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 || tokens.refreshed.Load() != 1 {
		t.Fatalf("calls=%d refreshes=%d", calls.Load(), tokens.refreshed.Load())
	}
}

func TestDoGivesUpWhenTheRenewedTokenIsRefusedToo(t *testing.T) {
	tokens := &fakeTokens{token: "old", refreshTo: "new"}
	var calls atomic.Int32
	c := newTestClient(t, tokens, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	})

	err := c.Do(context.Background(), Request{Method: "GET", Path: "/x"})
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Status != 401 {
		t.Fatalf("err = %v", err)
	}
	if calls.Load() != 2 || tokens.refreshed.Load() != 1 {
		t.Fatalf("calls=%d refreshes=%d: a refused token must be renewed once, not in a loop", calls.Load(), tokens.refreshed.Load())
	}
}

func TestDoReportsAnEndedSession(t *testing.T) {
	c := newTestClient(t, &fakeTokens{token: "old"}, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	if err := c.Do(context.Background(), Request{Method: "GET", Path: "/x"}); !errors.Is(err, ErrSessionEnded) {
		t.Fatalf("err = %v", err)
	}
}

func TestDoWithoutASessionIsSignedOut(t *testing.T) {
	c := New("http://127.0.0.1:1", nil)
	if err := c.Do(context.Background(), Request{Method: "GET", Path: "/x"}); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("err = %v", err)
	}
}

func TestDoWaitsOutAShortRateLimitAndKeepsTheIdempotencyKey(t *testing.T) {
	var keys []string
	var waited time.Duration
	c := newTestClient(t, &fakeTokens{token: "tok"}, func(w http.ResponseWriter, r *http.Request) {
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		if len(keys) == 1 {
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, `{"data":{"id":"t1"}}`)
	})
	c.sleep = func(_ context.Context, d time.Duration) error { waited += d; return nil }

	if _, err := c.CreateTask(context.Background(), NewTask{Name: "x", Status: "todo"}); err != nil {
		t.Fatal(err)
	}
	if waited != 2*time.Second {
		t.Fatalf("waited %s, want the server's 2s", waited)
	}
	if len(keys) != 2 || keys[0] == "" || keys[0] != keys[1] {
		t.Fatalf("idempotency keys %q: the retry must reuse the first key", keys)
	}
}

func TestDoReturnsALongRateLimitToTheCaller(t *testing.T) {
	var calls atomic.Int32
	c := newTestClient(t, &fakeTokens{token: "tok"}, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "600")
		w.WriteHeader(http.StatusTooManyRequests)
		io.WriteString(w, `{"errors":{"detail":"rate_limited"}}`)
	})

	err := c.Do(context.Background(), Request{Method: "GET", Path: "/x"})
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.RetryAfter != 10*time.Minute || calls.Load() != 1 {
		t.Fatalf("err=%v calls=%d", err, calls.Load())
	}
}

func TestDoStopsRetryingARateLimit(t *testing.T) {
	var calls atomic.Int32
	c := newTestClient(t, &fakeTokens{token: "tok"}, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	err := c.Do(context.Background(), Request{Method: "GET", Path: "/x"})
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Status != 429 || calls.Load() != maxAttempts {
		t.Fatalf("err=%v calls=%d", err, calls.Load())
	}
}

func TestErrorsCarryDetailFieldsAndTheCurrentRecord(t *testing.T) {
	cases := []struct {
		status int
		body   string
		check  func(*Error) bool
	}{
		{404, `{"errors":{"detail":"not found"}}`, func(e *Error) bool { return e.Detail == "not found" }},
		{422, `{"errors":{"name":["can't be blank"],"minutes":["must be greater than 0"]}}`,
			func(e *Error) bool { return e.Fields["name"][0] == "can't be blank" && len(e.Fields) == 2 }},
		{422, `{"errors":{"detail":"invalid","fields":{"due_date":["is invalid"]}}}`,
			func(e *Error) bool { return e.Detail == "invalid" && e.Fields["due_date"][0] == "is invalid" }},
		{409, `{"errors":{"detail":"stale_record"},"data":{"id":"t1","lock_version":9}}`,
			func(e *Error) bool {
				return strings.Contains(string(e.Current), `"lock_version":9`) && strings.Contains(e.Error(), "someone else")
			}},
		{502, `<html>bad gateway</html>`, func(e *Error) bool { return e.Detail == "" && strings.Contains(e.Error(), "502") }},
	}
	for _, tc := range cases {
		c := newTestClient(t, &fakeTokens{token: "tok"}, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			io.WriteString(w, tc.body)
		})
		err := c.Do(context.Background(), Request{Method: "GET", Path: "/x"})
		var apiErr *Error
		if !errors.As(err, &apiErr) || apiErr.Status != tc.status || !tc.check(apiErr) {
			t.Errorf("status %d body %s: got %#v", tc.status, tc.body, err)
		}
	}
}

func TestAnUnreachableServerIsANetworkError(t *testing.T) {
	c := New("http://127.0.0.1:1", &fakeTokens{token: "tok"})
	err := c.Do(context.Background(), Request{Method: "GET", Path: "/x"})
	var netErr *NetworkError
	if !errors.As(err, &netErr) {
		t.Fatalf("err = %v", err)
	}
}

func TestWritesSendWhatTheServerExpects(t *testing.T) {
	type seen struct {
		method, path string
		body         map[string]any
		key          string
	}
	var got seen
	c := newTestClient(t, &fakeTokens{token: "tok"}, func(w http.ResponseWriter, r *http.Request) {
		got = seen{method: r.Method, path: r.URL.RequestURI(), key: r.Header.Get("Idempotency-Key")}
		json.NewDecoder(r.Body).Decode(&got.body)
		io.WriteString(w, `{"data":{"id":"x"}}`)
	})
	ctx := context.Background()

	c.CreateTask(ctx, NewTask{Name: "Order cable", Status: "todo", DueDate: "2027-01-10", ProjectID: "p1"})
	task := got.body["task"].(map[string]any)
	if got.method != "POST" || got.path != "/api/v1/tasks" || got.key == "" ||
		task["name"] != "Order cable" || task["due_date"] != "2027-01-10" || task["project_id"] != "p1" {
		t.Errorf("create task: %+v", got)
	}
	if _, present := task["customer_id"]; present {
		t.Errorf("an unset customer must be left out, not sent empty: %v", task)
	}

	c.CompleteTask(ctx, "t 1")
	if got.method != "POST" || got.path != "/api/v1/tasks/t%201/complete" || got.key == "" {
		t.Errorf("complete task: %+v", got)
	}

	c.CreateNote(ctx, "project", "p1", "Site visit booked")
	if got.body["notable_type"] != "project" || got.body["notable_id"] != "p1" ||
		got.body["note"].(map[string]any)["content"] != "Site visit booked" {
		t.Errorf("create note: %+v", got)
	}

	no := false
	c.CreateTimeEntry(ctx, "p1", NewTimeEntry{EntryDate: "2026-11-25", Minutes: 90, Billable: &no})
	entry := got.body["time_entry"].(map[string]any)
	if got.path != "/api/v1/projects/p1/time_entries" || entry["minutes"] != float64(90) || entry["billable"] != false {
		t.Errorf("create time entry: %+v", got)
	}
	// This endpoint takes no key; sending one would promise a safety it lacks.
	if got.key != "" {
		t.Errorf("time entries must not send an Idempotency-Key")
	}

	c.Search(ctx, "harbour lane", "project,task")
	if got.path != "/api/v1/search?q=harbour+lane&type=project%2Ctask" {
		t.Errorf("search: %s", got.path)
	}

	c.Notes(ctx, "customer", "c1")
	if got.path != "/api/v1/notes?notable_id=c1&notable_type=customer" {
		t.Errorf("notes: %s", got.path)
	}

	c.ProjectTimeEntries(ctx, "p1", 5)
	if got.path != "/api/v1/projects/p1/time_entries?limit=5" {
		t.Errorf("project time: %s", got.path)
	}
}

func TestUpdateTaskSendsTheLockVersionAndReportsAStaleWrite(t *testing.T) {
	var body map[string]any
	c := newTestClient(t, &fakeTokens{token: "tok"}, func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&body)
		if r.Method != "PATCH" || r.URL.Path != "/api/v1/tasks/t1" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusConflict)
		io.WriteString(w, `{"errors":{"detail":"stale_record"},"data":{"id":"t1","name":"Theirs","lock_version":4}}`)
	})

	_, err := c.UpdateTask(context.Background(), "t1", 3, map[string]any{"name": "Mine"})
	if body["lock_version"] != float64(3) || body["task"].(map[string]any)["name"] != "Mine" {
		t.Errorf("sent %v", body)
	}
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Status != 409 || apiErr.Detail != "stale_record" {
		t.Fatalf("err = %v", err)
	}
	var current Task
	if json.Unmarshal(apiErr.Current, &current) != nil || current.LockVersion != 4 || *current.Name != "Theirs" {
		t.Errorf("the current record was not carried: %s", apiErr.Current)
	}
}
