package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/BeagleSoftwareUK/beagle-cli/internal/api"
)

const (
	customerID = "01a1ee90-ec43-784c-ac3f-5981f4c8a027"
	projectID  = "01a212c9-1759-7c32-adf8-fea26d4effbe"
	taskID     = "01a1eea6-2aa3-772b-9f54-fdbefb878e90"
)

type token string

func (t token) Token(context.Context) (string, error)           { return string(t), nil }
func (t token) Refresh(context.Context, string) (string, error) { return string(t), nil }

type request struct {
	Method, Path, Query string
	Body                map[string]any
}

// harness is the program with a fake server behind it. Messages are fed in
// one at a time and every command they produce is run to the end, so a test
// reads as: press this, see that.
type harness struct {
	t      *testing.T
	m      *Model
	mu     sync.Mutex
	routes map[string]http.HandlerFunc
	seen   []request
	quit   bool
}

func start(t *testing.T) *harness {
	t.Helper()
	h := &harness{t: t, routes: map[string]http.HandlerFunc{}}
	srv := httptest.NewServer(http.HandlerFunc(h.serve))
	t.Cleanup(srv.Close)

	for route, name := range map[string]string{
		"GET /api/v1/customers":                               "customers",
		"GET /api/v1/customers/" + customerID:                 "customer",
		"GET /api/v1/customers/" + customerID + "/contacts":   "contacts",
		"GET /api/v1/projects":                                "projects",
		"GET /api/v1/projects/" + projectID:                   "project",
		"GET /api/v1/projects/" + projectID + "/tasks":        "project_tasks",
		"GET /api/v1/projects/" + projectID + "/time_entries": "time_entries",
		"GET /api/v1/tasks/" + taskID:                         "task",
		"GET /api/v1/notes":                                   "notes",
		"GET /api/v1/search":                                  "search",
	} {
		h.fixture(route, name)
	}
	// /tasks is the agenda or the list, by its scope.
	agenda, tasks := h.read("agenda"), h.read("tasks")
	h.handle("GET /api/v1/tasks", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("scope") == "agenda" {
			io.WriteString(w, agenda)
			return
		}
		io.WriteString(w, tasks)
	})

	var me api.Me
	if err := json.Unmarshal([]byte(h.read("me")), &me); err != nil {
		t.Fatal(err)
	}
	h.m = New(context.Background(), api.New(srv.URL, token("tok")), srv.URL, me)
	h.m.debounce = 0
	h.run(h.m.Init())
	h.send(tea.WindowSizeMsg{Width: 110, Height: 30})
	return h
}

func (h *harness) read(name string) string {
	raw, err := os.ReadFile(filepath.Join("..", "api", "testdata", name+".json"))
	if err != nil {
		h.t.Fatal(err)
	}
	return string(raw)
}

func (h *harness) serve(w http.ResponseWriter, r *http.Request) {
	seen := request{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery}
	json.NewDecoder(r.Body).Decode(&seen.Body)
	h.mu.Lock()
	h.seen = append(h.seen, seen)
	handler := h.routes[r.Method+" "+r.URL.Path]
	h.mu.Unlock()
	if handler == nil {
		w.WriteHeader(http.StatusNotFound)
		io.WriteString(w, `{"errors":{"detail":"not found"}}`)
		return
	}
	handler(w, r)
}

func (h *harness) handle(route string, fn http.HandlerFunc) {
	h.mu.Lock()
	h.routes[route] = fn
	h.mu.Unlock()
}

func (h *harness) reply(route string, status int, body string) {
	h.handle(route, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		io.WriteString(w, body)
	})
}

func (h *harness) fixture(route, name string) { h.reply(route, 200, h.read(name)) }

func (h *harness) last(method, path string) request {
	h.t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := len(h.seen) - 1; i >= 0; i-- {
		if h.seen[i].Method == method && h.seen[i].Path == path {
			return h.seen[i]
		}
	}
	h.t.Fatalf("no %s %s was sent; saw %+v", method, path, h.seen)
	return request{}
}

func (h *harness) count(method, path string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, r := range h.seen {
		if r.Method == method && r.Path == path {
			n++
		}
	}
	return n
}

func (h *harness) send(msg tea.Msg) {
	_, cmd := h.m.Update(msg)
	h.run(cmd)
}

// run executes a command and feeds back what it produces, as the real
// program loop would.
func (h *harness) run(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			h.run(c)
		}
	case tea.QuitMsg:
		h.quit = true
	case appMsg:
		h.send(msg)
	}
}

