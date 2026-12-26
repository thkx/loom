package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func openImmediateTxTestDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?_pragma=busy_timeout(100)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(2)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close database: %v", err)
		}
	})
	return db
}

func TestWithImmediateConnTxRollsBackOnCallbackError(t *testing.T) {
	db := openImmediateTxTestDB(t, filepath.Join(t.TempDir(), "rollback.db"))
	if _, err := db.Exec("CREATE TABLE records (value TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}

	wantErr := errors.New("injected failure")
	err := withImmediateConnTx(context.Background(), db, func(conn *sql.Conn) error {
		if _, err := conn.ExecContext(context.Background(), "INSERT INTO records(value) VALUES('uncommitted')"); err != nil {
			return err
		}
		return wantErr
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("withImmediateConnTx() error = %v, want %v", err, wantErr)
	}

	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM records").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("records after rollback = %d, want 0", count)
	}
}

func TestWithImmediateConnTxReservesWriterBeforeCallback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "concurrent.db")
	first := openImmediateTxTestDB(t, path)
	second := openImmediateTxTestDB(t, path)
	if _, err := first.Exec("CREATE TABLE records (value TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}

	entered := make(chan struct{})
	release := make(chan struct{})
	firstDone := make(chan error, 1)
	go func() {
		firstDone <- withImmediateConnTx(context.Background(), first, func(conn *sql.Conn) error {
			close(entered)
			<-release
			_, err := conn.ExecContext(context.Background(), "INSERT INTO records(value) VALUES('first')")
			return err
		})
	}()

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("immediate transaction callback did not start")
	}

	// A separate Store/connection cannot write after the callback's snapshot
	// has begun: BEGIN IMMEDIATE already owns SQLite's writer reservation.
	if _, err := second.Exec("INSERT INTO records(value) VALUES('second')"); err == nil {
		close(release)
		<-firstDone
		t.Fatal("concurrent writer unexpectedly succeeded while immediate transaction was held")
	}

	close(release)
	select {
	case err := <-firstDone:
		if err != nil {
			t.Fatalf("first immediate transaction: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first immediate transaction did not finish")
	}

	var count int
	if err := second.QueryRow("SELECT COUNT(*) FROM records").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("committed records = %d, want 1", count)
	}
}
