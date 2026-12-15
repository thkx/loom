package sqlite

import (
	"context"
	"database/sql"
	"fmt"
)

// withImmediateConnTx runs fn on one reserved SQLite writer connection.
// Unlike database/sql BeginTx with the default deferred mode, BEGIN IMMEDIATE
// obtains the writer reservation before fn can read its ownership snapshot.
// Every statement in fn must use the supplied connection.
func withImmediateConnTx(ctx context.Context, db *sql.DB, fn func(*sql.Conn) error) (err error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire SQLite connection: %w", err)
	}
	defer func() {
		if closeErr := conn.Close(); err == nil && closeErr != nil {
			err = fmt.Errorf("release SQLite connection: %w", closeErr)
		}
	}()

	if _, err = conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return fmt.Errorf("begin immediate SQLite transaction: %w", err)
	}

	committed := false
	defer func() {
		if committed {
			return
		}
		// Rollback must still be attempted when the caller's context is canceled.
		if _, rollbackErr := conn.ExecContext(context.Background(), "ROLLBACK"); rollbackErr != nil && err == nil {
			err = fmt.Errorf("rollback immediate SQLite transaction: %w", rollbackErr)
		}
	}()

	if err = fn(conn); err != nil {
		return err
	}
	if _, err = conn.ExecContext(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("commit immediate SQLite transaction: %w", err)
	}
	committed = true
	return nil
}
