// Package upgrade replaces the running binary with a newer published build.
//
// What it trusts: the release list and the files come from GitHub over TLS,
// and the archive must match the SHA-256 in that release's checksums.txt
// before anything on disk is touched. The checksum guards against a damaged
// or swapped download; it does not prove who made the release.
package upgrade

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const (
	// DefaultAPI and Repo say where releases are published.
	DefaultAPI = "https://api.github.com"
	Repo       = "BeagleSoftwareUK/beagle-cli"

	checksumsName = "checksums.txt"
	// No build is anywhere near this; it bounds what a bad answer can cost.
	maxDownload = 100 << 20
)

// ErrNoBackup means there is no earlier binary to go back to.
var ErrNoBackup = errors.New("there is no earlier version to go back to")

// ErrUnreachable and ErrRateLimited say why the release server gave nothing,
// so a script can tell "try again later" from a real failure.
var (
	ErrUnreachable = errors.New("the release server could not be reached")
	ErrRateLimited = errors.New("the release server is limiting requests from this address; try again in a while")
)

// ManagedError means a package manager owns the binary and must upgrade it.
type ManagedError struct{ Manager, Command string }

func (e *ManagedError) Error() string {
	return fmt.Sprintf("this beagle was installed with %s; run `%s`", e.Manager, e.Command)
}

// Updater finds and installs releases.
type Updater struct {
	HTTP      *http.Client
	API       string // DefaultAPI, or a test server
	UserAgent string
	GOOS      string
	GOARCH    string
	// Exe is the binary to replace, with symlinks resolved.
	Exe string
}

// Release is one published version.
type Release struct {
	Version string // without the leading "v"
	assets  map[string]string
}

// Latest reads the newest published release.
func (u *Updater) Latest(ctx context.Context) (Release, error) {
	body, err := u.get(ctx, u.API+"/repos/"+Repo+"/releases/latest", 1<<20)
	if err != nil {
		return Release{}, err
	}
	var raw struct {
		TagName string `json:"tag_name"`
		Assets  []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(body, &raw); err != nil || raw.TagName == "" {
		return Release{}, errors.New("the list of releases could not be read")
	}
	rel := Release{Version: strings.TrimPrefix(raw.TagName, "v"), assets: map[string]string{}}
	for _, a := range raw.Assets {
		rel.assets[a.Name] = a.URL
	}
	return rel, nil
}

// ArchiveName is the release file for this machine.
func (u *Updater) ArchiveName() string {
	ext := ".tar.gz"
	if u.GOOS == "windows" {
		ext = ".zip"
	}
	return "beagle_" + u.GOOS + "_" + u.GOARCH + ext
}

func (u *Updater) binaryName() string {
	if u.GOOS == "windows" {
		return "beagle.exe"
	}
	return "beagle"
}

// Backup is where the replaced binary is kept.
func (u *Updater) Backup() string { return u.Exe + ".old" }

// Managed reports a package manager that owns the binary, if one does.
func (u *Updater) Managed() error {
	// Only the folders a package manager keeps its own files in. A beagle
	// that someone put in /opt/homebrew/bin by hand is theirs, not Homebrew's;
	// one Homebrew installed is a link there, and Exe is what it points to.
	p := filepath.ToSlash(u.Exe)
	switch {
	case strings.Contains(p, "/Cellar/"), strings.Contains(p, "/Caskroom/"):
		return &ManagedError{"Homebrew", "brew upgrade --cask beagle"}
	case strings.Contains(strings.ToLower(p), "/scoop/apps/"):
		return &ManagedError{"Scoop", "scoop update beagle"}
	}
	return nil
}

// Apply downloads rel, checks it, and puts it in place of the running binary.
// The binary it replaces is kept beside it (see Backup). Nothing on disk
// changes unless the download matches its published checksum.
func (u *Updater) Apply(ctx context.Context, rel Release) error {
	if err := u.Managed(); err != nil {
		return err
	}
	name := u.ArchiveName()
	archiveURL, ok := rel.assets[name]
	sumsURL, hasSums := rel.assets[checksumsName]
	if !ok || !hasSums {
		return fmt.Errorf("version %s has no build for %s %s", rel.Version, u.GOOS, u.GOARCH)
	}

	sums, err := u.get(ctx, sumsURL, 1<<20)
	if err != nil {
		return err
	}
	want, ok := checksumFor(sums, name)
	if !ok {
		return fmt.Errorf("version %s publishes no checksum for %s", rel.Version, name)
	}
	archive, err := u.get(ctx, archiveURL, maxDownload)
	if err != nil {
		return err
	}
	if got := sha256.Sum256(archive); hex.EncodeToString(got[:]) != want {
		return errors.New("the download does not match its published checksum; nothing was changed")
	}

	binary, err := extract(archive, name, u.binaryName())
	if err != nil {
		return err
	}
	return u.swap(binary)
}

// swap writes the new binary beside the old one, then renames: old to the
// backup, new into place. A running program can be renamed on every system we
// build for, Windows included, but not overwritten.
func (u *Updater) swap(binary []byte) error {
	dir := filepath.Dir(u.Exe)
	tmp, err := os.CreateTemp(dir, ".beagle-new-*")
	if err != nil {
		return fmt.Errorf("%s cannot be written to (%w); install again, or run this with the rights that folder needs", dir, err)
	}
	defer os.Remove(tmp.Name()) // a no-op once it has been renamed
	if _, err := tmp.Write(binary); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		return err
	}

	backup := u.Backup()
	if err := clear(backup); err != nil {
		return err
	}
	if err := os.Rename(u.Exe, backup); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), u.Exe); err != nil {
		// Put the old one back rather than leave no binary at all.
		if undo := os.Rename(backup, u.Exe); undo != nil {
			return fmt.Errorf("%w; the previous version is at %s", err, backup)
		}
		return err
	}
	return nil
}

