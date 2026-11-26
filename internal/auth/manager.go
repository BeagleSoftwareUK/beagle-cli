package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/gofrs/flock"

	"github.com/BeagleSoftwareUK/beagle-cli/internal/api"
	"github.com/BeagleSoftwareUK/beagle-cli/internal/config"
)

// An access token this close to expiry is renewed before use, so a request
// does not leave with a token that dies on the way.
const expirySkew = 60 * time.Second

// Refresher is the one server call the manager makes.
type Refresher interface {
	RefreshTokens(ctx context.Context, refreshToken string) (api.Tokens, error)
}

// Manager hands out the access token for one host and renews it.
//
// The server's refresh tokens are single use, and presenting a spent one
// revokes the whole device. Two beagle processes refreshing at the same
// moment would do exactly that, so a refresh holds a lock file, re-reads the
// store once it has the lock (another process may already have refreshed),
// and writes the new pair before anything uses it.
type Manager struct {
	Host     string
	Store    Store
	Server   Refresher
	LockPath string
	// LockTimeout bounds the wait for another process's refresh.
	LockTimeout time.Duration

	mu     sync.Mutex
	cached *Credentials
	now    func() time.Time
}

// NewManager builds the manager for host, with its lock beside config.json.
func NewManager(host string, store Store, server Refresher) (*Manager, error) {
	dir, err := config.Dir()
	if err != nil {
		return nil, err
	}
	return &Manager{
		Host:        host,
		Store:       store,
		Server:      server,
		LockPath:    filepath.Join(dir, "credentials.lock"),
		LockTimeout: 30 * time.Second,
	}, nil
}

func (m *Manager) clock() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

// Token returns an access token with at least a minute left.
func (m *Manager) Token(ctx context.Context) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	creds, err := m.current()
	if err != nil {
		return "", err
	}
	if m.fresh(creds) {
		return creds.AccessToken, nil
	}
	return m.refresh(ctx, creds.AccessToken)
}

// Refresh returns a token other than stale, which the server refused.
func (m *Manager) Refresh(ctx context.Context, stale string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.refresh(ctx, stale)
}

func (m *Manager) fresh(c *Credentials) bool {
	return c.AccessExpiresAt.Sub(m.clock()) > expirySkew
}

func (m *Manager) current() (*Credentials, error) {
	if m.cached != nil {
		return m.cached, nil
	}
	creds, err := m.Store.Load(m.Host)
	if err != nil {
		return nil, err
	}
	if creds == nil {
		return nil, api.ErrSignedOut
	}
	m.cached = creds
	return creds, nil
}

// refresh renews the pair unless another process already has. stale is the
// access token the caller holds.
func (m *Manager) refresh(ctx context.Context, stale string) (string, error) {
	unlock, err := m.lock(ctx)
	if err != nil {
		return "", err
	}
	defer unlock()
	return m.renew(ctx, stale)
}

// lock takes the lock file every process changing this host's session holds.
func (m *Manager) lock(ctx context.Context) (unlock func(), err error) {
	if err := config.EnsureDir(filepath.Dir(m.LockPath)); err != nil {
		return nil, err
	}
	lock := flock.New(m.LockPath)
	lockCtx, cancel := context.WithTimeout(ctx, m.LockTimeout)
	defer cancel()
	locked, err := lock.TryLockContext(lockCtx, 50*time.Millisecond)
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err() // interrupted, not kept waiting
	case locked:
		return func() { _ = lock.Unlock() }, nil
	case err == nil || errors.Is(err, context.DeadlineExceeded):
		return nil, fmt.Errorf("another beagle process is holding the sign-in lock (%s)", m.LockPath)
	default:
		return nil, fmt.Errorf("cannot lock %s: %w", m.LockPath, err)
	}
}