var named = map[string]tea.KeyPressMsg{
	"enter":     {Code: tea.KeyEnter},
	"esc":       {Code: tea.KeyEscape},
	"tab":       {Code: tea.KeyTab},
	"shift+tab": {Code: tea.KeyTab, Mod: tea.ModShift},
	"up":        {Code: tea.KeyUp},
	"down":      {Code: tea.KeyDown},
	"backspace": {Code: tea.KeyBackspace},
	"ctrl+c":    {Code: 'c', Mod: tea.ModCtrl},
	"ctrl+k":    {Code: 'k', Mod: tea.ModCtrl},
	"ctrl+s":    {Code: 's', Mod: tea.ModCtrl},
}

// press sends keys: a name from the table above, or one character.
func (h *harness) press(keys ...string) {
	h.t.Helper()
	for _, k := range keys {
		if msg, ok := named[k]; ok {
			h.send(msg)
			continue
		}
		runes := []rune(k)
		if len(runes) != 1 {
			h.t.Fatalf("unknown key %q", k)
		}
		h.send(tea.KeyPressMsg{Code: runes[0], Text: k})
	}
}

func (h *harness) typeText(text string) {
	for _, r := range text {
		h.send(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

func (h *harness) screen() string { return ansi.Strip(h.m.render()) }

func (h *harness) sees(parts ...string) {
	h.t.Helper()
	screen := h.screen()
	for _, part := range parts {
		if !strings.Contains(screen, part) {
			h.t.Fatalf("the screen does not show %q:\n%s", part, screen)
		}
	}
}

func (h *harness) seesNot(part string) {
	h.t.Helper()
	if screen := h.screen(); strings.Contains(screen, part) {
		h.t.Fatalf("the screen shows %q:\n%s", part, screen)
	}
}

func TestHomeShowsMyTasks(t *testing.T) {
	h := start(t)
	h.sees("Beagle", "Example Name", "Home", "WHEN", "Overdue", "TSK-00001")
	if q := h.last("GET", "/api/v1/tasks").Query; q != "scope=agenda" {
		t.Errorf("query = %q", q)
	}
}

func TestEveryLineFitsTheWindow(t *testing.T) {
	h := start(t)
	for _, size := range [][2]int{{110, 30}, {60, 12}, {200, 50}} {
		h.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		for _, keys := range [][]string{{"1"}, {"2"}, {"enter"}, {"tab"}, {"?"}, {"esc", "/"}, {"esc", "3", "enter", "n"}, {"esc"}, {"5"}, {"enter"}} {
			h.press(keys...)
			lines := strings.Split(h.screen(), "\n")
			if len(lines) != size[1] {
				t.Errorf("%v after %v: %d lines", size, keys, len(lines))
			}
			for _, line := range lines {
				if w := ansi.StringWidth(line); w > max(40, size[0]) {
					t.Errorf("%v after %v: a line is %d wide: %q", size, keys, w, line)
				}
			}
		}
	}
}

func TestHomeGreetsYouUnderTheLogoWhenThereIsRoom(t *testing.T) {
	h := start(t)
	h.m.now = func() time.Time { return time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC) }
	h.send(tea.WindowSizeMsg{Width: 100, Height: 30})
	h.sees(logo[0], "B E A G L E   C R M", "Good morning, Example", "1 overdue", "0 due today")

	// A short window keeps its lines for the tasks.
	h.send(tea.WindowSizeMsg{Width: 100, Height: 16})
	h.seesNot("Good morning")
	h.sees("TSK-00001")
}

func TestACustomerIsShownAtAGlanceBesideTheList(t *testing.T) {
	h := start(t)
	h.send(tea.WindowSizeMsg{Width: 120, Height: 30})
	h.press("2")
	// The mobile number and the website are on the card, not in the list.
	h.sees("ET  Example Trading Ltd", " Active ", "MOBILE", "07700 900000", "https://example.com")

	h.send(tea.WindowSizeMsg{Width: 90, Height: 30})
	h.seesNot("MOBILE")
	h.sees("Example Trading Ltd")

	h.send(tea.WindowSizeMsg{Width: 120, Height: 30})
	h.press("enter")
	h.sees("mobile 07700 900000", "address 1 Example Street", "Contacts 2")
}

func TestContactsAreAListAndAPersonOpens(t *testing.T) {
	h := start(t)
	h.fixture("GET /api/v1/contacts", "contacts")
	h.press("5")
	h.sees("Contacts", "NAME", "AE  Alex Example", "Example Trading Ltd", "Manager")

	h.press("enter")
	h.sees("Contacts › Alex Example", "Mobile", "07700 900000", "Customer")
	// From the person to the company they work for.
	h.press("G", "enter")
	h.sees("Contacts › Alex Example › Example Trading Ltd")
	h.last("GET", "/api/v1/customers/"+customerID)

	h.press("esc", "esc", "f")
	h.typeText("alex")
	h.press("enter")
	if q := h.last("GET", "/api/v1/contacts").Query; !strings.Contains(q, "search=alex") {
		t.Errorf("contacts query = %q", q)
	}
}

func TestMovingBetweenListsAndIntoARecord(t *testing.T) {
	h := start(t)
	h.press("2")
	h.sees("Customers", "CUSTOMER", "Example Trading Ltd")

	h.press("enter")
	h.sees("Customers › Example Trading Ltd", "Contacts", "Alex Example")
	// This customer's contacts, by the route that returns only those: the
	// contact list itself cannot be narrowed to a customer.
	h.last("GET", "/api/v1/customers/"+customerID+"/contacts")
	if h.count("GET", "/api/v1/contacts") != 0 {
		t.Error("the whole contact list was fetched")
	}

	// Tabs load when first shown.
	if h.count("GET", "/api/v1/notes") != 0 {
		t.Fatal("notes were fetched before their tab was shown")
	}
	h.press("tab", "tab", "tab")
	h.sees("An example note.")
	if q := h.last("GET", "/api/v1/notes").Query; q != "notable_id="+customerID+"&notable_type=customer" {
		t.Errorf("notes query = %q", q)
	}
	h.press("enter") // a note opens in full
	h.sees("› Note", "An example note.")

	h.press("esc", "esc")
	h.sees("CUSTOMER")
	h.seesNot("›")
	h.press("esc") // nothing further back; still there
	h.sees("CUSTOMER")
}

func TestAProjectShowsItsTasksPhasesAndTime(t *testing.T) {
	h := start(t)
	h.press("3", "l")
	h.sees("PR-00001 Example Name", "Tasks", "Phases", "Notes", "Time", "TSK-00001")
	h.press("tab")
	h.sees("PHASE")
	h.press("]", "]")
	h.sees("25/11/2026", "1h30m")
	h.press("shift+tab")
	h.sees("An example note.")
}

func TestVimAndArrowKeysMoveTheCursor(t *testing.T) {
	h := start(t)
	h.press("2")
	p := h.m.top().pane()
	h.press("j")
	if p.cursor != 1 {
		t.Fatalf("j: cursor = %d", p.cursor)
	}
	h.press("down", "down")
	if p.cursor != 1 {
		t.Fatalf("past the end: cursor = %d", p.cursor)
	}
	h.press("k", "up")
	if p.cursor != 0 {
		t.Fatalf("past the start: cursor = %d", p.cursor)
	}
	h.press("G")
	if p.cursor != 1 {
		t.Fatalf("G: cursor = %d", p.cursor)
	}
	h.press("g")
	if p.cursor != 0 {
		t.Fatalf("g: cursor = %d", p.cursor)
	}
}

func TestTheNextPageIsFetchedNearTheEnd(t *testing.T) {
	h := start(t)
	h.handle("GET /api/v1/customers", func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		fmt.Fprintf(w, `{"data":[{"id":"c%s","business_name":"Customer %s"}],"pagination":{"has_next_page":%t}}`, page, page, page != "3")
	})
	h.press("2")
	h.sees("Customer 1")
	h.press("j", "j", "j", "j")
	h.sees("Customer 2", "Customer 3")
	if n := h.count("GET", "/api/v1/customers"); n != 3 {
		t.Errorf("%d pages fetched", n)
	}
}

func TestFilterAsksTheServerOrNarrowsTheRows(t *testing.T) {
	h := start(t)
	h.press("2", "f")
	h.typeText("harbour")
	h.sees("Filter harbour")
	h.press("enter")
	if q := h.last("GET", "/api/v1/customers").Query; !strings.Contains(q, "search=harbour") {
		t.Errorf("customers query = %q", q)
	}
	h.sees("Filtered by “harbour”")
	h.press("esc")
	if q := h.last("GET", "/api/v1/customers").Query; strings.Contains(q, "search=") {
		t.Errorf("after clearing: %q", q)
	}

	// Tasks have no server search: the rows on screen are narrowed.
	h.press("4")
	h.sees("TSK-00001")
	before := h.count("GET", "/api/v1/tasks")
	h.press("f")
	h.typeText("zzz")
	h.sees("Nothing matches “zzz”.")
	h.press("esc")
	h.sees("TSK-00001")
	if h.count("GET", "/api/v1/tasks") != before {
		t.Error("filtering tasks went to the server")
	}
}

func TestSearchJumpsToARecord(t *testing.T) {
	h := start(t)
	h.press("/")
	h.sees("Search", "Type at least two characters.")
	h.typeText("q") // a letter that is a command elsewhere is just text here
	if h.quit {
		t.Fatal("typing q in the search quit the program")
	}
	h.typeText("uay")
	h.sees("project", "Example title")
	if q := h.last("GET", "/api/v1/search").Query; q != "q=quay&type=customer%2Cproject%2Ctask" {
		t.Errorf("search query = %q", q)
	}
	h.press("enter")
	h.sees("PR-00001 Example Name", "TSK-00001")
	h.seesNot("Type at least")
	h.press("esc")
	h.sees("Home")
}

func TestCompleteAndReopenATask(t *testing.T) {
	h := start(t)
	h.reply("POST /api/v1/tasks/"+taskID+"/complete", 200, `{"data":{"id":"`+taskID+`"}}`)
	h.press("4", "x")
	h.sees("Completed TSK-00001 Example Name.")
	h.last("POST", "/api/v1/tasks/"+taskID+"/complete")
	if n := h.count("GET", "/api/v1/tasks"); n < 3 { // agenda, list, list again
		t.Errorf("the list was not reloaded after the change (%d fetches)", n)
	}

	done := strings.Replace(h.read("tasks"), `"completed": false`, `"completed": true`, 1)
	h.reply("GET /api/v1/tasks", 200, done)
	h.reply("POST /api/v1/tasks/"+taskID+"/reopen", 200, `{"data":{"id":"`+taskID+`"}}`)
	h.press("r", "x")
	h.sees("Reopened TSK-00001 Example Name.")

	h.press("2", "x")
	h.sees("Move to a task first.")
}

func TestAStaleChangeShowsTheRecordAsItStands(t *testing.T) {
	h := start(t)
	h.reply("POST /api/v1/tasks/"+taskID+"/complete", 409, `{"errors":{"detail":"stale_record"},"current":{"id":"`+taskID+`"}}`)
	h.press("4")
	before := h.count("GET", "/api/v1/tasks")
	h.press("x")
	h.sees("changed by someone else")
	if h.count("GET", "/api/v1/tasks") != before+1 {
		t.Error("the list was not fetched again")
	}
}

func TestNewTaskOnAProject(t *testing.T) {
	h := start(t)
	h.m.now = func() time.Time { return time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC) }
	h.reply("POST /api/v1/tasks", 201, `{"data":{"id":"t9","task_number":"TSK-00009","name":"Order the cable"}}`)
	h.press("3", "enter", "n")
	h.sees("New task on PR-00001 Example Name", "Name", "Due")

	h.press("ctrl+s") // nothing typed
	h.sees("Name is needed.")
	h.typeText("Order the cable")
	h.press("tab")
	h.typeText("someday")
	h.press("tab", "enter")
	h.sees("is not a date")
	if h.count("POST", "/api/v1/tasks") != 0 {
		t.Fatal("a task was sent with a bad date")
	}
	h.press("shift+tab")
	for range "someday" {
		h.press("backspace")
	}
	h.typeText("27/11/2026") // typed the UK way, sent the server's way
	h.press("ctrl+s")

	h.sees("Added TSK-00009 Order the cable.")
	h.seesNot("New task on")
	body := h.last("POST", "/api/v1/tasks").Body["task"].(map[string]any)
	if body["name"] != "Order the cable" || body["due_date"] != "2026-11-27" || body["project_id"] != projectID {
		t.Errorf("sent %v", body)
	}
}

