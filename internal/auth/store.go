// Package auth signs the terminal in and keeps its session: browser approval
// with PKCE, storage in the operating system's keychain, and refresh that is
// safe when several beagle processes run at once.
//
// The structure follows patterns in Basecamp's hey-cli (MIT): one credential
// value per host, a lock held across a refresh, re-reading the store inside
// the lock, and saving a new token pair before using it.
package auth

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/BeagleSoftwareUK/beagle-cli/internal/config"
)

const keyringService = "beagle-cli"

// Credentials is one host's session. Both tokens live in one value so a
// rotated pair is always written together.
type Credentials struct {
	AccessToken      string    `json:"access_token"`
	RefreshToken     string    `json:"refresh_token"`
	AccessExpiresAt  time.Time `json:"access_expires_at"`
	RefreshExpiresAt time.Time `json:"refresh_expires_at"`
}

// Store keeps credentials, keyed by host.
type Store interface {
	// Load returns nil, nil when nothing is stored for host.
	Load(host string) (*Credentials, error)
	Save(host string, c Credentials) error
	Delete(host string) error
	// Describe says where credentials are kept, for `beagle doctor`.
	Describe() string
}

// NewStore returns the keychain store, or the plaintext file only when the
// configuration says the user chose it.
func NewStore(cfg config.Config) (Store, error) {
	if cfg.CredentialStorage == config.StorageFile {
		dir, err := config.Dir()
		if err != nil {
			return nil, err
		}
		return &FileStore{Path: filepath.Join(dir, "credentials.json")}, nil
	}
	return KeyringStore{}, nil
}

// KeyringStore keeps credentials in the macOS Keychain, Windows Credential
// Manager or the Secret Service on Linux.
type KeyringStore struct{}

func (KeyringStore) Describe() string { return "the operating system's keychain" }

func (KeyringStore) Load(host string) (*Credentials, error) {
	raw, err := keyring.Get(keyringService, host)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, &KeyringError{Err: err}
	}
	var c Credentials
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		// Unreadable is the same as absent: signing in again replaces it.
		return nil, nil
	}
	return &c, nil
}

func (KeyringStore) Save(host string, c Credentials) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if err := keyring.Set(keyringService, host, string(raw)); err != nil {
		return &KeyringError{Err: err}
	}
	return nil
}

func (KeyringStore) Delete(host string) error {
	err := keyring.Delete(keyringService, host)
	if err == nil || errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return &KeyringError{Err: err}
}

// KeyringError is a keychain that could not be used: none is running (a
// headless Linux box), or it refused.
type KeyringError struct{ Err error }

func (e *KeyringError) Error() string {
	return "the system keychain is not available: " + e.Err.Error()
}
func (e *KeyringError) Unwrap() error { return e.Err }

// FileStore keeps credentials in a 0600 JSON file. It exists for machines
// with no keychain and is used only when the user asks for it at sign-in.
type FileStore struct{ Path string }

func (s *FileStore) Describe() string { return "a plain file, " + s.Path }

func (s *FileStore) read() (map[string]Credentials, error) {
	all := map[string]Credentials{}
	raw, err := os.ReadFile(s.Path)
	if errors.Is(err, os.ErrNotExist) {
		return all, nil
	}
	if err != nil {
		return nil, err
	}
	if json.Unmarshal(raw, &all) != nil {
		return map[string]Credentials{}, nil
	}
	return all, nil
}

func (s *FileStore) Load(host string) (*Credentials, error) {
	all, err := s.read()
	if err != nil {
		return nil, err
	}
	if c, ok := all[host]; ok {
		return &c, nil
	}
	return nil, nil
}

func (s *FileStore) Save(host string, c Credentials) error {
	all, err := s.read()
	if err != nil {
		return err
	}
	all[host] = c
	return s.write(all)
}

func (s *FileStore) Delete(host string) error {
	all, err := s.read()
	if err != nil {
		return err
	}
	if _, ok := all[host]; !ok {
		return nil
	}
	delete(all, host)
	if len(all) == 0 {
		err := os.Remove(s.Path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return s.write(all)
}

func (s *FileStore) write(all map[string]Credentials) error {
	raw, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(s.Path, raw)
}
