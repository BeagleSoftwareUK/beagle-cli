package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/BeagleSoftwareUK/beagle-cli/internal/api"
	"github.com/BeagleSoftwareUK/beagle-cli/internal/auth"
	"github.com/BeagleSoftwareUK/beagle-cli/internal/config"
	"github.com/BeagleSoftwareUK/beagle-cli/internal/upgrade"
	"github.com/BeagleSoftwareUK/beagle-cli/internal/version"
)

// world is a fake Beagle CRM plus a private config directory signed in to it.
type world struct {
	t      *testing.T
	srv    *httptest.Server
	mu     sync.Mutex
	routes map[string]http.HandlerFunc
	seen   []request
	store  *auth.FileStore
}

type request struct {
	Method, Path, Query, Auth, Key string
	Body                           map[string]any
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, routes: map[string]http.HandlerFunc{}}
	w.srv = httptest.NewServer(http.HandlerFunc(w.serve))
	t.Cleanup(w.srv.Close)

	dir := t.TempDir()
	t.Setenv("BEAGLE_CONFIG_DIR", dir)
	t.Setenv("BEAGLE_HOST", "")
	if err := config.Save(config.Config{Host: w.srv.URL, CredentialStorage: config.StorageFile}); err != nil {
		t.Fatal(err)
	}
	w.store = &auth.FileStore{Path: filepath.Join(dir, "credentials.json")}
	w.signIn("access-0", 20*time.Minute)

	w.fixture("GET /api/v1/me", "me")
	w.fixture("GET /api/v1/meta", "meta")
	return w
}

func (w *world) signIn(access string, life time.Duration) {
	w.store.Save(w.srv.URL, auth.Credentials{
		AccessToken: access, RefreshToken: "refresh-0",
		AccessExpiresAt: time.Now().Add(life), RefreshExpiresAt: time.Now().Add(24 * time.Hour),
	})
}

func (w *world) serve(rw http.ResponseWriter, r *http.Request) {
	seen := request{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery,
		Auth: r.Header.Get("Authorization"), Key: r.Header.Get("Idempotency-Key")}
	json.NewDecoder(r.Body).Decode(&seen.Body)
	w.mu.Lock()
	w.seen = append(w.seen, seen)
	handler := w.routes[r.Method+" "+r.URL.Path]
	w.mu.Unlock()
	if handler == nil {
		rw.WriteHeader(http.StatusNotFound)
		io.WriteString(rw, `{"errors":{"detail":"not found"}}`)
		return
	}
	handler(rw, r)
}

func (w *world) handle(route string, h http.HandlerFunc) {
	w.mu.Lock()
	w.routes[route] = h
	w.mu.Unlock()
}

func (w *world) reply(route string, status int, body string) {
	w.handle(route, func(rw http.ResponseWriter, _ *http.Request) {
		rw.WriteHeader(status)
		io.WriteString(rw, body)
	})
}

// fixture serves one of the recorded answers the api package is tested on.
func (w *world) fixture(route, name string) {
	raw, err := os.ReadFile(filepath.Join("..", "api", "testdata", name+".json"))
	if err != nil {
		w.t.Fatal(err)
	}
	w.reply(route, 200, string(raw))
}

// found makes the search return one hit of a kind, as reference lookup needs.
func (w *world) found(kind, id, title, subtitle string) {
	w.reply("GET /api/v1/search", 200, fmt.Sprintf(
		`{"data":[{"entity":%q,"results":[{"id":%q,"title":%q,"subtitle":%q}]}],"min_length":2}`, kind, id, title, subtitle))
}

func (w *world) last(method, path string) request {
	w.t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	for i := len(w.seen) - 1; i >= 0; i-- {
		if w.seen[i].Method == method && w.seen[i].Path == path {
			return w.seen[i]
		}
	}
	w.t.Fatalf("no %s %s was sent; saw %+v", method, path, w.seen)
	return request{}
}

func (w *world) run(args ...string) (code int, stdout, stderr string) {
	return w.runWith(nil, args...)
}

func (w *world) runWith(setup func(*App), args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	root, app := NewRoot(&out, &errOut)
	if setup != nil {
		setup(app)
	}
	code := app.execute(context.Background(), root, args)
	return code, out.String(), errOut.String()
}

func TestWhoami(t *testing.T) {
	w := newWorld(t)
	code, out, _ := w.run("whoami")
	if code != ExitOK || !strings.Contains(out, "person@example.com") || !strings.Contains(out, w.srv.URL) {
		t.Fatalf("code=%d out=%s", code, out)
	}
	if got := w.last("GET", "/api/v1/me").Auth; got != "Bearer access-0" {
		t.Errorf("authorization = %q", got)
	}
}

func TestListsPrintATableOrTheServersJSON(t *testing.T) {
	w := newWorld(t)
	w.fixture("GET /api/v1/projects", "projects")

	code, out, _ := w.run("projects", "list", "--status", "active", "--page-size", "5")
	if code != ExitOK || !strings.Contains(out, "REF") || !strings.Contains(out, "PR-00001") {
		t.Fatalf("code=%d out=%s", code, out)
	}
	if q := w.last("GET", "/api/v1/projects").Query; q != "page_size=5&status=active" {
		t.Errorf("query = %q", q)
	}

	code, out, _ = w.run("projects", "list", "--json")
	var page struct {
		Data       []map[string]any `json:"data"`
		Pagination map[string]any   `json:"pagination"`
	}
	if code != ExitOK || json.Unmarshal([]byte(out), &page) != nil || len(page.Data) != 1 {
		t.Fatalf("code=%d out=%s", code, out)
	}
	// Fields this client does not model still reach a script.
	if _, ok := page.Data[0]["inserted_at"]; !ok || page.Pagination["total_count"] != float64(1) {
		t.Errorf("--json dropped fields: %v", page)
	}
}