func TestAFormKeepsWhatWasTypedWhenTheServerRefuses(t *testing.T) {
	h := start(t)
	h.reply("POST /api/v1/tasks", 422, `{"errors":{"name":["is too long"]}}`)
	h.press("n")
	h.typeText("A very long name")
	h.press("ctrl+s")
	h.sees("New task", "Not saved: name is too long.", "A very long name")
	h.press("esc")
	h.seesNot("New task")
}

func TestAddNoteGoesOnTheRecordTheScreenIsAbout(t *testing.T) {
	h := start(t)
	h.reply("POST /api/v1/notes", 201, `{"data":{"id":"n1"}}`)
	h.press("a")
	h.sees("Open a customer or a project to add a note to it.")

	h.press("3", "enter") // a project, cursor on one of its tasks
	h.press("a")
	h.sees("Note on PR-00001 Example Name")
	h.typeText("Called; delivery is Tuesday.")
	h.press("enter")
	h.sees("Note added to PR-00001 Example Name.")
	body := h.last("POST", "/api/v1/notes").Body
	if body["notable_type"] != "project" || body["notable_id"] != projectID ||
		body["note"].(map[string]any)["content"] != "Called; delivery is Tuesday." {
		t.Errorf("sent %v", body)
	}
}

func TestALongNoteIsWrittenInTheEditor(t *testing.T) {
	h := start(t)
	h.reply("POST /api/v1/notes", 201, `{"data":{"id":"n1"}}`)
	var path string
	write := "Line one.\n\nLine two.\n"
	h.m.runEditor = func(p string, done func(error) tea.Msg) tea.Cmd {
		path = p
		return func() tea.Msg {
			os.WriteFile(p, []byte(write), 0o600)
			return done(nil)
		}
	}
	h.press("2", "enter", "e")
	h.sees("Note added to Example Trading Ltd.")
	body := h.last("POST", "/api/v1/notes").Body
	if body["notable_type"] != "customer" || body["note"].(map[string]any)["content"] != "Line one.\n\nLine two." {
		t.Errorf("sent %v", body)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the draft was left behind at %s", path)
	}

	// Closing the editor with nothing written adds nothing.
	write = "  \n"
	h.press("e")
	h.sees("Nothing was written")
	if h.count("POST", "/api/v1/notes") != 1 {
		t.Error("an empty note was sent")
	}
}

