package auth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/BeagleSoftwareUK/beagle-cli/internal/api"
)

// fakeServer plays the exchange endpoint: it remembers the challenge the
// approval page was opened with and checks the verifier against it, as the
// real one does.
type fakeServer struct {
	challenge, redirectURI string
	exchanged              int
	err                    error
}

func (f *fakeServer) ExchangeCode(_ context.Context, code, verifier, redirectURI, _ string) (api.Tokens, error) {
	f.exchanged++
	if f.err != nil {
		return api.Tokens{}, f.err
	}
	sum := sha256.Sum256([]byte(verifier))
	if code != "the-code" || redirectURI != f.redirectURI ||
		base64.RawURLEncoding.EncodeToString(sum[:]) != f.challenge {
		return api.Tokens{}, &api.Error{Status: http.StatusUnauthorized}
	}
	return api.Tokens{
		AccessToken: "access", RefreshToken: "refresh",
		AccessExpiresAt:  time.Now().Add(30 * time.Minute).UTC().Format(time.RFC3339),
		RefreshExpiresAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	}, nil
}

// browser returns an OpenBrowser that answers the approval the way reply
// says, given the parsed approval address.
func browser(t *testing.T, server *fakeServer, reply func(q url.Values) []string) func(string) error {
	return func(approval string) error {
		u, err := url.Parse(approval)
		if err != nil {
			t.Error(err)
			return err
		}
		q := u.Query()
		server.challenge, server.redirectURI = q.Get("code_challenge"), q.Get("redirect_uri")
		go func() {
			for _, callback := range reply(q) {
				resp, err := http.Get(callback)
				if err == nil {
					resp.Body.Close()
				}
			}
		}()
		return nil
	}
}

