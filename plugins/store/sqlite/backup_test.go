package sqlite

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestBackupToCreatesConsistentRestorableSnapshot(t *testing.T) {
	dir := t.TempDir()
	sourcePath := filepath.Join(dir, "source.db")
	store, err := Open(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.JobStart("backup-job", "preserve this task", "workspace", dir); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec("INSERT INTO facts(job,key,value,version,updated_at) VALUES(?,?,?,?,?)",
		"backup-job", "answer", `{"ok":true}`, 1, 1); err != nil {
		t.Fatal(err)
	}

	backupPath := filepath.Join(dir, "nested", "snapshot.db")
	if err := os.Mkdir(filepath.Dir(backupPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := store.BackupTo(context.Background(), backupPath); err != nil {
		t.Fatalf("BackupTo: %v", err)
	}

	restored, err := Open(backupPath)
	if err != nil {
		t.Fatalf("open backup: %v", err)
	}
	defer restored.Close()
	task, err := restored.JobTask("backup-job")
	if err != nil {
		t.Fatal(err)
	}
	if task != "preserve this task" {
		t.Fatalf("restored task = %q", task)
	}
	var value string
	if err := restored.DB.QueryRow("SELECT value FROM facts WHERE job=? AND key=?", "backup-job", "answer").Scan(&value); err != nil {
		t.Fatal(err)
	}
	if value != `{"ok":true}` {
		t.Fatalf("restored fact = %q", value)
	}
}

func TestBackupToPreservesTransactionBoundaryDuringConcurrentWrites(t *testing.T) {
	dir := t.TempDir()
	sourcePath := filepath.Join(dir, "concurrent.db")
	source, err := Open(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()

	if _, err := source.DB.Exec(`
		CREATE TABLE backup_consistency_state (id INTEGER PRIMARY KEY CHECK(id=1), n INTEGER NOT NULL);
		INSERT INTO backup_consistency_state(id, n) VALUES(1, 0);
		CREATE TABLE backup_consistency_rows (n INTEGER PRIMARY KEY);
	`); err != nil {
		t.Fatal(err)
	}

	writer, err := Open(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()

	started := make(chan struct{})
	var startedOnce sync.Once
	signalStarted := func() { startedOnce.Do(func() { close(started) }) }
	writerDone := make(chan error, 1)
	go func() {
		defer signalStarted()
		for n := 1; n <= 300; n++ {
			tx, err := writer.DB.Begin()
			if err != nil {
				writerDone <- err
				return
			}
			if _, err := tx.Exec("INSERT INTO backup_consistency_rows(n) VALUES(?)", n); err != nil {
				_ = tx.Rollback()
				writerDone <- err
				return
			}
			if _, err := tx.Exec("UPDATE backup_consistency_state SET n=? WHERE id=1", n); err != nil {
				_ = tx.Rollback()
				writerDone <- err
				return
			}
			if err := tx.Commit(); err != nil {
				writerDone <- err
				return
			}
			if n == 1 {
				signalStarted()
			}
			time.Sleep(time.Millisecond)
		}
		writerDone <- nil
	}()

	<-started
	backupPath := filepath.Join(dir, "concurrent-snapshot.db")
	backupErr := source.BackupTo(context.Background(), backupPath)
	writerErr := <-writerDone
	if backupErr != nil {
		t.Fatalf("BackupTo during concurrent writes: %v", backupErr)
	}
	if writerErr != nil {
		t.Fatalf("concurrent writer: %v", writerErr)
	}

	restored, err := Open(backupPath)
	if err != nil {
		t.Fatalf("open concurrent snapshot: %v", err)
	}
	defer restored.Close()

	var stateN, rowCount int
	if err := restored.DB.QueryRow("SELECT n FROM backup_consistency_state WHERE id=1").Scan(&stateN); err != nil {
		t.Fatal(err)
	}
	if err := restored.DB.QueryRow("SELECT COUNT(*) FROM backup_consistency_rows").Scan(&rowCount); err != nil {
		t.Fatal(err)
	}
	if stateN != rowCount {
		t.Fatalf("snapshot crossed a transaction boundary: state n=%d, row count=%d", stateN, rowCount)
	}
	var maxN int
	if err := restored.DB.QueryRow("SELECT COALESCE(MAX(n), 0) FROM backup_consistency_rows").Scan(&maxN); err != nil {
		t.Fatal(err)
	}
	if stateN != maxN {
		t.Fatalf("snapshot state n=%d, max committed row=%d", stateN, maxN)
	}
}

func TestBackupToDoesNotReplaceExistingDestination(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(filepath.Join(dir, "source.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	destination := filepath.Join(dir, "existing.db")
	if err := os.WriteFile(destination, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.BackupTo(context.Background(), destination); err == nil {
		t.Fatal("BackupTo unexpectedly replaced an existing destination")
	}
	got, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "keep me" {
		t.Fatalf("existing destination changed to %q", got)
	}
}

func TestBackupToRejectsCanceledContextAndCleansTemporaryFile(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(filepath.Join(dir, "source.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	destination := filepath.Join(dir, "canceled.db")
	if err := store.BackupTo(ctx, destination); err == nil {
		t.Fatal("BackupTo unexpectedly succeeded with canceled context")
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatalf("destination exists after canceled backup: %v", err)
	}
	matches, err := filepath.Glob(filepath.Join(dir, ".loom-sqlite-backup-*.tmp*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("temporary backup files remain: %v", matches)
	}
}

func TestBackupToRequiresDestinationDirectory(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(filepath.Join(dir, "source.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	err = store.BackupTo(context.Background(), filepath.Join(dir, "missing", "backup.db"))
	if err == nil {
		t.Fatal("BackupTo unexpectedly accepted a missing parent directory")
	}
}

func TestBackupToEscapesURIReservedPathCharacters(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(filepath.Join(dir, "source #? database.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.JobStart("uri-job", "URI path survives", "workspace", dir); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(dir, "backup # folder", "snapshot #1.db")
	if err := os.Mkdir(filepath.Dir(destination), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := store.BackupTo(context.Background(), destination); err != nil {
		t.Fatalf("BackupTo with URI-reserved path characters: %v", err)
	}
	restored, err := Open(destination)
	if err != nil {
		t.Fatalf("open backup with URI-reserved path characters: %v", err)
	}
	defer restored.Close()
	task, err := restored.JobTask("uri-job")
	if err != nil {
		t.Fatal(err)
	}
	if task != "URI path survives" {
		t.Fatalf("restored task = %q", task)
	}
}