func TestAllFollowsEveryPage(t *testing.T) {
	w := newWorld(t)
	w.handle("GET /api/v1/customers", func(rw http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		fmt.Fprintf(rw, `{"data":[{"id":"c%s","business_name":"Customer %s"}],"pagination":{"current_page":%s,"total_pages":3,"total_count":3,"has_next_page":%t}}`,
			page, page, page, page != "3")
	})
	code, out, _ := w.run("customers", "list", "--all")
	if code != ExitOK || !strings.Contains(out, "Customer 1") || !strings.Contains(out, "Customer 3") {
		t.Fatalf("code=%d out=%s", code, out)
	}
}

func TestARecordIsFoundByItsReference(t *testing.T) {
	w := newWorld(t)
	w.found("task", "01a1eea6-2aa3-772b-9f54-fdbefb878e90", "Example title", "TSK-00001")
	w.fixture("GET /api/v1/tasks/01a1eea6-2aa3-772b-9f54-fdbefb878e90", "task")

	code, out, _ := w.run("tasks", "show", "TSK-00001")
	if code != ExitOK || !strings.Contains(out, "TSK-00001") {
		t.Fatalf("code=%d out=%s", code, out)
	}
	if q := w.last("GET", "/api/v1/search").Query; q != "q=TSK-00001&type=task" {
		t.Errorf("search query = %q", q)
	}
}

func TestAnIDIsUsedWithoutASearch(t *testing.T) {
	w := newWorld(t)
	id := "01a1eea6-2aa3-772b-9f54-fdbefb878e90"
	w.fixture("GET /api/v1/tasks/"+id, "task")
	if code, _, errOut := w.run("tasks", "show", id); code != ExitOK {
		t.Fatalf("code=%d err=%s", code, errOut)
	}
	for _, r := range w.seen {
		if r.Path == "/api/v1/search" {
			t.Fatal("an id was looked up by search")
		}
	}
}

func TestAnAmbiguousReferenceIsRefusedNotGuessed(t *testing.T) {
	w := newWorld(t)
	w.reply("GET /api/v1/search", 200, `{"data":[{"entity":"project","results":[
		{"id":"p1","title":"Harbour Lane Bakery","subtitle":"PR-00001"},
		{"id":"p2","title":"Harbour Lane Cafe","subtitle":"PR-00002"}]}],"min_length":2}`)

	code, _, errOut := w.run("projects", "show", "harbour")
	if code != ExitUsage || !strings.Contains(errOut, "more than one project") || !strings.Contains(errOut, "PR-00002") {
		t.Fatalf("code=%d err=%s", code, errOut)
	}

	// Typing the reference exactly picks that one, whatever else matched.
	w.fixture("GET /api/v1/projects/p2", "project")
	if code, _, errOut := w.run("projects", "show", "pr-00002"); code != ExitOK {
		t.Fatalf("code=%d err=%s", code, errOut)
	}
}

func TestNothingMatchingIsNotFound(t *testing.T) {
	w := newWorld(t)
	w.reply("GET /api/v1/search", 200, `{"data":[],"min_length":2}`)
	code, _, errOut := w.run("tasks", "show", "no-such-task")
	if code != ExitNotFound || !strings.Contains(errOut, `no task matches "no-such-task"`) {
		t.Fatalf("code=%d err=%s", code, errOut)
	}
}

func TestTasksAdd(t *testing.T) {
	w := newWorld(t)
	now = func() time.Time { return time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { now = time.Now })
	w.found("project", "p1", "Harbour Lane Bakery", "PR-00001")
	w.reply("POST /api/v1/tasks", 201, `{"data":{"id":"t9","task_number":"TSK-00009","name":"Order cable","lock_version":1}}`)

	code, out, errOut := w.run("tasks", "add", "Order cable", "--due", "tomorrow", "--project", "PR-00001")
	if code != ExitOK || !strings.Contains(out, "Added TSK-00009 Order cable.") {
		t.Fatalf("code=%d out=%s err=%s", code, out, errOut)
	}
	sent := w.last("POST", "/api/v1/tasks")
	task := sent.Body["task"].(map[string]any)
	if task["name"] != "Order cable" || task["due_date"] != "2026-11-27" || task["project_id"] != "p1" || task["status"] != "todo" {
		t.Errorf("sent %v", task)
	}
	if sent.Key == "" {
		t.Error("a create was sent without an Idempotency-Key")
	}
}

