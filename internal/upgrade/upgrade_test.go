package upgrade

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func tarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg})
		tw.Write([]byte(body))
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func zipped(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, _ := zw.Create(name)
		w.Write([]byte(body))
	}
	zw.Close()
	return buf.Bytes()
}

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// published serves one release, version 1.3.0, with the given files.
func published(t *testing.T, files map[string][]byte) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/"+Repo+"/releases/latest" {
			var assets []string
			for name := range files {
				assets = append(assets, fmt.Sprintf(`{"name":%q,"browser_download_url":"%s/dl/%s"}`, name, srv.URL, name))
			}
			fmt.Fprintf(w, `{"tag_name":"v1.3.0","assets":[%s]}`, strings.Join(assets, ","))
			return
		}
		if body, ok := files[strings.TrimPrefix(r.URL.Path, "/dl/")]; ok {
			w.Write(body)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// installed puts an "old" binary in a fresh folder and returns an Updater for it.
func installed(t *testing.T, srv *httptest.Server, goos string) *Updater {
	t.Helper()
	name := "beagle"
	if goos == "windows" {
		name = "beagle.exe"
	}
	exe := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(exe, []byte("old build"), 0o755); err != nil {
		t.Fatal(err)
	}
	u := &Updater{HTTP: http.DefaultClient, UserAgent: "test", GOOS: goos, GOARCH: "arm64", Exe: exe}
	if srv != nil {
		u.API = srv.URL
	}
	return u
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestUpgradeReplacesTheBinaryAndKeepsTheOldOne(t *testing.T) {
	archive := tarGz(t, map[string]string{"README.md": "hello", "beagle": "new build"})
	srv := published(t, map[string][]byte{
		"beagle_linux_arm64.tar.gz": archive,
		"checksums.txt":             []byte("0000  other\n" + sum(archive) + "  beagle_linux_arm64.tar.gz\n"),
	})
	u := installed(t, srv, "linux")

	rel, err := u.Latest(context.Background())
	if err != nil || rel.Version != "1.3.0" {
		t.Fatalf("Latest = %+v, %v", rel, err)
	}
	if err := u.Apply(context.Background(), rel); err != nil {
		t.Fatal(err)
	}
	if got := read(t, u.Exe); got != "new build" {
		t.Errorf("the binary is %q", got)
	}
	if got := read(t, u.Backup()); got != "old build" {
		t.Errorf("the backup is %q", got)
	}
	// Windows has no execute bit to check.
	if info, _ := os.Stat(u.Exe); runtime.GOOS != "windows" && info.Mode().Perm()&0o100 == 0 {
		t.Error("the new binary cannot be run")
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(u.Exe), ".beagle-new-*"))
	if len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}

	// Back to the old one, and forward again.
	if err := u.Rollback(); err != nil {
		t.Fatal(err)
	}
	if read(t, u.Exe) != "old build" || read(t, u.Backup()) != "new build" {
		t.Error("rollback did not swap the two")
	}
	if err := u.Rollback(); err != nil || read(t, u.Exe) != "new build" {
		t.Errorf("a second rollback did not undo the first: %v", err)
	}
}

func TestWindowsBuildsComeFromAZip(t *testing.T) {
	archive := zipped(t, map[string]string{"LICENSE": "x", "beagle.exe": "new build"})
	srv := published(t, map[string][]byte{
		"beagle_windows_arm64.zip": archive,
		"checksums.txt":            []byte(sum(archive) + "  beagle_windows_arm64.zip\n"),
	})
	u := installed(t, srv, "windows")
	rel, _ := u.Latest(context.Background())
	if err := u.Apply(context.Background(), rel); err != nil {
		t.Fatal(err)
	}
	if read(t, u.Exe) != "new build" || read(t, u.Backup()) != "old build" {
		t.Error("the binary was not replaced")
	}
}

func TestNothingChangesUnlessTheDownloadMatchesItsChecksum(t *testing.T) {
	archive := tarGz(t, map[string]string{"beagle": "tampered build"})
	for name, sums := range map[string]string{
		"wrong checksum":         strings.Repeat("0", 64) + "  beagle_linux_arm64.tar.gz\n",
		"no line for this build": sum(archive) + "  beagle_linux_amd64.tar.gz\n",
		"empty":                  "",
	} {
		t.Run(name, func(t *testing.T) {
			srv := published(t, map[string][]byte{"beagle_linux_arm64.tar.gz": archive, "checksums.txt": []byte(sums)})
			u := installed(t, srv, "linux")
			rel, _ := u.Latest(context.Background())
			if err := u.Apply(context.Background(), rel); err == nil {
				t.Fatal("the upgrade went ahead")
			}
			if read(t, u.Exe) != "old build" {
				t.Error("the binary was changed")
			}
			if _, err := os.Stat(u.Backup()); err == nil {
				t.Error("a backup was made")
			}
		})
	}
}