// clear removes the previous backup. On Windows that fails while a beagle
// started before the last upgrade is still running, because the backup is the
// program it is running from.
func clear(backup string) error {
	err := os.Remove(backup)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return fmt.Errorf("the previous version at %s cannot be replaced (%w); close any other beagle that is still running and try again", backup, err)
}

// Rollback puts the binary kept by the last upgrade back, and keeps the one
// it replaces in its turn, so a second rollback undoes the first.
func (u *Updater) Rollback() error {
	if err := u.Managed(); err != nil {
		return err
	}
	backup := u.Backup()
	if _, err := os.Stat(backup); err != nil {
		return ErrNoBackup
	}
	aside := u.Exe + ".swap"
	os.Remove(aside)
	if err := os.Rename(u.Exe, aside); err != nil {
		return err
	}
	if err := os.Rename(backup, u.Exe); err != nil {
		os.Rename(aside, u.Exe)
		return err
	}
	return os.Rename(aside, backup)
}

func (u *Updater) get(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", u.UserAgent)
	req.Header.Set("Accept", "application/vnd.github+json, application/octet-stream")
	client := u.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, errors.New("no published version was found")
	case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests:
		return nil, ErrRateLimited
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("the release server answered %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("%w: the download was cut short: %w", ErrUnreachable, err)
	}
	if int64(len(body)) > limit {
		return nil, errors.New("the download is larger than any real release")
	}
	return body, nil
}

// checksumFor finds name's SHA-256 in a checksums.txt ("<hex>  <name>" lines).
func checksumFor(sums []byte, name string) (string, bool) {
	for _, line := range strings.Split(string(sums), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == name && len(fields[0]) == sha256.Size*2 {
			return strings.ToLower(fields[0]), true
		}
	}
	return "", false
}

// extract returns the one file named binary from the archive. Only that exact
// name is read; nothing is written by path, so no entry can land elsewhere.
func extract(archive []byte, archiveName, binary string) ([]byte, error) {
	missing := fmt.Errorf("%s has no %s in it", archiveName, binary)
	if strings.HasSuffix(archiveName, ".zip") {
		zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
		if err != nil {
			return nil, fmt.Errorf("%s could not be opened: %w", archiveName, err)
		}
		for _, f := range zr.File {
			if f.Name != binary {
				continue
			}
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			return readBinary(rc)
		}
		return nil, missing
	}

	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, fmt.Errorf("%s could not be opened: %w", archiveName, err)
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil, missing
		}
		if err != nil {
			return nil, fmt.Errorf("%s could not be read: %w", archiveName, err)
		}
		if h.Typeflag == tar.TypeReg && h.Name == binary {
			return readBinary(tr)
		}
	}
}

func readBinary(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxDownload+1))
	if err != nil {
		return nil, err
	}
	if len(b) == 0 || len(b) > maxDownload {
		return nil, errors.New("the build inside the download is not a plausible size")
	}
	return b, nil
}