func TestTasksDoneAndReopen(t *testing.T) {
	w := newWorld(t)
	id := "01a1eea6-2aa3-772b-9f54-fdbefb878e90"
	w.fixture("POST /api/v1/tasks/"+id+"/complete", "task")
	w.fixture("POST /api/v1/tasks/"+id+"/reopen", "task")

	if code, out, _ := w.run("tasks", "done", id); code != ExitOK || !strings.HasPrefix(out, "Completed TSK-00001") {
		t.Fatalf("code=%d out=%s", code, out)
	}
	if code, out, _ := w.run("tasks", "reopen", id); code != ExitOK || !strings.HasPrefix(out, "Reopened TSK-00001") {
		t.Fatalf("code=%d out=%s", code, out)
	}
}

func TestTimeAdd(t *testing.T) {
	w := newWorld(t)
	now = func() time.Time { return time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { now = time.Now })
	w.found("project", "p1", "Harbour Lane Bakery", "PR-00001")
	w.reply("POST /api/v1/projects/p1/time_entries", 201,
		`{"data":{"id":"e1","entry_date":"2026-11-25","minutes":90,"billable":false,"project_id":"p1"}}`)

	code, out, errOut := w.run("time", "add", "PR-00001", "1h30m", "--date", "yesterday", "--note", "Site visit", "--non-billable")
	if code != ExitOK || !strings.Contains(out, "Logged 1h30m on 25/11/2026.") {
		t.Fatalf("code=%d out=%s err=%s", code, out, errOut)
	}
	entry := w.last("POST", "/api/v1/projects/p1/time_entries").Body["time_entry"].(map[string]any)
	if entry["minutes"] != float64(90) || entry["entry_date"] != "2026-11-25" || entry["note"] != "Site visit" || entry["billable"] != false {
		t.Errorf("sent %v", entry)
	}

	// A bad duration is caught before anything is sent.
	before := len(w.seen)
	if code, _, _ := w.run("time", "add", "PR-00001", "soon"); code != ExitUsage || len(w.seen) != before {
		t.Errorf("code=%d requests=%d", code, len(w.seen)-before)
	}
}

func TestNotes(t *testing.T) {
	w := newWorld(t)
	w.found("customer", "c1", "Example Trading Ltd", "")
	w.fixture("GET /api/v1/notes", "notes")
	w.reply("POST /api/v1/notes", 201, `{"data":{"id":"n1","content":"Rang back","inserted_at":"2026-11-26T09:00:00Z"}}`)

	if code, out, _ := w.run("notes", "list", "--customer", "Example Trading"); code != ExitOK || !strings.Contains(out, "An example note.") {
		t.Fatalf("code=%d out=%s", code, out)
	}
	if q := w.last("GET", "/api/v1/notes").Query; q != "notable_id=c1&notable_type=customer" {
		t.Errorf("query = %q", q)
	}

	if code, _, errOut := w.run("notes", "add", "Rang back", "--customer", "Example Trading"); code != ExitOK {
		t.Fatalf("code=%d err=%s", code, errOut)
	}
	sent := w.last("POST", "/api/v1/notes").Body
	if sent["notable_type"] != "customer" || sent["notable_id"] != "c1" || sent["note"].(map[string]any)["content"] != "Rang back" {
		t.Errorf("sent %v", sent)
	}

	if code, _, errOut := w.run("notes", "add", "Orphan"); code != ExitUsage || !strings.Contains(errOut, "--customer") {
		t.Errorf("code=%d err=%s", code, errOut)
	}
}