func TestLogTime(t *testing.T) {
	h := start(t)
	h.m.now = func() time.Time { return time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC) }
	path := "/api/v1/projects/" + projectID + "/time_entries"
	h.reply("POST "+path, 201, `{"data":{"id":"e1","entry_date":"2026-11-26","minutes":90,"project_id":"`+projectID+`"}}`)

	h.press("t")
	h.sees("Time is logged on a project.")

	h.press("3", "t") // from the list, on the project under the cursor
	h.sees("Log time on PR-00001 Example Name")
	h.typeText("soon")
	h.press("ctrl+s")
	h.sees("is not a duration")
	for range "soon" {
		h.press("backspace")
	}
	h.typeText("1h30m")
	h.press("tab", "tab")
	h.typeText("Site visit")
	h.press("enter")
	h.sees("Logged 1h30m on 26/11/2026.")
	body := h.last("POST", path).Body["time_entry"].(map[string]any)
	if body["minutes"] != float64(90) || body["entry_date"] != "2026-11-26" || body["note"] != "Site visit" {
		t.Errorf("sent %v", body)
	}
}

func TestCommandListRunsACommandByName(t *testing.T) {
	h := start(t)
	h.press(":")
	h.sees("Commands", "New task", "Log time")
	h.typeText("proj")
	h.seesNot("Log time")
	h.press("enter")
	h.sees("PROJECT", "PR-00001")

	h.press("ctrl+k")
	h.sees("Commands")
	h.press("esc")
	h.seesNot("Commands")
}

