package loop

import (
	"path/filepath"
	"testing"

	"github.com/thkx/loom/kernel/coord"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestDelegationRuntimeRequiresJobLock(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "loom.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	app := &App{Store: store, EventLog: store}
	if _, err := app.delegationRuntime(); err == nil {
		t.Fatal("delegation runtime was enabled without a JobLock")
	}

	lock, err := coord.NewFileLock(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	app.JobLock = lock
	if _, err := app.delegationRuntime(); err != nil {
		t.Fatalf("delegation runtime rejected a configured JobLock: %v", err)
	}
}

// mustTestJobLock gives App integration tests the same durable per-Job lock
// required by production delegation. Tests that exercise the fail-closed
// behavior intentionally construct an App without this helper.
func mustTestJobLock(t *testing.T, dbPath string) coord.Locker {
	t.Helper()
	lock, err := coord.NewFileLock(dbPath)
	if err != nil {
		t.Fatalf("create test JobLock: %v", err)
	}
	return lock
}