func TestExitCodes(t *testing.T) {
	w := newWorld(t)
	id := "01a1eea6-2aa3-772b-9f54-fdbefb878e90"
	cases := []struct {
		status int
		header string
		body   string
		want   int
		says   string
	}{
		{404, "", `{"errors":{"detail":"not found"}}`, ExitNotFound, "not found"},
		{403, "", `{"errors":{"detail":"forbidden"}}`, ExitForbidden, "not allowed"},
		{422, "", `{"errors":{"name":["can't be blank"]}}`, ExitInvalid, "name: can't be blank"},
		{429, "600", `{"errors":{"detail":"rate_limited"}}`, ExitRateLimited, "try again in 10m"},
		{500, "", `oops`, ExitError, "HTTP 500"},
	}
	for _, tc := range cases {
		w.handle("GET /api/v1/tasks/"+id, func(rw http.ResponseWriter, _ *http.Request) {
			if tc.header != "" {
				rw.Header().Set("Retry-After", tc.header)
			}
			rw.WriteHeader(tc.status)
			io.WriteString(rw, tc.body)
		})
		code, out, errOut := w.run("tasks", "show", id)
		if code != tc.want || !strings.Contains(errOut, tc.says) || out != "" {
			t.Errorf("status %d: code=%d out=%q err=%q", tc.status, code, out, errOut)
		}
	}

	// Under --json the error is JSON too, on stderr, with the same code.
	code, out, errOut := w.run("tasks", "show", id, "--json")
	var body struct {
		Error struct {
			ExitCode int `json:"exit_code"`
			Status   int `json:"status"`
		} `json:"error"`
	}
	if code != ExitError || out != "" || json.Unmarshal([]byte(errOut), &body) != nil || body.Error.Status != 500 || body.Error.ExitCode != ExitError {
		t.Errorf("json error: code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestUsageMistakesExitTwo(t *testing.T) {
	w := newWorld(t)
	for _, args := range [][]string{
		{"tasks", "lst"}, {"nonsense"}, {"tasks", "show"}, {"tasks", "list", "--nope"},
		{"tasks", "add", "x", "--due", "someday"}, {"notes", "list", "--customer", "a", "--project", "b"},
	} {
		if code, _, errOut := w.run(args...); code != ExitUsage {
			t.Errorf("%v: code=%d err=%s", args, code, errOut)
		}
	}
}

func TestSignedOutAndUnreachable(t *testing.T) {
	w := newWorld(t)
	w.store.Delete(w.srv.URL)
	if code, _, errOut := w.run("whoami"); code != ExitSignedOut || !strings.Contains(errOut, "beagle login") {
		t.Errorf("signed out: code=%d err=%s", code, errOut)
	}

	w.signIn("access-0", 20*time.Minute)
	w.srv.Close()
	if code, _, errOut := w.run("whoami"); code != ExitNetwork || !strings.Contains(errOut, "cannot reach") {
		t.Errorf("unreachable: code=%d err=%s", code, errOut)
	}
}

func tokens(n int) string {
	return fmt.Sprintf(`{"access_token":"access-%d","refresh_token":"refresh-%d","access_expires_at":%q,"refresh_expires_at":%q,"token_type":"Bearer"}`,
		n, n, time.Now().Add(30*time.Minute).UTC().Format(time.RFC3339), time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
}

func TestAnExpiredSessionIsRenewedAndTheNewOneKept(t *testing.T) {
	w := newWorld(t)
	w.signIn("access-0", -time.Minute)
	w.reply("POST /api/v1/auth/refresh", 200, tokens(1))

	if code, _, errOut := w.run("whoami"); code != ExitOK {
		t.Fatalf("code=%d err=%s", code, errOut)
	}
	if got := w.last("POST", "/api/v1/auth/refresh").Body["refresh_token"]; got != "refresh-0" {
		t.Errorf("refresh sent %v", got)
	}
	if got := w.last("GET", "/api/v1/me").Auth; got != "Bearer access-1" {
		t.Errorf("the request went out with %q", got)
	}
	if saved, _ := w.store.Load(w.srv.URL); saved.RefreshToken != "refresh-1" {
		t.Errorf("saved %+v", saved)
	}
}

func TestARevokedSessionSaysSoAndIsForgotten(t *testing.T) {
	w := newWorld(t)
	w.reply("GET /api/v1/me", 401, `{"errors":{"detail":"unauthorized"}}`)
	w.reply("POST /api/v1/auth/refresh", 401, `{"errors":{"detail":"unauthorized"}}`)

	code, _, errOut := w.run("whoami")
	if code != ExitSignedOut || !strings.Contains(errOut, "session has ended") {
		t.Fatalf("code=%d err=%s", code, errOut)
	}
	if saved, _ := w.store.Load(w.srv.URL); saved != nil {
		t.Error("the revoked session is still stored")
	}
}

func TestLogoutForgetsTheSessionEvenIfTheServerCannotBeTold(t *testing.T) {
	w := newWorld(t)
	w.reply("POST /api/v1/auth/logout", 200, `{}`)
	if code, out, _ := w.run("logout"); code != ExitOK || !strings.Contains(out, "Signed out.") {
		t.Fatalf("code=%d out=%s", code, out)
	}
	if saved, _ := w.store.Load(w.srv.URL); saved != nil {
		t.Fatal("still signed in")
	}
	// Already signed out is the state that was asked for, not an error.
	if code, _, _ := w.run("logout"); code != ExitOK {
		t.Errorf("logging out twice: code=%d", code)
	}

	w.signIn("access-0", 20*time.Minute)
	w.reply("POST /api/v1/auth/logout", 500, `oops`)
	code, _, errOut := w.run("logout")
	if code != ExitOK || !strings.Contains(errOut, "Signed-in apps") {
		t.Fatalf("code=%d err=%s", code, errOut)
	}
	if saved, _ := w.store.Load(w.srv.URL); saved != nil {
		t.Fatal("still signed in after a failed server call")
	}
}

func TestOrgSwitchKeepsTheNewSession(t *testing.T) {
	w := newWorld(t)
	w.reply("GET /api/v1/me", 200, `{"beagle":{"id":"b","email":"person@example.com","name":"Alex"},
		"organisation":{"id":"o1","name":"First Ltd","slug":"first"},
		"organisations":[{"id":"o1","name":"First Ltd","slug":"first"},{"id":"o2","name":"Second Ltd","slug":"second"}]}`)
	w.reply("POST /api/v1/auth/switch-org", 200, tokens(5))

	code, out, errOut := w.run("org", "switch", "second")
	if code != ExitOK || !strings.Contains(out, "Now in Second Ltd.") {
		t.Fatalf("code=%d out=%s err=%s", code, out, errOut)
	}
	if got := w.last("POST", "/api/v1/auth/switch-org").Body["organisation_id"]; got != "o2" {
		t.Errorf("sent %v", got)
	}
	if saved, _ := w.store.Load(w.srv.URL); saved.AccessToken != "access-5" || saved.RefreshToken != "refresh-5" {
		t.Errorf("saved %+v", saved)
	}

	if code, _, _ := w.run("org", "switch", "third"); code != ExitUsage {
		t.Errorf("an unknown organisation: code=%d", code)
	}
	if code, out, _ := w.run("org", "list"); code != ExitOK || !strings.Contains(out, "*  First Ltd") {
		t.Errorf("org list: %s", out)
	}
}

// approve plays the person in the browser: it sends the code to the address
// the terminal is listening on.
func approve(t *testing.T) func(string) error {
	return func(address string) error {
		u, err := url.Parse(address)
		if err != nil {
			return err
		}
		q := u.Query()
		go func() {
			resp, err := http.Get(q.Get("redirect_uri") + "?code=the-code&state=" + q.Get("state"))
			if err == nil {
				resp.Body.Close()
			}
		}()
		return nil
	}
}

func TestLoginKeepsTheSessionInTheKeychain(t *testing.T) {
	keyring.MockInit()
	w := newWorld(t)
	w.store.Delete(w.srv.URL)
	w.reply("POST /api/v1/auth/cli/token", 200, tokens(1))

	code, out, errOut := w.runWith(func(a *App) { a.OpenBrowser = approve(t) }, "login")
	if code != ExitOK || !strings.Contains(out, "Signed in as") {
		t.Fatalf("code=%d out=%s err=%s", code, out, errOut)
	}
	if !strings.Contains(errOut, "/cli/authorize?") {
		t.Errorf("the approval address was not printed: %s", errOut)
	}
	exchange := w.last("POST", "/api/v1/auth/cli/token").Body
	if exchange["code"] != "the-code" || len(exchange["code_verifier"].(string)) < 43 {
		t.Errorf("exchange sent %v", exchange)
	}

	stored, _ := auth.KeyringStore{}.Load(w.srv.URL)
	if stored == nil || stored.AccessToken != "access-1" {
		t.Fatalf("keychain holds %+v", stored)
	}
	// Signing in without the flag moves a machine off the plain file.
	if file, _ := w.store.Load(w.srv.URL); file != nil {
		t.Error("the session was also written to the plain file")
	}
	if cfg, _ := config.Load(); cfg.CredentialStorage != config.StorageKeyring || cfg.Host != w.srv.URL {
		t.Errorf("config = %+v", cfg)
	}
	// And the next command finds it there.
	if code, _, errOut := w.run("whoami"); code != ExitOK {
		t.Errorf("whoami after login: code=%d err=%s", code, errOut)
	}
}

func TestLoginWithoutAKeychainNeedsTheFlag(t *testing.T) {
	keyring.MockInitWithError(fmt.Errorf("no secret service"))
	t.Cleanup(keyring.MockInit)
	w := newWorld(t)
	w.store.Delete(w.srv.URL)
	w.reply("POST /api/v1/auth/cli/token", 200, tokens(1))
	opened := false
	open := func(a *App) {
		a.OpenBrowser = func(address string) error { opened = true; return approve(t)(address) }
	}

	code, _, errOut := w.runWith(open, "login")
	if code != ExitError || !strings.Contains(errOut, "--insecure-storage") || opened {
		t.Fatalf("code=%d opened=%v err=%s", code, opened, errOut)
	}
	if file, _ := w.store.Load(w.srv.URL); file != nil {
		t.Fatal("the session fell back to a plain file without being asked")
	}

	code, _, errOut = w.runWith(open, "login", "--insecure-storage")
	if code != ExitOK || !strings.Contains(errOut, "unencrypted") {
		t.Fatalf("code=%d err=%s", code, errOut)
	}
	if file, _ := w.store.Load(w.srv.URL); file == nil || file.AccessToken != "access-1" {
		t.Fatalf("file holds %+v", file)
	}
}

func TestDoctor(t *testing.T) {
	keyring.MockInit()
	w := newWorld(t)
	config.Save(config.Config{Host: w.srv.URL})
	auth.KeyringStore{}.Save(w.srv.URL, auth.Credentials{AccessToken: "access-0", RefreshToken: "r",
		AccessExpiresAt: time.Now().Add(time.Hour), RefreshExpiresAt: time.Now().Add(time.Hour)})

	code, out, _ := w.run("doctor")
	if code != ExitOK || strings.Contains(out, "FAIL") || !strings.Contains(out, "Signed in") {
		t.Fatalf("code=%d out=%s", code, out)
	}

	auth.KeyringStore{}.Delete(w.srv.URL)
	code, out, errOut := w.run("doctor")
	if code != ExitError || !strings.Contains(out, "FAIL  Signed in") || errOut != "" {
		t.Fatalf("signed out: code=%d out=%s err=%s", code, out, errOut)
	}
}

func TestParseMinutes(t *testing.T) {
	good := map[string]int{"90": 90, "45m": 45, "2h": 120, "1h30m": 90, "1.5h": 90, "0.25h": 15, "1H5M": 65}
	for in, want := range good {
		if got, err := parseMinutes(in); err != nil || got != want {
			t.Errorf("parseMinutes(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "0", "-5", "soon", "1h30", "h", "0m", "1d"} {
		if got, err := parseMinutes(bad); err == nil {
			t.Errorf("parseMinutes(%q) = %d, want an error", bad, got)
		}
	}
	for minutes, want := range map[int]string{45: "45m", 60: "1h", 65: "1h05m", 150: "2h30m"} {
		if got := formatMinutes(minutes); got != want {
			t.Errorf("formatMinutes(%d) = %q, want %q", minutes, got, want)
		}
	}
}

func TestOlderThan(t *testing.T) {
	cases := []struct {
		have, want string
		older      bool
	}{
		{"0.1.0", "0.2.0", true}, {"0.2.0", "0.2.0", false}, {"0.10.0", "0.9.0", false},
		{"v1.0.0", "1.0.1", true}, {"1.2", "1.2.0", false},
		// A pre-release comes before its release, and after the one before.
		{"0.3.0-rc1", "0.3.0", true}, {"0.3.0", "0.3.0-rc1", false}, {"0.3.0-rc.1", "0.3.0-rc.2", false},
		{"0.2.9", "0.3.0-rc1", true}, {"0.3.1-rc1", "0.3.0", false},
	}
	for _, tc := range cases {
		if got := olderThan(tc.have, tc.want); got != tc.older {
			t.Errorf("olderThan(%q, %q) = %v", tc.have, tc.want, got)
		}
	}
}

func TestTwoRecordsWithTheSameNameAreRefusedNotGuessed(t *testing.T) {
	w := newWorld(t)
	w.reply("GET /api/v1/search", 200, `{"data":[{"entity":"task","results":[
		{"id":"t1","title":"Order the cable","subtitle":"TSK-00001 · To Do"},
		{"id":"t2","title":"Order the cable","subtitle":"TSK-00002 · To Do"},
		{"id":"t3","title":"Order the cable ties","subtitle":"TSK-00003 · To Do"}]}],"min_length":2}`)
	w.reply("POST /api/v1/tasks/t1/complete", 200, `{"data":{"id":"t1"}}`)

	code, _, errOut := w.run("tasks", "done", "Order the cable")
	if code != ExitUsage || !strings.Contains(errOut, "more than one task") {
		t.Fatalf("code=%d err=%s", code, errOut)
	}
	// Only the records that carry the name are offered.
	if !strings.Contains(errOut, "TSK-00002") || strings.Contains(errOut, "TSK-00003") {
		t.Errorf("offered: %s", errOut)
	}
	for _, r := range w.seen {
		if r.Method == "POST" {
			t.Fatalf("a task was changed on a guess: %+v", r)
		}
	}
}

func TestATaskNumberWinsOverTasksThatMentionIt(t *testing.T) {
	w := newWorld(t)
	// The server puts the status after the number, and also matches the
	// number inside other tasks' names.
	w.reply("GET /api/v1/search", 200, `{"data":[{"entity":"task","results":[
		{"id":"t50","title":"Follow-up to TSK-00042","subtitle":"TSK-00050 · To Do"},
		{"id":"t42","title":"Order the cable","subtitle":"TSK-00042 · In Progress"}]}],"min_length":2}`)
	w.reply("POST /api/v1/tasks/t42/complete", 200, `{"data":{"id":"t42","task_number":"TSK-00042","name":"Order the cable"}}`)

	if code, _, errOut := w.run("tasks", "done", "tsk-00042"); code != ExitOK {
		t.Fatalf("code=%d err=%s", code, errOut)
	}
	w.last("POST", "/api/v1/tasks/t42/complete")
}

func TestAJobTitleDoesNotNameAContact(t *testing.T) {
	w := newWorld(t)
	w.reply("GET /api/v1/search", 200, `{"data":[{"entity":"contact","results":[
		{"id":"k1","title":"Alex Example","subtitle":"Director"},
		{"id":"k2","title":"Sam Example","subtitle":"Sales Director"}]}],"min_length":2}`)
	_, app := NewRoot(io.Discard, io.Discard)
	client, err := app.API()
	if err != nil {
		t.Fatal(err)
	}
	if id, err := app.resolve(context.Background(), client, "contact", "Director"); err == nil {
		t.Fatalf("resolved %q from a job title", id)
	}
}

func TestAllWithNothingToShowIsAnEmptyListInJSON(t *testing.T) {
	w := newWorld(t)
	w.reply("GET /api/v1/customers", 200, `{"data":[],"pagination":{"current_page":1,"total_pages":0,"total_count":0,"has_next_page":false}}`)
	code, out, _ := w.run("customers", "list", "--all", "--json")
	var page struct {
		Data json.RawMessage `json:"data"`
	}
	if code != ExitOK || json.Unmarshal([]byte(out), &page) != nil || string(page.Data) != "[]" {
		t.Fatalf("code=%d out=%s", code, out)
	}
}

func TestTodayRefusesFiltersTheServerWouldIgnore(t *testing.T) {
	w := newWorld(t)
	w.fixture("GET /api/v1/tasks", "tasks")
	for _, extra := range [][]string{{"--project", "PR-00001"}, {"--customer", "acme"}, {"--page", "2"}, {"--page-size", "5"}} {
		args := append([]string{"tasks", "list", "--today"}, extra...)
		if code, _, errOut := w.run(args...); code != ExitUsage || !strings.Contains(errOut, "--today cannot be combined") {
			t.Errorf("%v: code=%d err=%s", extra, code, errOut)
		}
	}
	if code, _, errOut := w.run("tasks", "list", "--today"); code != ExitOK {
		t.Fatalf("code=%d err=%s", code, errOut)
	}
	if q := w.last("GET", "/api/v1/tasks").Query; q != "scope=today" {
		t.Errorf("query = %q", q)
	}
}

func TestSigningInToTheKeychainRemovesThePlainFileCopy(t *testing.T) {
	keyring.MockInit()
	w := newWorld(t) // signed in to the plain file
	w.reply("POST /api/v1/auth/cli/token", 200, tokens(1))

	if code, _, errOut := w.runWith(func(a *App) { a.OpenBrowser = approve(t) }, "login"); code != ExitOK {
		t.Fatalf("code=%d err=%s", code, errOut)
	}
	if file, _ := w.store.Load(w.srv.URL); file != nil {
		t.Fatalf("the old session is still in the plain file: %+v", file)
	}

	// And the other way round, then sign out: nothing is left anywhere.
	w.reply("POST /api/v1/auth/cli/token", 200, tokens(2))
	if code, _, errOut := w.runWith(func(a *App) { a.OpenBrowser = approve(t) }, "login", "--insecure-storage"); code != ExitOK {
		t.Fatalf("code=%d err=%s", code, errOut)
	}
	if kept, _ := (auth.KeyringStore{}).Load(w.srv.URL); kept != nil {
		t.Fatalf("the old session is still in the keychain: %+v", kept)
	}
	auth.KeyringStore{}.Save(w.srv.URL, auth.Credentials{AccessToken: "stray", RefreshToken: "stray"})
	w.reply("POST /api/v1/auth/logout", 204, "")
	if code, _, errOut := w.run("logout"); code != ExitOK {
		t.Fatalf("code=%d err=%s", code, errOut)
	}
	file, _ := w.store.Load(w.srv.URL)
	kept, _ := (auth.KeyringStore{}).Load(w.srv.URL)
	if file != nil || kept != nil {
		t.Fatalf("after logout: file=%+v keychain=%+v", file, kept)
	}
}

func TestAnOrdinaryFailureIsNotCalledAUsageMistake(t *testing.T) {
	if code, _, _ := classify(fmt.Errorf("rename /x: invalid argument")); code != ExitError {
		t.Errorf("code = %d", code)
	}
	w := newWorld(t)
	if code, _, errOut := w.run("tasks", "list", "--page", "two"); code != ExitUsage || !strings.Contains(errOut, "--help") {
		t.Errorf("a bad flag value: code=%d err=%s", code, errOut)
	}
	if code, _, _ := w.run("tasks", "list", "--nope"); code != ExitUsage {
		t.Errorf("an unknown flag: code=%d", code)
	}
}

func TestTUIStartsSignedInOnATerminalOnly(t *testing.T) {
	w := newWorld(t)
	var started api.Me
	terminal := true
	setup := func(a *App) {
		a.IsTerminal = func() bool { return terminal }
		a.RunTUI = func(_ context.Context, _ *api.Client, host string, me api.Me) error {
			if host != w.srv.URL {
				t.Errorf("host = %q", host)
			}
			started = me
			return nil
		}
	}
	if code, _, errOut := w.runWith(setup, "tui"); code != ExitOK || started.Beagle.Email != "person@example.com" {
		t.Fatalf("code=%d started=%+v err=%s", code, started, errOut)
	}

	started = api.Me{}
	terminal = false
	if code, _, errOut := w.runWith(setup, "tui"); code != ExitUsage || !strings.Contains(errOut, "needs a terminal") || started.Beagle.Email != "" {
		t.Errorf("in a pipe: code=%d err=%s", code, errOut)
	}
	terminal = true
	if code, _, _ := w.runWith(setup, "tui", "--json"); code != ExitUsage {
		t.Errorf("--json: code=%d", code)
	}
	w.store.Delete(w.srv.URL)
	if code, _, _ := w.runWith(setup, "tui"); code != ExitSignedOut || started.Beagle.Email != "" {
		t.Errorf("signed out: code=%d", code)
	}
}

// releases serves one published version of beagle and returns an updater
// pointed at it, for a binary in a fresh folder.
func releases(t *testing.T, latest string) func() (*upgrade.Updater, error) {
	t.Helper()
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: "beagle", Mode: 0o755, Size: 9, Typeflag: tar.TypeReg})
	tw.Write([]byte("new build"))
	tw.Close()
	gz.Close()
	sum := sha256.Sum256(archive.Bytes())

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/" + upgrade.Repo + "/releases/latest":
			fmt.Fprintf(w, `{"tag_name":"v%s","assets":[{"name":"beagle_linux_amd64.tar.gz","browser_download_url":"%s/a"},{"name":"checksums.txt","browser_download_url":"%s/s"}]}`, latest, srv.URL, srv.URL)
		case "/a":
			w.Write(archive.Bytes())
		case "/s":
			fmt.Fprintf(w, "%x  beagle_linux_amd64.tar.gz\n", sum)
		}
	}))
	t.Cleanup(srv.Close)

	exe := filepath.Join(t.TempDir(), "beagle")
	os.WriteFile(exe, []byte("old build"), 0o755)
	return func() (*upgrade.Updater, error) {
		return &upgrade.Updater{API: srv.URL, GOOS: "linux", GOARCH: "amd64", Exe: exe}, nil
	}
}

