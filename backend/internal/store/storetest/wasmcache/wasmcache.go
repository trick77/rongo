// Package wasmcache keeps SQLite's compiled wasm on disk between test
// binaries. Test-only: imported for its init by storetest and by the tests that
// open a database without it.
//
// go-sqlite3 compiles the module on a process's first connection. Under -race
// that is 7 to 18 seconds, paid once by every test binary that opens a
// database, whatever its tests do: it was most of the suite's time.
package wasmcache

import (
	"context"
	"os"
	"path/filepath"
	"syscall"

	// Sets sqlite3.Binary, which has to be there before Initialize.
	_ "github.com/asg017/sqlite-vec-go-bindings/ncruces"
	"github.com/ncruces/go-sqlite3"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

// A failure here costs time, not correctness: without the cache go-sqlite3
// compiles the module itself, as it did before.
func init() {
	base, err := os.UserCacheDir()
	if err != nil {
		return
	}
	_ = load(filepath.Join(base, dirName))
}

const dirName = "rongo-test-wasm"

func load(dir string) error {
	// wazero keys entries by module, its own version and CPU features.
	cache, err := wazero.NewCompilationCacheWithDir(dir)
	if err != nil {
		return err
	}
	// go test starts several binaries at once. On an empty cache one compiles,
	// the others wait for its result instead of all doing the same work.
	lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // the user's own cache dir
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }() // releases the flock
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	// go-sqlite3's own default for 64 bit, plus the cache.
	cfg := wazero.NewRuntimeConfig().
		WithMemoryLimitPages(4096).
		WithCoreFeatures(api.CoreFeaturesV2).
		WithCompilationCache(cache)
	// Compiled here first: go-sqlite3 initializes once and keeps an error for
	// good, and wazero never drops an entry it cannot read. A truncated entry
	// or a full disk would fail every database test until someone found the
	// directory. The cache holds the result, go-sqlite3 does not compile again.
	if _, err := wazero.NewRuntimeWithConfig(context.Background(), cfg).
		CompileModule(context.Background(), sqlite3.Binary); err != nil {
		entries, _ := filepath.Glob(filepath.Join(dir, "wazero-*"))
		for _, e := range entries {
			_ = os.RemoveAll(e)
		}
		return err
	}
	sqlite3.RuntimeConfig = cfg
	return nil
}