// renew is refresh with the lock already held.
func (m *Manager) renew(ctx context.Context, stale string) (string, error) {
	// Whatever this process remembers may be out of date by now.
	m.cached = nil
	stored, err := m.Store.Load(m.Host)
	if err != nil {
		return "", err
	}
	if stored == nil {
		return "", api.ErrSignedOut
	}
	if stored.AccessToken != stale && m.fresh(stored) {
		// Another process refreshed while this one waited. Use its result;
		// spending the refresh token again would revoke the device.
		m.cached = stored
		return stored.AccessToken, nil
	}

	tokens, err := m.Server.RefreshTokens(ctx, stored.RefreshToken)
	if err != nil {
		var apiErr *api.Error
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusUnauthorized {
			// The server will never accept this pair again. Anything softer
			// (a timeout, a 502) keeps it, or a passing fault would sign
			// people out.
			_ = m.Store.Delete(m.Host)
			return "", api.ErrSessionEnded
		}
		return "", err
	}

	next, err := FromTokens(tokens)
	if err != nil {
		return "", err
	}
	// Saved before it is used. If the save fails the new pair is dropped; the
	// server accepts the previous refresh token once more for a minute when
	// the new access token was never used, so the next run recovers.
	if err := m.Store.Save(m.Host, next); err != nil {
		return "", fmt.Errorf("the renewed session could not be saved: %w", err)
	}
	m.cached = &next
	return next.AccessToken, nil
}

// Forget drops what this process remembers, after a sign-out or an
// organisation switch has rewritten the store.
func (m *Manager) Forget() {
	m.mu.Lock()
	m.cached = nil
	m.mu.Unlock()
}

// FromTokens converts the server's answer into stored credentials.
func FromTokens(t api.Tokens) (Credentials, error) {
	if t.AccessToken == "" || t.RefreshToken == "" {
		return Credentials{}, errors.New("the server's answer carried no session")
	}
	access, err := time.Parse(time.RFC3339, t.AccessExpiresAt)
	if err != nil {
		return Credentials{}, fmt.Errorf("unreadable access_expires_at: %w", err)
	}
	refresh, err := time.Parse(time.RFC3339, t.RefreshExpiresAt)
	if err != nil {
		return Credentials{}, fmt.Errorf("unreadable refresh_expires_at: %w", err)
	}
	return Credentials{
		AccessToken:      t.AccessToken,
		RefreshToken:     t.RefreshToken,
		AccessExpiresAt:  access,
		RefreshExpiresAt: refresh,
	}, nil
}

// Switch replaces the session with the pair call returns (an organisation
// switch), holding the refresh lock from before the call until the new pair
// is saved. The switch spends the old pair, so a refresh in another process
// must not run in between: it would either be overwritten or present a spent
// token, which revokes the device.
//
// call gets the access token to use. It must not go back through this
// manager, which is locked.
func (m *Manager) Switch(ctx context.Context, call func(ctx context.Context, accessToken string) (api.Tokens, error)) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	unlock, err := m.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()

	// With no stale token named, renew returns the stored token if it is
	// still good and refreshes it otherwise.
	token, err := m.renew(ctx, "")
	if err != nil {
		return err
	}
	tokens, err := call(ctx, token)
	if err != nil {
		return err
	}
	next, err := FromTokens(tokens)
	if err != nil {
		return err
	}
	if err := m.Store.Save(m.Host, next); err != nil {
		return fmt.Errorf("the new session could not be saved: %w", err)
	}
	m.cached = &next
	return nil
}

// ForgetElsewhere removes host's session from the store cfg does NOT select.
// Signing in to the keychain must not leave an earlier plain-file copy of the
// session on disk, and the other way round. Best effort: the other store may
// not exist on this machine.
func ForgetElsewhere(cfg config.Config, host string) {
	other := cfg
	other.CredentialStorage = config.StorageFile
	if cfg.CredentialStorage == config.StorageFile {
		other.CredentialStorage = config.StorageKeyring
	}
	if store, err := NewStore(other); err == nil {
		_ = store.Delete(host)
	}
}