func runningVersion(t *testing.T, v string) {
	t.Helper()
	was := version.Version
	version.Version = v
	t.Cleanup(func() { version.Version = was })
}

func TestUpgrade(t *testing.T) {
	w := newWorld(t)
	runningVersion(t, "1.2.0")
	updater := releases(t, "1.3.0")
	u, _ := updater()
	with := func(a *App) { a.NewUpdater = updater }

	// --check says so and changes nothing.
	code, out, _ := w.runWith(with, "upgrade", "--check")
	if code != ExitOK || !strings.Contains(out, "beagle 1.3.0 is available (this is 1.2.0)") {
		t.Fatalf("check: code=%d out=%s", code, out)
	}
	// A script reads the answer without comparing versions itself.
	_, out, _ = w.runWith(with, "upgrade", "--check", "--json")
	var checked map[string]any
	json.Unmarshal([]byte(out), &checked)
	if checked["available"] != true || checked["upgraded"] != false {
		t.Fatalf("check --json: %s", out)
	}
	if b, _ := os.ReadFile(u.Exe); string(b) != "old build" {
		t.Fatal("--check replaced the binary")
	}

	code, out, errOut := w.runWith(with, "upgrade")
	if code != ExitOK || !strings.Contains(out, "Upgraded from 1.2.0 to 1.3.0.") {
		t.Fatalf("upgrade: code=%d out=%s err=%s", code, out, errOut)
	}
	if b, _ := os.ReadFile(u.Exe); string(b) != "new build" {
		t.Errorf("the binary is %q", b)
	}

	code, out, _ = w.runWith(with, "upgrade", "--rollback")
	if b, _ := os.ReadFile(u.Exe); code != ExitOK || string(b) != "old build" {
		t.Errorf("rollback: code=%d out=%s binary=%q", code, out, b)
	}
	// It needs no sign-in and never calls the CRM.
	if len(w.seen) != 0 {
		t.Errorf("the CRM was called: %+v", w.seen)
	}
}

