package api

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The files in testdata are real answers from a Beagle CRM server with the
// personal details replaced. Three things are written by hand:
// time_entries.json and the phase in project.json (the server they were
// recorded from had none), and the customer name on a task or contact, which that server
// sent as null until the fix that makes it the business name.
// contract_test.go checks every one of them against the API description.

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func decode[T any](t *testing.T, name string) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(fixture(t, name), &out); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return out
}

// Every field a type reads must exist in the server's answer. A field renamed
// or dropped on the server would otherwise decode as empty without a sound.
func assertFieldsPresent(t *testing.T, name string, typ reflect.Type, record map[string]any) {
	t.Helper()
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		tag := strings.Split(field.Tag.Get("json"), ",")[0]
		if tag == "" || tag == "-" {
			continue
		}
		value, ok := record[tag]
		if !ok {
			// `phases` is sent only when one project is fetched.
			if strings.Contains(field.Tag.Get("json"), "omitempty") {
				continue
			}
			t.Errorf("%s: %s reads %q, which the server does not send", name, typ.Name(), tag)
			continue
		}
		inner := field.Type
		for inner.Kind() == reflect.Pointer || inner.Kind() == reflect.Slice {
			inner = inner.Elem()
		}
		if inner.Kind() != reflect.Struct {
			continue
		}
		switch v := value.(type) {
		case map[string]any:
			assertFieldsPresent(t, name+"."+tag, inner, v)
		case []any:
			if len(v) > 0 {
				if first, ok := v[0].(map[string]any); ok {
					assertFieldsPresent(t, name+"."+tag, inner, first)
				}
			}
		}
	}
}

func firstRecord(t *testing.T, name string) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(fixture(t, name), &body); err != nil {
		t.Fatal(err)
	}
	switch data := body["data"].(type) {
	case []any:
		if len(data) == 0 {
			t.Fatalf("%s has no rows to check", name)
		}
		return data[0].(map[string]any)
	case map[string]any:
		return data
	}
	return body
}

func TestTypesReadOnlyFieldsTheServerSends(t *testing.T) {
	cases := []struct {
		fixture string
		typ     any
	}{
		{"meta", Meta{}}, {"me", Me{}},
		{"customers", Customer{}}, {"customer", Customer{}}, {"contacts", Contact{}},
		{"projects", Project{}}, {"project", Project{}},
		{"tasks", Task{}}, {"task", Task{}}, {"project_tasks", Task{}},
		{"notes", Note{}}, {"time_entries", TimeEntry{}},
	}
	for _, tc := range cases {
		assertFieldsPresent(t, tc.fixture, reflect.TypeOf(tc.typ), firstRecord(t, tc.fixture))
	}
}

func TestFixturesDecode(t *testing.T) {
	projects := decode[Page[Project]](t, "projects")
	if len(projects.Data) != 1 || projects.Data[0].Name == "" || projects.Pagination == nil || projects.Pagination.TotalCount != 1 {
		t.Errorf("projects: %+v", projects)
	}

	project := decode[One[Project]](t, "project").Data
	if len(project.Phases) != 1 || project.Phases[0].Status != "active" {
		t.Errorf("project phases: %+v", project.Phases)
	}

	tasks := decode[Page[Task]](t, "project_tasks")
	if tasks.Truncated == nil || *tasks.Truncated || tasks.Pagination != nil {
		t.Errorf("project tasks: truncated=%v pagination=%v", tasks.Truncated, tasks.Pagination)
	}

	me := decode[Me](t, "me")
	if me.Beagle.Email == "" || me.Organisation == nil || len(me.Organisations) == 0 || me.Role == nil {
		t.Errorf("me: %+v", me)
	}

	entries := decode[Page[TimeEntry]](t, "time_entries")
	if entries.Data[0].Minutes != 90 || entries.Data[0].Project.Name == "" {
		t.Errorf("time entries: %+v", entries.Data)
	}

	search := decode[SearchResult](t, "search")
	if search.MinLength == 0 || len(search.Data) == 0 || search.Data[0].Results[0].ID == "" {
		t.Errorf("search: %+v", search)
	}

	if meta := decode[One[Meta]](t, "meta").Data; meta.APIVersion != "v1" {
		t.Errorf("meta: %+v", meta)
	}
}

func TestAgendaFixtureDecodes(t *testing.T) {
	var out struct {
		Data Agenda `json:"data"`
	}
	if err := json.Unmarshal(fixture(t, "agenda"), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Data.Overdue) != 1 || out.Data.Overdue[0].ID == "" || out.Data.DueToday == nil {
		t.Fatalf("agenda = %+v", out.Data)
	}
}