func TestHelpListsTheKeys(t *testing.T) {
	h := start(t)
	h.press("?")
	h.sees("Keys", "Complete or reopen task", "Search everything", "next, previous tab")
	h.press("j")
	h.seesNot("Any key closes this.")

	// In a short window the box is still closed and still says how to leave.
	h.send(tea.WindowSizeMsg{Width: 80, Height: 14})
	h.press("?")
	h.sees("Any key closes this.", "╰")
}

func TestErrorsAreSaidInWords(t *testing.T) {
	h := start(t)
	h.reply("GET /api/v1/customers", 403, `{"errors":{"detail":"forbidden"}}`)
	h.press("2")
	h.sees("You are not allowed to do that here.")

	h.reply("GET /api/v1/projects", 401, `{"errors":{"detail":"unauthorized"}}`)
	h.press("3")
	h.sees("Your session has ended.")

	h.reply("GET /api/v1/projects/"+projectID, 404, `{"errors":{"detail":"not found"}}`)
	h.fixture("GET /api/v1/projects", "projects")
	h.press("r", "enter")
	h.sees("That is not there any more")
}

func TestAnUnreachableServerIsShownAndRecovers(t *testing.T) {
	h := start(t)
	good := h.m.client.BaseURL
	h.m.client.BaseURL = "http://127.0.0.1:1"
	h.press("2")
	h.sees("cannot reach the server", "Press r to try again.")
	h.m.client.BaseURL = good
	h.press("r")
	h.sees("Example Trading Ltd")
	h.seesNot("cannot reach the server")
}