func TestUpgradeWhenAlreadyNewest(t *testing.T) {
	w := newWorld(t)
	updater := releases(t, "1.3.0")
	u, _ := updater()
	for _, running := range []string{"1.3.0", "1.10.0"} { // 1.10 is newer than 1.3, not older
		runningVersion(t, running)
		code, out, _ := w.runWith(func(a *App) { a.NewUpdater = updater }, "upgrade", "--json")
		var got map[string]any
		json.Unmarshal([]byte(out), &got)
		if code != ExitOK || got["upgraded"] != false || got["available"] != false || got["latest"] != "1.3.0" {
			t.Errorf("%s: code=%d out=%s", running, code, out)
		}
		if b, _ := os.ReadFile(u.Exe); string(b) != "old build" {
			t.Errorf("%s: the binary was replaced", running)
		}
	}
}

func TestUpgradeRefusals(t *testing.T) {
	w := newWorld(t)
	runningVersion(t, "1.2.0")
	updater := releases(t, "1.3.0")

	code, _, errOut := w.runWith(func(a *App) { a.NewUpdater = updater }, "upgrade", "--rollback")
	if code != ExitUsage || !strings.Contains(errOut, "no earlier version") {
		t.Errorf("rollback with no backup: code=%d err=%s", code, errOut)
	}
	code, _, _ = w.runWith(func(a *App) { a.NewUpdater = updater }, "upgrade", "--check", "--rollback")
	if code != ExitUsage {
		t.Errorf("--check --rollback: code=%d", code)
	}

	brewed := func() (*upgrade.Updater, error) {
		u, _ := updater()
		u.Exe = "/opt/homebrew/Cellar/beagle/1.2.0/bin/beagle"
		return u, nil
	}
	code, _, errOut = w.runWith(func(a *App) { a.NewUpdater = brewed }, "upgrade")
	if code == ExitOK || !strings.Contains(errOut, "brew upgrade --cask beagle") {
		t.Errorf("homebrew: code=%d err=%s", code, errOut)
	}
	// --check still answers for a Homebrew install.
	code, out, _ := w.runWith(func(a *App) { a.NewUpdater = brewed }, "upgrade", "--check")
	if code != ExitOK || !strings.Contains(out, "1.3.0 is available") {
		t.Errorf("homebrew --check: code=%d out=%s", code, out)
	}
}

func TestUpgradeExitCodesTellAScriptWhetherToTryAgain(t *testing.T) {
	w := newWorld(t)
	runningVersion(t, "1.2.0")
	answering := func(status int) func(*App) {
		srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) { rw.WriteHeader(status) }))
		t.Cleanup(srv.Close)
		return func(a *App) {
			a.NewUpdater = func() (*upgrade.Updater, error) {
				return &upgrade.Updater{API: srv.URL, GOOS: "linux", GOARCH: "amd64", Exe: filepath.Join(t.TempDir(), "beagle")}, nil
			}
		}
	}
	if code, _, errOut := w.runWith(answering(http.StatusTooManyRequests), "upgrade", "--check"); code != ExitRateLimited {
		t.Errorf("rate limited: code=%d err=%s", code, errOut)
	}
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	offline := func(a *App) {
		a.NewUpdater = func() (*upgrade.Updater, error) { return &upgrade.Updater{API: gone.URL}, nil }
	}
	if code, _, errOut := w.runWith(offline, "upgrade", "--check"); code != ExitNetwork {
		t.Errorf("offline: code=%d err=%s", code, errOut)
	}
}