func TestAReleaseWithoutABuildForThisMachineIsRefused(t *testing.T) {
	archive := tarGz(t, map[string]string{"beagle": "new build"})
	// No checksums file at all, and then no archive for this machine.
	for _, files := range []map[string][]byte{
		{"beagle_linux_arm64.tar.gz": archive},
		{"beagle_darwin_arm64.tar.gz": archive, "checksums.txt": []byte(sum(archive) + "  beagle_darwin_arm64.tar.gz\n")},
	} {
		u := installed(t, published(t, files), "linux")
		rel, _ := u.Latest(context.Background())
		err := u.Apply(context.Background(), rel)
		if err == nil || !strings.Contains(err.Error(), "no build for linux arm64") {
			t.Errorf("err = %v", err)
		}
		if read(t, u.Exe) != "old build" {
			t.Error("the binary was changed")
		}
	}
}

func TestAnArchiveWithoutTheBinaryChangesNothing(t *testing.T) {
	// The right name only in a folder, or as something other than a file.
	archive := tarGz(t, map[string]string{"bin/beagle": "nested", "../beagle": "escaping"})
	srv := published(t, map[string][]byte{
		"beagle_linux_arm64.tar.gz": archive,
		"checksums.txt":             []byte(sum(archive) + "  beagle_linux_arm64.tar.gz\n"),
	})
	u := installed(t, srv, "linux")
	rel, _ := u.Latest(context.Background())
	if err := u.Apply(context.Background(), rel); err == nil {
		t.Fatal("the upgrade went ahead")
	}
	if read(t, u.Exe) != "old build" {
		t.Error("the binary was changed")
	}
}

func TestABinaryOwnedByAPackageManagerIsLeftToIt(t *testing.T) {
	for path, manager := range map[string]string{
		"/opt/homebrew/Cellar/beagle/1.2.0/bin/beagle":     "Homebrew",
		"/opt/homebrew/Caskroom/beagle/1.2.0/beagle":       "Homebrew",
		"/home/linuxbrew/.linuxbrew/Cellar/b/1/bin/beagle": "Homebrew",
		`C:\Users\a\scoop\apps\beagle\current\beagle.exe`:  "Scoop",
	} {
		u := &Updater{Exe: strings.ReplaceAll(path, `\`, "/")}
		var managed *ManagedError
		if err := u.Apply(context.Background(), Release{}); !errors.As(err, &managed) || managed.Manager != manager {
			t.Errorf("%s: Apply err = %v", path, err)
		}
		if err := u.Rollback(); !errors.As(err, &managed) {
			t.Errorf("%s: Rollback err = %v", path, err)
		}
	}
	// A beagle someone put in a package manager's bin folder themselves is
	// theirs to upgrade: there is no formula to send them to.
	for _, own := range []string{"/home/a/.local/bin/beagle", "/opt/homebrew/bin/beagle", "/home/linuxbrew/.linuxbrew/bin/beagle", "C:/Users/a/scoop/shims/beagle.exe"} {
		if err := (&Updater{Exe: own}).Managed(); err != nil {
			t.Errorf("%s is refused: %v", own, err)
		}
	}
}

func TestRollbackWithNothingToGoBackTo(t *testing.T) {
	u := installed(t, nil, "linux")
	if err := u.Rollback(); !errors.Is(err, ErrNoBackup) {
		t.Errorf("err = %v", err)
	}
	if read(t, u.Exe) != "old build" {
		t.Error("the binary was changed")
	}
}

func TestTheReleaseServerSayingNo(t *testing.T) {
	for status, want := range map[int]string{404: "no published version", 403: "limiting requests", 500: "answered 500"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
		u := &Updater{API: srv.URL}
		_, err := u.Latest(context.Background())
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%d: err = %v", status, err)
		}
		if limited := errors.Is(err, ErrRateLimited); limited != (status == 403) {
			t.Errorf("%d: rate limited = %v", status, limited)
		}
		srv.Close()
	}
	// A server that is not there at all.
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	if _, err := (&Updater{API: gone.URL}).Latest(context.Background()); !errors.Is(err, ErrUnreachable) {
		t.Errorf("unreachable: err = %v", err)
	}
}

func TestABackupThatCannotBeRemovedStopsTheUpgradeBeforeAnythingMoves(t *testing.T) {
	archive := tarGz(t, map[string]string{"beagle": "new build"})
	srv := published(t, map[string][]byte{
		"beagle_linux_arm64.tar.gz": archive,
		"checksums.txt":             []byte(sum(archive) + "  beagle_linux_arm64.tar.gz\n"),
	})
	u := installed(t, srv, "linux")
	// Stands in for Windows refusing to delete a program that is running: a
	// folder with something in it cannot be removed either.
	os.MkdirAll(filepath.Join(u.Backup(), "held"), 0o755)
	rel, _ := u.Latest(context.Background())
	err := u.Apply(context.Background(), rel)
	if err == nil || !strings.Contains(err.Error(), "close any other beagle") {
		t.Fatalf("err = %v", err)
	}
	if read(t, u.Exe) != "old build" {
		t.Error("the binary was changed")
	}
}
