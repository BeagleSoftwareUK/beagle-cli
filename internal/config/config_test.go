package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNormaliseHost(t *testing.T) {
	good := map[string]string{
		"beaglecrm.uk":               "https://beaglecrm.uk",
		"https://Beta.BeagleCRM.uk/": "https://beta.beaglecrm.uk",
		"http://127.0.0.1:4000":      "http://127.0.0.1:4000",
		"http://localhost:4000":      "http://localhost:4000",
	}
	for in, want := range good {
		if got, err := NormaliseHost(in); err != nil || got != want {
			t.Errorf("NormaliseHost(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	// A token must never travel in the clear or to an address with extras.
	for _, bad := range []string{"http://beaglecrm.uk", "ftp://beaglecrm.uk", "https://user:pw@beaglecrm.uk",
		"https://beaglecrm.uk/api/v1", "https://beaglecrm.uk?x=1", "https://", "http://127.0.0.1.evil.example"} {
		if got, err := NormaliseHost(bad); err == nil {
			t.Errorf("NormaliseHost(%q) = %q, want an error", bad, got)
		}
	}
}

func TestResolveHostPrefersFlagThenEnvironmentThenConfig(t *testing.T) {
	cfg := Config{Host: "https://config.example"}

	t.Setenv("BEAGLE_HOST", "")
	if got, _ := ResolveHost("", Config{}); got != DefaultHost {
		t.Errorf("nothing set: %q", got)
	}
	if got, _ := ResolveHost("", cfg); got != "https://config.example" {
		t.Errorf("config: %q", got)
	}
	t.Setenv("BEAGLE_HOST", "https://env.example")
	if got, _ := ResolveHost("", cfg); got != "https://env.example" {
		t.Errorf("environment: %q", got)
	}
	if got, _ := ResolveHost("flag.example", cfg); got != "https://flag.example" {
		t.Errorf("flag: %q", got)
	}
	if _, err := ResolveHost("http://flag.example", cfg); err == nil {
		t.Error("an http flag was accepted")
	}
}

func TestSaveAndLoad(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "beagle")
	t.Setenv("BEAGLE_CONFIG_DIR", dir)

	if cfg, err := Load(); err != nil || cfg != (Config{}) {
		t.Fatalf("no file yet: %+v %v", cfg, err)
	}
	want := Config{Host: "https://beta.beaglecrm.uk", CredentialStorage: StorageFile}
	if err := Save(want); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(); err != nil || got != want {
		t.Fatalf("got %+v %v", got, err)
	}
	// Nothing is left behind by the write-then-rename.
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != "config.json" {
		t.Errorf("directory holds %v", entries)
	}
}