func TestAnAnswerToAScreenThatWasLeftIsDropped(t *testing.T) {
	h := start(t)
	// An answer for a screen no longer on the stack changes nothing.
	h.press("2")
	h.send(paneMsg{screen: 1, pane: 0, gen: 0, page: 1, rows: []row{{cells: []string{"GHOST"}}}})
	h.seesNot("GHOST")
	// Nor does an answer to a request made before a reload.
	p := h.m.top().pane()
	h.send(paneMsg{screen: h.m.top().id, pane: 0, gen: p.gen - 1, page: 1, rows: []row{{cells: []string{"GHOST"}}}})
	h.seesNot("GHOST")
}

func TestQuit(t *testing.T) {
	h := start(t)
	h.press("q")
	if !h.quit {
		t.Fatal("q did not quit")
	}
	h = start(t)
	h.press("n")
	h.typeText("q")
	if h.quit {
		t.Fatal("typing q into a form quit the program")
	}
	h.press("ctrl+c")
	if !h.quit {
		t.Fatal("ctrl+c did not quit")
	}
}

func TestATabIsFetchedOnceHoweverOftenItIsShown(t *testing.T) {
	h := start(t)
	h.press("2", "enter", "tab", "tab", "tab") // contacts, projects, tasks, notes
	h.press("tab", "shift+tab", "tab", "shift+tab")
	if n := h.count("GET", "/api/v1/notes"); n != 1 {
		t.Errorf("notes fetched %d times", n)
	}
	h.sees("An example note.")
	if n := strings.Count(h.screen(), "An example note."); n != 1 {
		t.Errorf("the note is listed %d times", n)
	}
}

func TestOnACustomerANoteGoesOnTheCustomerAndTimeOnTheProjectUnderTheCursor(t *testing.T) {
	h := start(t)
	h.press("2", "enter", "tab") // the customer's projects, cursor on one
	h.sees("PR-00001")
	h.press("a")
	h.sees("Note on Example Trading Ltd")
	h.press("esc", "t")
	h.sees("Log time on PR-00001 Example Name")
}

func TestAWriteFinishingLeavesAnotherFormAlone(t *testing.T) {
	h := start(t)
	h.press("4", "n")
	h.typeText("Half typed")
	// A complete started before the form was opened lands now.
	h.send(doneMsg{text: "Completed TSK-00001."})
	h.sees("New task", "Half typed")
	// And one that failed does not put its error in this form.
	h.send(doneMsg{err: &api.Error{Status: 403}})
	h.sees("New task", "Half typed")
	if f := h.m.overlay.(*form); f.err != "" {
		t.Errorf("the form shows %q", f.err)
	}
}

func TestANewTaskJoinsTheProjectEvenBeforeTheProjectHasLoaded(t *testing.T) {
	h := start(t)
	h.reply("GET /api/v1/projects/"+projectID, 503, `{"errors":{"detail":"busy"}}`)
	h.reply("POST /api/v1/tasks", 201, `{"data":{"id":"t9","task_number":"TSK-00009","name":"Order the cable"}}`)
	h.press("3", "enter", "n")
	h.sees("New task on PR-00001 Example Name")
	h.typeText("Order the cable")
	h.press("ctrl+s")
	if body := h.last("POST", "/api/v1/tasks").Body["task"].(map[string]any); body["project_id"] != projectID {
		t.Errorf("sent %v", body)
	}
	h.press("a")
	h.sees("Note on PR-00001 Example Name")
}

func TestAnAnswerToAnEarlierSearchIsNotShown(t *testing.T) {
	h := start(t)
	h.reply("GET /api/v1/search", 200, `{"data":[],"min_length":2}`)
	h.press("/")
	h.typeText("acme")
	earlier := h.m.overlay.(*searchOverlay).seq
	h.press("esc", "/")
	h.typeText("bolt")
	var late api.SearchResult
	json.Unmarshal([]byte(h.read("search")), &late)
	h.send(searchMsg{seq: earlier, result: late})
	h.seesNot("Example title")
	h.sees("Nothing matches “bolt”.")
}

// manyTasks serves three pages of five tasks.
func manyTasks(h *harness) {
	h.handle("GET /api/v1/tasks", func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		var rows []string
		for i := 1; i <= 5; i++ {
			rows = append(rows, fmt.Sprintf(`{"id":"p%st%d","task_number":"T-%s-%d","name":"Task %s.%d","completed":false}`, page, i, page, i, page, i))
		}
		fmt.Fprintf(w, `{"data":[%s],"pagination":{"has_next_page":%t}}`, strings.Join(rows, ","), page != "3")
	})
}