func TestLoginExchangesTheCodeWithItsVerifier(t *testing.T) {
	server := &fakeServer{}
	var out bytes.Buffer
	var approval url.Values
	var path string

	creds, err := Login(context.Background(), server, LoginOptions{
		Host: "https://crm.example", DeviceName: "Stevens-MacBook", Out: &out, Timeout: 5 * time.Second,
		OpenBrowser: func(address string) error {
			u, _ := url.Parse(address)
			approval, path = u.Query(), u.Scheme+"://"+u.Host+u.Path
			return browser(t, server, func(q url.Values) []string {
				return []string{q.Get("redirect_uri") + "?code=the-code&state=" + q.Get("state")}
			})(address)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if creds.AccessToken != "access" || creds.RefreshToken != "refresh" || creds.AccessExpiresAt.IsZero() {
		t.Fatalf("creds = %+v", creds)
	}

	// What the server requires of the approval address.
	if path != "https://crm.example/cli/authorize" {
		t.Errorf("approval page = %s", path)
	}
	checks := map[string]string{
		"redirect_uri":          `^http://127\.0\.0\.1:\d{4,5}/callback$`,
		"state":                 `^[A-Za-z0-9._~-]{16,512}$`,
		"code_challenge":        `^[A-Za-z0-9_-]{43}$`,
		"code_challenge_method": `^S256$`,
		"device_name":           `^Stevens-MacBook$`,
	}
	for name, pattern := range checks {
		if !regexp.MustCompile(pattern).MatchString(approval.Get(name)) {
			t.Errorf("%s = %q, want %s", name, approval.Get(name), pattern)
		}
	}
	// The address is always printed, for a browser on another machine.
	if !strings.Contains(out.String(), "https://crm.example/cli/authorize?") {
		t.Errorf("the address was not printed:\n%s", out.String())
	}
}

func TestLoginIgnoresAReplyWithTheWrongState(t *testing.T) {
	server := &fakeServer{}
	creds, err := Login(context.Background(), server, LoginOptions{
		Host: "https://crm.example", Out: &bytes.Buffer{}, Timeout: 5 * time.Second,
		OpenBrowser: browser(t, server, func(q url.Values) []string {
			return []string{
				q.Get("redirect_uri") + "?code=stolen&state=someone-elses-state",
				q.Get("redirect_uri") + "?error=access_denied", // no state at all
				q.Get("redirect_uri") + "?code=the-code&state=" + q.Get("state"),
			}
		}),
	})
	if err != nil || creds.AccessToken != "access" {
		t.Fatalf("creds=%+v err=%v", creds, err)
	}
	if server.exchanged != 1 {
		t.Fatalf("exchanged %d codes; a forged reply must not be exchanged", server.exchanged)
	}
}

func TestLoginReportsARefusal(t *testing.T) {
	server := &fakeServer{}
	_, err := Login(context.Background(), server, LoginOptions{
		Host: "https://crm.example", Out: &bytes.Buffer{}, Timeout: 5 * time.Second,
		OpenBrowser: browser(t, server, func(q url.Values) []string {
			return []string{q.Get("redirect_uri") + "?error=access_denied&state=" + q.Get("state")}
		}),
	})
	if !errors.Is(err, ErrDenied) || server.exchanged != 0 {
		t.Fatalf("err=%v exchanged=%d", err, server.exchanged)
	}
}

func TestLoginGivesUpAfterTheTimeout(t *testing.T) {
	_, err := Login(context.Background(), &fakeServer{}, LoginOptions{
		Host: "https://crm.example", Out: &bytes.Buffer{}, Timeout: 50 * time.Millisecond,
	})
	if err == nil || !strings.Contains(err.Error(), "no approval arrived") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoginStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Login(ctx, &fakeServer{}, LoginOptions{Host: "https://crm.example", Out: &bytes.Buffer{}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestLoginExplainsAnExpiredCode(t *testing.T) {
	server := &fakeServer{err: &api.Error{Status: http.StatusUnauthorized}}
	_, err := Login(context.Background(), server, LoginOptions{
		Host: "https://crm.example", Out: &bytes.Buffer{}, Timeout: 5 * time.Second,
		OpenBrowser: browser(t, server, func(q url.Values) []string {
			return []string{q.Get("redirect_uri") + "?code=the-code&state=" + q.Get("state")}
		}),
	})
	if err == nil || !strings.Contains(err.Error(), "beagle login") {
		t.Fatalf("err = %v", err)
	}
}

func TestSanitiseDeviceName(t *testing.T) {
	cases := map[string]string{
		"Steven’s MacBook Pro":  "Steven-s-MacBook-Pro",
		"elixir":                "elixir",
		"build-01.local":        "build-01",
		"  ":                    "terminal",
		"émile":                 "mile",
		strings.Repeat("a", 90): strings.Repeat("a", 60),
	}
	for in, want := range cases {
		if got := SanitiseDeviceName(in); got != want {
			t.Errorf("SanitiseDeviceName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestKeyringStoreKeepsOneValuePerHost(t *testing.T) {
	keyring.MockInit()
	store := KeyringStore{}
	if got, err := store.Load("https://a.example"); got != nil || err != nil {
		t.Fatalf("empty keychain: %+v %v", got, err)
	}
	store.Save("https://a.example", Credentials{AccessToken: "a", RefreshToken: "ra"})
	store.Save("https://b.example", Credentials{AccessToken: "b", RefreshToken: "rb"})

	a, _ := store.Load("https://a.example")
	b, _ := store.Load("https://b.example")
	if a.AccessToken != "a" || a.RefreshToken != "ra" || b.AccessToken != "b" {
		t.Fatalf("a=%+v b=%+v", a, b)
	}
	if err := store.Delete("https://a.example"); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete("https://a.example"); err != nil {
		t.Fatalf("deleting twice: %v", err)
	}
	if a, _ := store.Load("https://a.example"); a != nil {
		t.Fatal("deleted credentials are still there")
	}
	if b, _ := store.Load("https://b.example"); b == nil {
		t.Fatal("deleting one host removed another")
	}
}

func TestAKeychainThatIsNotThereIsReported(t *testing.T) {
	keyring.MockInitWithError(errors.New("no secret service"))
	defer keyring.MockInit()
	_, err := KeyringStore{}.Load("https://a.example")
	var keyErr *KeyringError
	if !errors.As(err, &keyErr) {
		t.Fatalf("err = %v", err)
	}
}
