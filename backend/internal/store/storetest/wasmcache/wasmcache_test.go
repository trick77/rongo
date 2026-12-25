package wasmcache

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ncruces/go-sqlite3"
)

// A truncated entry once failed every database test, on every run, until the
// cache directory was deleted by hand.
func TestLoad_dropsAnEntryItCannotRead(t *testing.T) {
	// Given: the cache init filled, its entry cut short
	base, err := os.UserCacheDir()
	if err != nil {
		t.Skip(err)
	}
	entries, _ := filepath.Glob(filepath.Join(base, dirName, "wazero-*", "*"))
	if len(entries) == 0 {
		t.Skip("init could not fill the cache here")
	}
	dir := t.TempDir()
	for _, e := range entries {
		body, err := os.ReadFile(e)
		if err != nil {
			t.Fatal(err)
		}
		version := filepath.Join(dir, filepath.Base(filepath.Dir(e)))
		if err := os.MkdirAll(version, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(version, filepath.Base(e)), body[:len(body)/2], 0o600); err != nil {
			t.Fatal(err)
		}
	}
	before := sqlite3.RuntimeConfig

	// When
	err = load(dir)

	// Then: go-sqlite3 is left as it was and the next run starts clean
	if err == nil {
		t.Fatal("load() err = nil on a truncated entry")
	}
	if sqlite3.RuntimeConfig != before {
		t.Error("go-sqlite3 was handed the broken cache")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "wazero-*")); len(left) != 0 {
		t.Errorf("the broken entry is still there: %v", left)
	}
}

func TestLoad_aDirectoryItCannotUseIsAnError(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := load(file); err == nil {
		t.Error("load() err = nil for a path that is a file")
	}
}
