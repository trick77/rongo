// Package storetest opens the migrated temporary database every store-backed
// test starts from. Test-only: nothing outside a _test.go file imports it.
// store's own tests cannot use it (import cycle) and keep their openers.
package storetest

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/trick77/rongo/internal/store"
	// Its init.
	_ "github.com/trick77/rongo/internal/store/storetest/wasmcache"
)

// Open opens a fresh database under the test's temp dir, migrated for vectors
// of dim dimensions, and closes it when the test ends. Seeding stays with the
// caller: what a package needs in repo_state or users is its own fixture.
//
// The file is a copy of one the test binary migrated once: running every
// migration for every test cost more than most of the tests.
func Open(tb testing.TB, dim int) *sql.DB {
	tb.Helper()
	path := filepath.Join(tb.TempDir(), "rongo.db")
	db, err := openCopy(path, dim)
	if err != nil {
		tb.Fatalf("open a migrated database: %v", err)
	}
	tb.Cleanup(func() { _ = db.Close() })
	return db
}

var (
	imagesMu sync.Mutex
	images   = map[int][]byte{}
)

func openCopy(path string, dim int) (*sql.DB, error) {
	image, err := migrated(dim)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, image, 0o600); err != nil {
		return nil, err
	}
	return store.Open(path)
}

// migrated returns the bytes of an empty database migrated at dim.
func migrated(dim int) ([]byte, error) {
	imagesMu.Lock()
	defer imagesMu.Unlock()
	if image, ok := images[dim]; ok {
		return image, nil
	}
	dir, err := os.MkdirTemp("", "rongo-storetest-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "rongo.db")
	db, err := store.Open(path)
	if err != nil {
		return nil, err
	}
	// Close checkpoints the WAL into the file and deletes it; one left behind
	// would hold tables the copy then lacks.
	if err := errors.Join(store.Migrate(db, dim), db.Close()); err != nil {
		return nil, err
	}
	if _, err := os.Stat(path + "-wal"); err == nil {
		return nil, fmt.Errorf("%s-wal outlived the close, the file alone is not the database", path)
	}
	image, err := os.ReadFile(path) //nolint:gosec // a path made above
	if err == nil {
		images[dim] = image
	}
	return image, err
}
