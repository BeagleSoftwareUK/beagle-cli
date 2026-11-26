// Package api is the hand-written client for Beagle CRM's /api/v1.
package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/BeagleSoftwareUK/beagle-cli/internal/version"
)

// TokenSource supplies the access token and renews it. auth.Manager is the
// real one.
type TokenSource interface {
	// Token returns an access token that is not about to expire.
	Token(ctx context.Context) (string, error)
	// Refresh returns a token other than stale, which the server has refused.
	Refresh(ctx context.Context, stale string) (string, error)
}

// Client talks to one host.
type Client struct {
	// BaseURL is scheme://host, without /api/v1.
	BaseURL string
	HTTP    *http.Client
	// Tokens is nil for the calls that need no session (sign-in, /meta).
	Tokens TokenSource
	// MaxRetryWait is the longest Retry-After this client will sit out by
	// itself. A longer one is returned to the caller as an error.
	MaxRetryWait time.Duration

	sleep func(context.Context, time.Duration) error
}

// New returns a client for host with sensible timeouts.
func New(host string, tokens TokenSource) *Client {
	return &Client{
		BaseURL:      strings.TrimRight(host, "/"),
		HTTP:         &http.Client{Timeout: 30 * time.Second},
		Tokens:       tokens,
		MaxRetryWait: 20 * time.Second,
	}
}

// Request is one API call.
type Request struct {
	Method string
	// Path is relative to /api/v1 and starts with a slash.
	Path  string
	Query url.Values
	// Body is sent as JSON when not nil.
	Body any
	// Out receives the decoded 2xx response when not nil.
	Out any
	// NoAuth sends no token: sign-in, refresh and /meta.
	NoAuth bool
	// Idempotent adds an Idempotency-Key, so a create that is retried after a
	// lost response is not made twice.
	Idempotent bool
}

const maxAttempts = 3

// Do performs the request. A 401 is retried once with a renewed token, and a
// 429 is waited out when the server asks for a short enough wait.
func (c *Client) Do(ctx context.Context, r Request) error {
	var payload []byte
	if r.Body != nil {
		var err error
		if payload, err = json.Marshal(r.Body); err != nil {
			return err
		}
	}

	key := ""
	if r.Idempotent {
		key = newUUID()
	}

	token := ""
	if !r.NoAuth {
		if c.Tokens == nil {
			return ErrSignedOut
		}
		var err error
		if token, err = c.Tokens.Token(ctx); err != nil {
			return err
		}
	}

	renewed := false
	for attempt := 1; ; attempt++ {
		status, header, body, err := c.send(ctx, r, payload, token, key)
		if err != nil {
			return &NetworkError{Host: c.BaseURL, Err: err}
		}

		switch {
		case status >= 200 && status < 300:
			if r.Out == nil || len(bytes.TrimSpace(body)) == 0 {
				return nil
			}
			if err := json.Unmarshal(body, r.Out); err != nil {
				return fmt.Errorf("the server's answer could not be read: %w", err)
			}
			return nil

		case status == http.StatusUnauthorized && !r.NoAuth && !renewed:
			renewed = true
			if token, err = c.Tokens.Refresh(ctx, token); err != nil {
				return err
			}

		case status == http.StatusTooManyRequests && attempt < maxAttempts:
			wait := retryAfter(header)
			if wait > c.MaxRetryWait {
				return newError(status, header, body)
			}
			if err := c.wait(ctx, wait); err != nil {
				return err
			}

		default:
			return newError(status, header, body)
		}
	}
}

func (c *Client) send(ctx context.Context, r Request, payload []byte, token, key string) (int, http.Header, []byte, error) {
	target := c.BaseURL + "/api/v1" + r.Path
	if len(r.Query) > 0 {
		target += "?" + r.Query.Encode()
	}

	var reader io.Reader
	if payload != nil {
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, target, reader)
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", version.UserAgent())
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()

	// No list this client asks for comes near this; it bounds a broken server.
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return 0, nil, nil, err
	}
	return resp.StatusCode, resp.Header, body, nil
}

func (c *Client) wait(ctx context.Context, d time.Duration) error {
	if c.sleep != nil {
		return c.sleep(ctx, d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// retryAfter reads Retry-After as seconds or an HTTP date. With neither, one
// second.
func retryAfter(h http.Header) time.Duration {
	raw := h.Get("Retry-After")
	if seconds, err := strconv.Atoi(raw); err == nil && seconds >= 0 {
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(raw); err == nil {
		if d := time.Until(at); d > 0 {
			return d
		}
		return 0
	}
	return time.Second
}

func newUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // the system's random source is gone; nothing sensible to do
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// ErrSignedOut means there is no stored session for this host.
var ErrSignedOut = errors.New("not signed in")

// ErrSessionEnded means the server no longer accepts the stored session: it
// was revoked, expired, or the password or two-factor settings changed.
var ErrSessionEnded = errors.New("your session has ended")

// NetworkError is a request that never got an answer.
type NetworkError struct {
	Host string
	Err  error
}

func (e *NetworkError) Error() string { return "cannot reach " + e.Host + ": " + e.Err.Error() }
func (e *NetworkError) Unwrap() error { return e.Err }

// Error is a non-2xx answer in the API's {"errors": {...}} shape.
type Error struct {
	Status int
	// Detail is errors.detail, e.g. "not found" or "stale_record".
	Detail string
	// Fields holds per-field validation messages, when the server sent them.
	Fields map[string][]string
	// RetryAfter is set on a 429.
	RetryAfter time.Duration
	// Current is the record as it now stands, sent with a stale-write 409.
	Current json.RawMessage
}

func (e *Error) Error() string {
	switch {
	case e.Status == http.StatusTooManyRequests:
		return fmt.Sprintf("rate limited; try again in %s", e.RetryAfter.Round(time.Second))
	case e.Detail == "stale_record":
		return "someone else changed this record first; nothing was saved"
	case e.Detail != "":
		return fmt.Sprintf("%s (HTTP %d)", e.Detail, e.Status)
	default:
		return fmt.Sprintf("the server answered HTTP %d", e.Status)
	}
}

func newError(status int, header http.Header, body []byte) *Error {
	e := &Error{Status: status}
	if status == http.StatusTooManyRequests {
		e.RetryAfter = retryAfter(header)
	}

	var envelope struct {
		Errors json.RawMessage `json:"errors"`
		Data   json.RawMessage `json:"data"`
	}
	if json.Unmarshal(body, &envelope) != nil {
		return e
	}
	e.Current = envelope.Data

	// errors is {"detail": "..."} for most failures, and a map of field to
	// messages for a rejected changeset. Either may carry the other.
	var fields map[string]json.RawMessage
	if json.Unmarshal(envelope.Errors, &fields) != nil {
		return e
	}
	for name, raw := range fields {
		var text string
		var list []string
		switch {
		case name == "detail" && json.Unmarshal(raw, &text) == nil:
			e.Detail = text
		case name == "fields":
			var nested map[string][]string
			if json.Unmarshal(raw, &nested) == nil {
				for k, v := range nested {
					e.addField(k, v)
				}
			}
		case json.Unmarshal(raw, &list) == nil:
			e.addField(name, list)
		}
	}
	return e
}

func (e *Error) addField(name string, messages []string) {
	if e.Fields == nil {
		e.Fields = map[string][]string{}
	}
	e.Fields[name] = append(e.Fields[name], messages...)
}
