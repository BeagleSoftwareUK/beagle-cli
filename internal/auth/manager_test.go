package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofrs/flock"

	"github.com/BeagleSoftwareUK/beagle-cli/internal/api"
)

// rotatingServer behaves as the real refresh endpoint does where it matters:
// each refresh token works once, and presenting a spent one revokes the
// session for good.
type rotatingServer struct {
	mu      sync.Mutex
	current string
	issued  int
	reuse   int
	revoked bool
	fail    int // answer this status instead, while non-zero
	delay   time.Duration
}

func (s *rotatingServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RefreshToken string `json:"refresh_token"`
	}
	json.NewDecoder(r.Body).Decode(&body)
	time.Sleep(s.delay)

	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.fail != 0:
		w.WriteHeader(s.fail)
	case s.revoked || body.RefreshToken != s.current:
		s.reuse++
		s.revoked = true
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"errors":{"detail":"unauthorized"}}`)
	default:
		s.issued++
		s.current = fmt.Sprintf("refresh-%d", s.issued)
		json.NewEncoder(w).Encode(api.Tokens{
			AccessToken:      fmt.Sprintf("access-%d", s.issued),
			RefreshToken:     s.current,
			AccessExpiresAt:  time.Now().Add(30 * time.Minute).UTC().Format(time.RFC3339),
			RefreshExpiresAt: time.Now().Add(90 * 24 * time.Hour).UTC().Format(time.RFC3339),
		})
	}
}

func (s *rotatingServer) counts() (issued, reuse int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.issued, s.reuse
}

const testHost = "https://crm.example"

func expired() Credentials {
	return Credentials{
		AccessToken:      "access-0",
		RefreshToken:     "refresh-0",
		AccessExpiresAt:  time.Now().Add(-time.Minute),
		RefreshExpiresAt: time.Now().Add(24 * time.Hour),
	}
}

func newTestManager(t *testing.T, dir string, srv *httptest.Server) (*Manager, *FileStore) {
	t.Helper()
	store := &FileStore{Path: filepath.Join(dir, "credentials.json")}
	return &Manager{
		Host:        testHost,
		Store:       store,
		Server:      api.New(srv.URL, nil),
		LockPath:    filepath.Join(dir, "credentials.lock"),
		LockTimeout: 10 * time.Second,
	}, store
}

func startServer(t *testing.T, s *rotatingServer) *httptest.Server {
	t.Helper()
	s.current = "refresh-0"
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return srv
}

func TestTokenIsUsedWhileItIsFresh(t *testing.T) {
	server := &rotatingServer{}
	m, store := newTestManager(t, t.TempDir(), startServer(t, server))
	creds := expired()
	creds.AccessExpiresAt = time.Now().Add(10 * time.Minute)
	store.Save(testHost, creds)

	token, err := m.Token(context.Background())
	if err != nil || token != "access-0" {
		t.Fatalf("token=%q err=%v", token, err)
	}
	if issued, _ := server.counts(); issued != 0 {
		t.Fatal("a fresh token was renewed")
	}
}

func TestAnExpiringTokenIsRenewedAndSavedBeforeUse(t *testing.T) {
	server := &rotatingServer{}
	m, store := newTestManager(t, t.TempDir(), startServer(t, server))
	creds := expired()
	creds.AccessExpiresAt = time.Now().Add(30 * time.Second) // inside the skew
	store.Save(testHost, creds)

	token, err := m.Token(context.Background())
	if err != nil || token != "access-1" {
		t.Fatalf("token=%q err=%v", token, err)
	}
	saved, _ := store.Load(testHost)
	if saved.AccessToken != "access-1" || saved.RefreshToken != "refresh-1" {
		t.Fatalf("the renewed pair was not saved: %+v", saved)
	}
}

func TestSignedOutWhenNothingIsStored(t *testing.T) {
	m, _ := newTestManager(t, t.TempDir(), startServer(t, &rotatingServer{}))
	if _, err := m.Token(context.Background()); !errors.Is(err, api.ErrSignedOut) {
		t.Fatalf("err = %v", err)
	}
}

func TestARefusedRefreshEndsTheSessionAndClearsIt(t *testing.T) {
	server := &rotatingServer{}
	m, store := newTestManager(t, t.TempDir(), startServer(t, server))
	creds := expired()
	creds.RefreshToken = "not-the-current-one"
	store.Save(testHost, creds)

	if _, err := m.Token(context.Background()); !errors.Is(err, api.ErrSessionEnded) {
		t.Fatalf("err = %v", err)
	}
	if saved, _ := store.Load(testHost); saved != nil {
		t.Fatal("a session the server refused was kept")
	}
}

// A passing fault must not sign anyone out.
func TestAServerFaultKeepsTheSession(t *testing.T) {
	for _, status := range []int{500, 502, 503, 429} {
		server := &rotatingServer{fail: status}
		m, store := newTestManager(t, t.TempDir(), startServer(t, server))
		store.Save(testHost, expired())

		_, err := m.Token(context.Background())
		if err == nil || errors.Is(err, api.ErrSessionEnded) {
			t.Fatalf("status %d: err = %v", status, err)
		}
		if saved, _ := store.Load(testHost); saved == nil || saved.RefreshToken != "refresh-0" {
			t.Fatalf("status %d: the session was dropped: %+v", status, saved)
		}
	}
}

func TestAnUnreachableServerKeepsTheSession(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	m, store := newTestManager(t, t.TempDir(), srv)
	srv.Close()
	store.Save(testHost, expired())

	if _, err := m.Token(context.Background()); err == nil || errors.Is(err, api.ErrSessionEnded) {
		t.Fatalf("err = %v", err)
	}
	if saved, _ := store.Load(testHost); saved == nil {
		t.Fatal("the session was dropped")
	}
}

// Another process has already refreshed: its pair is adopted, and the stale
// refresh token this process remembers is never sent.
func TestRefreshAdoptsAnotherProcessesResult(t *testing.T) {
	server := &rotatingServer{}
	m, store := newTestManager(t, t.TempDir(), startServer(t, server))
	store.Save(testHost, expired())
	if _, err := m.current(); err != nil { // this process now remembers access-0
		t.Fatal(err)
	}
	store.Save(testHost, Credentials{
		AccessToken: "access-other", RefreshToken: "refresh-other",
		AccessExpiresAt: time.Now().Add(20 * time.Minute), RefreshExpiresAt: time.Now().Add(time.Hour),
	})

	token, err := m.Refresh(context.Background(), "access-0")
	if err != nil || token != "access-other" {
		t.Fatalf("token=%q err=%v", token, err)
	}
	if issued, reuse := server.counts(); issued != 0 || reuse != 0 {
		t.Fatalf("the server was called (issued=%d reuse=%d)", issued, reuse)
	}
}

// The server refused the very token that is stored: renew, do not hand the
// same one back.
func TestRefreshRenewsWhenTheStoredTokenIsTheRefusedOne(t *testing.T) {
	server := &rotatingServer{}
	m, store := newTestManager(t, t.TempDir(), startServer(t, server))
	creds := expired()
	creds.AccessExpiresAt = time.Now().Add(20 * time.Minute) // looks fresh, was refused
	store.Save(testHost, creds)

	token, err := m.Refresh(context.Background(), "access-0")
	if err != nil || token != "access-1" {
		t.Fatalf("token=%q err=%v", token, err)
	}
}

func TestManyGoroutinesRefreshOnce(t *testing.T) {
	server := &rotatingServer{delay: 20 * time.Millisecond}
	m, store := newTestManager(t, t.TempDir(), startServer(t, server))
	store.Save(testHost, expired())

	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if token, err := m.Token(context.Background()); err != nil || token != "access-1" {
				errs <- fmt.Errorf("token=%q err=%v", token, err)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if issued, reuse := server.counts(); issued != 1 || reuse != 0 {
		t.Fatalf("issued=%d reuse=%d, want one refresh", issued, reuse)
	}
}

// Separate beagle processes, started together with the same expired session,
// must spend the refresh token once between them. Without the lock file each
// would present refresh-0, and the server would revoke the device.
func TestSeparateProcessesRefreshOnce(t *testing.T) {
	if os.Getenv("BEAGLE_REFRESH_CHILD") != "" {
		refreshChild()
		return
	}
	server := &rotatingServer{delay: 100 * time.Millisecond}
	srv := startServer(t, server)
	dir := t.TempDir()
	_, store := newTestManager(t, dir, srv)
	store.Save(testHost, expired())

	const children = 6
	start := filepath.Join(dir, "go")
	cmds := make([]*exec.Cmd, children)
	outputs := make([]*syncBuffer, children)
	for i := range cmds {
		cmd := exec.Command(os.Args[0], "-test.run=^TestSeparateProcessesRefreshOnce$")
		cmd.Env = append(os.Environ(), "BEAGLE_REFRESH_CHILD=1", "BEAGLE_TEST_DIR="+dir,
			"BEAGLE_TEST_SERVER="+srv.URL, "BEAGLE_TEST_START="+start)
		outputs[i] = &syncBuffer{}
		cmd.Stdout, cmd.Stderr = outputs[i], outputs[i]
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		cmds[i] = cmd
	}
	time.Sleep(300 * time.Millisecond) // let every child reach the starting line
	if err := os.WriteFile(start, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for i, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Errorf("child %d: %v\n%s", i, err, outputs[i].String())
		}
	}

	if issued, reuse := server.counts(); issued != 1 || reuse != 0 {
		t.Fatalf("issued=%d reuse=%d: the processes did not share one refresh", issued, reuse)
	}
	saved, _ := store.Load(testHost)
	if saved == nil || saved.RefreshToken != "refresh-1" {
		t.Fatalf("stored session after the race: %+v", saved)
	}
}

func refreshChild() {
	dir := os.Getenv("BEAGLE_TEST_DIR")
	for {
		if _, err := os.Stat(os.Getenv("BEAGLE_TEST_START")); err == nil {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	m := &Manager{
		Host:        testHost,
		Store:       &FileStore{Path: filepath.Join(dir, "credentials.json")},
		Server:      api.New(os.Getenv("BEAGLE_TEST_SERVER"), nil),
		LockPath:    filepath.Join(dir, "credentials.lock"),
		LockTimeout: 20 * time.Second,
	}
	token, err := m.Token(context.Background())
	if err != nil || token != "access-1" {
		fmt.Fprintf(os.Stderr, "child: token=%q err=%v\n", token, err)
		os.Exit(1)
	}
	os.Exit(0)
}

type syncBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	return len(p), nil
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}

func TestSwitchHoldsTheLockAndRenewsFirst(t *testing.T) {
	dir := t.TempDir()
	server := &rotatingServer{}
	m, store := newTestManager(t, dir, startServer(t, server))
	store.Save(testHost, expired())

	err := m.Switch(context.Background(), func(_ context.Context, token string) (api.Tokens, error) {
		// The call leaves with a live token, not the expired one.
		if token == "access-0" {
			t.Errorf("the switch was sent with the expired token")
		}
		// No other process can refresh while the switch is in flight.
		other := flock.New(m.LockPath)
		if got, _ := other.TryLock(); got {
			other.Unlock()
			t.Errorf("the lock was free during the switch")
		}
		return api.Tokens{
			AccessToken: "switched", RefreshToken: "switched-refresh",
			AccessExpiresAt:  time.Now().Add(time.Hour).Format(time.RFC3339),
			RefreshExpiresAt: time.Now().Add(24 * time.Hour).Format(time.RFC3339),
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if saved, _ := store.Load(testHost); saved == nil || saved.RefreshToken != "switched-refresh" {
		t.Fatalf("saved %+v", saved)
	}
	if token, _ := m.Token(context.Background()); token != "switched" {
		t.Errorf("token after the switch = %q", token)
	}
	if issued, reuse := server.counts(); issued != 1 || reuse != 0 {
		t.Errorf("issued=%d reuse=%d", issued, reuse)
	}
}

func TestALockFailureSaysWhatHappened(t *testing.T) {
	dir := t.TempDir()
	m, store := newTestManager(t, dir, startServer(t, &rotatingServer{}))
	store.Save(testHost, expired())

	held := flock.New(m.LockPath)
	if got, err := held.TryLock(); err != nil || !got {
		t.Fatal(err)
	}
	defer held.Unlock()

	// Interrupted while waiting: the interruption, not a story about a process.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.Token(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	// The caller's own deadline passing is not another process either.
	late, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if _, err := m.Token(late); !errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "another beagle process") {
		t.Errorf("past the deadline: %v", err)
	}
	// Really held by someone else.
	m.LockTimeout = 150 * time.Millisecond
	if _, err := m.Token(context.Background()); err == nil || !strings.Contains(err.Error(), "another beagle process") {
		t.Errorf("held: %v", err)
	}
	// Cannot be locked at all.
	m.LockPath = filepath.Join(dir, "credentials.json", "nope.lock")
	if _, err := m.Token(context.Background()); err == nil || strings.Contains(err.Error(), "another beagle process") {
		t.Errorf("unlockable: %v", err)
	}
}