func TestAWriteKeepsYourPlaceInTheList(t *testing.T) {
	h := start(t)
	manyTasks(h)
	h.reply("POST /api/v1/tasks/p2t3/complete", 200, `{"data":{"id":"p2t3"}}`)
	h.press("4")
	for i := 0; i < 7; i++ {
		h.press("j")
	}
	p := h.m.top().pane()
	if r, _ := p.selected(); r.data.(api.Task).ID != "p2t3" {
		t.Fatalf("on %+v", r.cells)
	}
	h.press("x")
	h.sees("Completed T-2-3 Task 2.3.")
	if r, _ := p.selected(); p.cursor != 7 || r.data.(api.Task).ID != "p2t3" || len(p.rows) < 10 {
		t.Errorf("after the write: cursor=%d rows=%d", p.cursor, len(p.rows))
	}
}

func TestFilteringRowsHeldHereFetchesTheRestFirst(t *testing.T) {
	h := start(t)
	manyTasks(h)
	h.press("4", "f")
	h.typeText("Task 3.4")
	h.press("enter")
	h.sees("T-3-4")
	h.seesNot("Nothing matches")
}

func TestALaterPageFailingKeepsTheRowsAlreadyShown(t *testing.T) {
	h := start(t)
	manyTasks(h)
	h.press("4")
	h.reply("GET /api/v1/tasks", 500, `{"errors":{"detail":"boom"}}`)
	h.press("j")
	h.sees("Task 1.1", "The server said no")
}

func TestTheCursorInTheCommandListIsAlwaysOnARowYouCanSee(t *testing.T) {
	h := start(t)
	h.send(tea.WindowSizeMsg{Width: 80, Height: 14})
	h.press(":")
	last := h.m.commands()[len(h.m.commands())-1].name
	h.seesNot(last)
	for range h.m.commands() {
		h.press("down")
	}
	h.sees(last)

	// The same in the search results.
	h.press("esc")
	var hits []string
	for i := 0; i < 12; i++ {
		hits = append(hits, fmt.Sprintf(`{"id":"h%d","title":"Hit %02d"}`, i, i))
	}
	h.reply("GET /api/v1/search", 200, `{"data":[{"entity":"task","results":[`+strings.Join(hits, ",")+`]}],"min_length":2}`)
	h.press("/")
	h.typeText("hit")
	h.seesNot("Hit 11")
	for i := 0; i < 11; i++ {
		h.press("down")
	}
	h.sees("Hit 11")
}

func TestTextFromTheServerCannotDriveTheTerminal(t *testing.T) {
	h := start(t)
	evil := `\u001b]0;owned\u0007\u001b[2JTitle\r\nmore`
	h.reply("GET /api/v1/tasks", 200, `{"data":[{"id":"`+taskID+`","task_number":"TSK-1","name":"`+evil+`","completed":false}]}`)
	h.reply("GET /api/v1/tasks/"+taskID, 200, `{"data":{"id":"`+taskID+`","task_number":"TSK-1","name":"`+evil+`","description":"`+evil+`"}}`)
	h.reply("GET /api/v1/search", 200, `{"data":[{"entity":"task","results":[{"id":"`+taskID+`","title":"`+evil+`"}]}],"min_length":2}`)
	check := func(where string) {
		t.Helper()
		raw := h.m.render()
		for _, bad := range []string{"\x1b]0", "\x07", "\x1b[2J", "\r"} {
			if strings.Contains(raw, bad) {
				t.Errorf("%s: the screen carries %q", where, bad)
			}
		}
		if !strings.Contains(ansi.Strip(raw), "Title") {
			t.Errorf("%s: the text itself is gone", where)
		}
	}
	h.press("4")
	check("list")
	h.press("enter")
	check("record")
	h.press("/")
	h.typeText("tit")
	check("search")
}

func TestGoingBackShowsWhatChanged(t *testing.T) {
	h := start(t)
	h.reply("POST /api/v1/tasks/"+taskID+"/complete", 200, `{"data":{"id":"`+taskID+`"}}`)
	h.press("enter") // the task, from Home
	h.sees("Home › TSK-00001")
	before := h.count("GET", "/api/v1/tasks")
	h.press("x")
	if h.count("GET", "/api/v1/tasks") != before {
		t.Fatal("Home was fetched while it was not in view")
	}
	h.press("esc")
	if h.count("GET", "/api/v1/tasks") != before+1 {
		t.Error("Home was not fetched again on coming back to it")
	}
	h.press("enter", "esc") // nothing changed this time
	if h.count("GET", "/api/v1/tasks") != before+1 {
		t.Error("Home was fetched again with nothing changed")
	}
}

func TestTheEditorCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the shell form is for Unix")
	}
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "   ") // set, but to nothing
	if got := editorCommand("/tmp/n.md").Args; got[2] != `vi "$1"` || got[4] != "/tmp/n.md" {
		t.Errorf("args = %q", got)
	}
	// A path with spaces, quoted as the shell expects, with an argument.
	dir := filepath.Join(t.TempDir(), "My Editor")
	os.MkdirAll(dir, 0o755)
	script := filepath.Join(dir, "edit")
	os.WriteFile(script, []byte("#!/bin/sh\nprintf '%s' \"$1\" > \"$2\"\n"), 0o755)
	note := filepath.Join(t.TempDir(), "note.md")
	t.Setenv("EDITOR", `"`+script+`" --wait`)
	if out, err := editorCommand(note).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if got, _ := os.ReadFile(note); string(got) != "--wait" {
		t.Errorf("the editor wrote %q", got)
	}
}

func TestTasksAndProjectsShowTheirStateAtAGlance(t *testing.T) {
	h := start(t)
	h.m.now = func() time.Time { return time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC) }
	h.send(tea.WindowSizeMsg{Width: 124, Height: 32})

	// A task that is late says by how much, on the card beside the list.
	h.press("4")
	h.sees(" To do ", "DUE", "18/11/2026 · 8 days late", "ASSIGNED TO")
	// In a narrow window there is no card, and the list keeps its columns.
	h.send(tea.WindowSizeMsg{Width: 90, Height: 32})
	h.seesNot("days late")
	h.sees(" To do ", "18/11/2026")

	h.send(tea.WindowSizeMsg{Width: 124, Height: 32})
	h.press("enter")
	h.sees("due 18/11/2026 · 8 days late", "assigned to Example Name", "An example description.")

	h.press("3")
	h.sees(" Draft ", "EN    Example Name")
	h.press("enter")
	h.sees("phases", "0/1", "● Example Name", "tasks", "Tasks 1")
}

func TestAProjectReadyToInvoiceHasItsOwnState(t *testing.T) {
	state, colour := projectState(api.Project{Status: "ready_to_invoice"})
	if state != "Ready to invoice" || colour != toneInfo {
		t.Errorf("ready_to_invoice is %q in tone %d", state, colour)
	}
	if !projectOpen(api.Project{Status: "ready_to_invoice"}) {
		t.Error("a project ready to invoice is not open")
	}
}

func TestADueDayIsColouredOnlyWhileTheTaskIsOpen(t *testing.T) {
	st := newStyles(true)
	late := row{cells: []string{"a", "18/11/2026"}, due: "2026-11-18", dueCol: 1}
	for today, want := range map[string]tone{"2026-11-26": toneBad, "2026-11-18": toneWarn, "2026-11-01": toneNone} {
		if got := late.toneAt(1, today); got != want {
			t.Errorf("due 18th, today %s: tone %d, want %d", today, got, want)
		}
	}
	done := true
	if r := taskRow(api.Task{Completed: &done, DueDate: &late.due}); r.toneAt(3, "2026-11-26") != toneNone {
		t.Error("a finished task's due day is still shown as late")
	}
	if got := ansi.Strip(meter(st, 1, 4, 8)); ansi.StringWidth(got) != 8 {
		t.Errorf("meter is %d wide", ansi.StringWidth(got))
	}
}

func TestAListIsHeadedAndTheListsAreDownTheSideLikeTheApp(t *testing.T) {
	h := start(t)
	h.send(tea.WindowSizeMsg{Width: 124, Height: 32})
	h.press("3")
	// The page's name in spaced capitals, how many, and the lists down the side.
	h.sees("P R O J E C T S", "1 projects", "+ New task  n", " 3 Projects ", "Search  /")
	lines := strings.Split(h.screen(), "\n")
	if !strings.HasPrefix(lines[2], "  1 Home") {
		t.Errorf("the rail does not start with Home: %q", lines[2])
	}

	// A narrow window has no room for the rail: the lists stay in the top bar.
	h.send(tea.WindowSizeMsg{Width: 90, Height: 32})
	h.sees("1 Home  2 Customers  3 Projects", "P R O J E C T S")
	if strings.HasPrefix(strings.Split(h.screen(), "\n")[2], "  1 Home") {
		t.Error("the rail is shown in a narrow window")
	}

	// A short one keeps its lines for the list.
	h.send(tea.WindowSizeMsg{Width: 90, Height: 16})
	h.seesNot("P R O J E C T S")
	h.sees("PR-00001")
}
