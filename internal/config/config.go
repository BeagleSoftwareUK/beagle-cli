// Package config resolves where the client keeps its files and which Beagle
// CRM host it talks to.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// DefaultHost is production. Beta and local servers are reached with --host,
// BEAGLE_HOST, or `beagle setup`.
const DefaultHost = "https://beaglecrm.uk"

// Storage names where credentials are kept.
const (
	StorageKeyring = "keyring"
	StorageFile    = "file"
)

// Config is the content of config.json.
type Config struct {
	Host string `json:"host,omitempty"`
	// CredentialStorage is "keyring" unless the user explicitly chose the
	// plaintext file at sign-in.
	CredentialStorage string `json:"credential_storage,omitempty"`
}

// Dir is the directory holding config.json, the credentials lock and, only if
// the user asked for it, the credentials file.
func Dir() (string, error) {
	if dir := os.Getenv("BEAGLE_CONFIG_DIR"); dir != "" {
		return dir, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("cannot find a configuration directory: %w", err)
	}
	return filepath.Join(base, "beagle"), nil
}

// Load reads config.json. A missing file is an empty configuration.
func Load() (Config, error) {
	var cfg Config
	dir, err := Dir()
	if err != nil {
		return cfg, err
	}
	raw, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return cfg, fmt.Errorf("config.json is not valid JSON: %w", err)
	}
	return cfg, nil
}

// Save writes config.json atomically.
func Save(cfg Config) error {
	dir, err := Dir()
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomic(filepath.Join(dir, "config.json"), append(raw, '\n'))
}

// WriteFileAtomic writes a private file by writing a temporary one beside it
// and renaming it into place, so a reader never sees half a file.
func WriteFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// ResolveHost picks the host: the flag, then BEAGLE_HOST, then config.json,
// then production.
func ResolveHost(flag string, cfg Config) (string, error) {
	for _, candidate := range []string{flag, os.Getenv("BEAGLE_HOST"), cfg.Host, DefaultHost} {
		if candidate != "" {
			return NormaliseHost(candidate)
		}
	}
	return DefaultHost, nil
}

// NormaliseHost validates a host and returns it as scheme://host[:port].
// Plain http is accepted only for a loopback address: a token must not cross
// a network in the clear.
func NormaliseHost(raw string) (string, error) {
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("%q is not a valid host", raw)
	}
	if u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%q must be a bare address such as https://beaglecrm.uk", raw)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopback(u.Hostname()) {
			return "", fmt.Errorf("%q uses http; only https is accepted, except for a local address", raw)
		}
	default:
		return "", fmt.Errorf("%q must start with https://", raw)
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// EnsureDir creates a private directory if it is missing.
func EnsureDir(dir string) error { return os.MkdirAll(dir, 0o700) }
