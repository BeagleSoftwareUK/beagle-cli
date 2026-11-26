package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/BeagleSoftwareUK/beagle-cli/internal/api"
	"github.com/BeagleSoftwareUK/beagle-cli/internal/version"
)

// ErrDenied means the person chose not to sign this terminal in.
var ErrDenied = errors.New("sign-in was refused in the browser")

// Exchanger is the server call that ends a sign-in.
type Exchanger interface {
	ExchangeCode(ctx context.Context, code, verifier, redirectURI, appVersion string) (api.Tokens, error)
}

// LoginOptions configure one sign-in.
type LoginOptions struct {
	Host       string
	DeviceName string
	// OpenBrowser opens the approval page. Nil means print the address only.
	OpenBrowser func(url string) error
	// Out is where the address and progress are written.
	Out io.Writer
	// Timeout is how long to wait for the approval. Zero means five minutes.
	Timeout time.Duration
}

// Login signs the terminal in through the browser and returns the session.
//
// The terminal listens on a loopback port and opens the approval page with a
// PKCE challenge. The browser comes back with a single-use code; the code is
// worthless without the verifier, which never leaves this process. That is
// what makes it safe that another program on the machine could be listening
// for the same redirect.
func Login(ctx context.Context, server Exchanger, opts LoginOptions) (Credentials, error) {
	if opts.Timeout == 0 {
		opts.Timeout = 5 * time.Minute
	}

	verifier := randomURLSafe(32)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	state := randomURLSafe(24)

	// Listening before the address is built: the port is whatever was free.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return Credentials{}, fmt.Errorf("cannot listen for the browser's reply: %w", err)
	}
	redirectURI := fmt.Sprintf("http://127.0.0.1:%d/callback", listener.Addr().(*net.TCPAddr).Port)

	type reply struct {
		code string
		err  error
	}
	replies := make(chan reply, 1)

	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		var out reply
		switch {
		case subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(state)) != 1:
			// Not this sign-in's reply. Ignore it and keep waiting: answering
			// it would let any local page end the sign-in.
			http.Error(w, "This reply does not belong to the sign-in that is waiting.", http.StatusBadRequest)
			return
		case q.Get("code") != "":
			out.code = q.Get("code")
			page(w, "Signed in", "You can close this tab and go back to the terminal.")
		default:
			out.err = ErrDenied
			page(w, "Not signed in", "Nothing was approved. You can close this tab.")
		}
		select {
		case replies <- out:
		default:
		}
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(listener) //nolint:errcheck // ends when the server is closed below
	// Shutdown, not Close: the page telling the browser what happened is still
	// on its way out when this function returns.
	defer func() {
		grace, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if srv.Shutdown(grace) != nil {
			srv.Close()
		}
	}()

	approval := opts.Host + "/cli/authorize?" + url.Values{
		"redirect_uri":          {redirectURI},
		"state":                 {state},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"device_name":           {opts.DeviceName},
	}.Encode()

	fmt.Fprintf(opts.Out, "Approve this terminal in your browser:\n\n  %s\n\n", approval)
	fmt.Fprintln(opts.Out, "If you sign in with an emailed link, open that link in this same browser.")
	if opts.OpenBrowser != nil {
		if err := opts.OpenBrowser(approval); err != nil {
			fmt.Fprintln(opts.Out, "The browser could not be opened; copy the address above into it.")
		}
	}
	fmt.Fprintln(opts.Out, "Waiting for approval...")

	timer := time.NewTimer(opts.Timeout)
	defer timer.Stop()

	var got reply
	select {
	case got = <-replies:
	case <-timer.C:
		return Credentials{}, fmt.Errorf("no approval arrived within %s", opts.Timeout)
	case <-ctx.Done():
		return Credentials{}, ctx.Err()
	}
	if got.err != nil {
		return Credentials{}, got.err
	}

	tokens, err := server.ExchangeCode(ctx, got.code, verifier, redirectURI, version.Version)
	if err != nil {
		var apiErr *api.Error
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusUnauthorized {
			return Credentials{}, errors.New("the server refused the sign-in code; it may have expired (it lasts a minute). Run `beagle login` again")
		}
		return Credentials{}, err
	}
	return FromTokens(tokens)
}

func page(w http.ResponseWriter, title, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><title>%s</title>`+
		`<body style="font-family:system-ui,sans-serif;margin:4rem auto;max-width:32rem">`+
		`<h1>%s</h1><p>%s</p></body>`, title, title, body)
}

func randomURLSafe(bytes int) string {
	b := make([]byte, bytes)
	if _, err := rand.Read(b); err != nil {
		panic(err) // the system's random source is gone; nothing sensible to do
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
