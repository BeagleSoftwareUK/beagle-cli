package auth

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/BeagleSoftwareUK/beagle-cli/internal/config"
)

func TestFileStoreIsPrivateAndPerHost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "credentials.json")
	store := &FileStore{Path: path}

	if got, err := store.Load("https://a.example"); got != nil || err != nil {
		t.Fatalf("no file yet: %+v %v", got, err)
	}
	if err := store.Save("https://a.example", Credentials{AccessToken: "a"}); err != nil {
		t.Fatal(err)
	}
	store.Save("https://b.example", Credentials{AccessToken: "b"})

	if runtime.GOOS != "windows" {
		info, _ := os.Stat(path)
		if info.Mode().Perm() != 0o600 {
			t.Errorf("file mode = %o, want 600", info.Mode().Perm())
		}
		dir, _ := os.Stat(filepath.Dir(path))
		if dir.Mode().Perm() != 0o700 {
			t.Errorf("directory mode = %o, want 700", dir.Mode().Perm())
		}
	}

	store.Delete("https://a.example")
	if a, _ := store.Load("https://a.example"); a != nil {
		t.Fatal("deleted credentials are still there")
	}
	if b, _ := store.Load("https://b.example"); b == nil || b.AccessToken != "b" {
		t.Fatalf("b = %+v", b)
	}
	store.Delete("https://b.example")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("the file outlived its last session")
	}
}

func TestTheFileStoreIsOnlyUsedWhenAskedFor(t *testing.T) {
	t.Setenv("BEAGLE_CONFIG_DIR", t.TempDir())
	for storage, wantFile := range map[string]bool{"": false, config.StorageKeyring: false, "anything-else": false, config.StorageFile: true} {
		store, err := NewStore(config.Config{CredentialStorage: storage})
		if err != nil {
			t.Fatal(err)
		}
		if _, isFile := store.(*FileStore); isFile != wantFile {
			t.Errorf("storage %q: file store = %v, want %v", storage, isFile, wantFile)
		}
	}
}
