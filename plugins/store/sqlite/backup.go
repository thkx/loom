package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"

	moderncsqlite "modernc.org/sqlite"
)

const sqliteBackupPageBatch int32 = 128

type onlineBackupConn interface {
	NewBackup(dstURI string) (*moderncsqlite.Backup, error)
}

// BackupTo writes a consistent online SQLite snapshot to destinationPath.
// The destination must not already exist. A same-directory temporary database
// is validated and synced before an atomic no-replace link publishes it.
func (s *Store) BackupTo(ctx context.Context, destinationPath string) (retErr error) {
	if s == nil || s.DB == nil {
		return fmt.Errorf("SQLite store is not initialized")
	}
	if ctx == nil {
		return fmt.Errorf("backup context is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if destinationPath == "" {
		return fmt.Errorf("backup destination path is required")
	}
	absPath, err := filepath.Abs(destinationPath)
	if err != nil {
		return fmt.Errorf("resolve backup destination: %w", err)
	}
	if filepath.Clean(absPath) == filepath.Clean(string(filepath.Separator)) {
		return fmt.Errorf("backup destination must be a file")
	}
	parent := filepath.Dir(absPath)
	info, err := os.Stat(parent)
	if err != nil {
		return fmt.Errorf("inspect backup directory: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("backup parent is not a directory")
	}

	tmp, err := os.CreateTemp(parent, ".loom-sqlite-backup-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary SQLite backup: %w", err)
	}
	tmpPath := tmp.Name()
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close temporary SQLite backup: %w", err)
	}
	defer func() {
		// After publication tmpPath is only an extra hard link to the backup.
		// Removing it is safe; the destination remains intact.
		_ = os.Remove(tmpPath)
		_ = os.Remove(tmpPath + "-wal")
		_ = os.Remove(tmpPath + "-shm")
		_ = os.Remove(tmpPath + "-journal")
	}()

	if err := s.copyOnlineSnapshot(ctx, tmpPath); err != nil {
		return err
	}
	if err := syncFile(tmpPath); err != nil {
		return fmt.Errorf("sync SQLite backup: %w", err)
	}
	if err := validateSQLiteBackup(ctx, tmpPath); err != nil {
		return fmt.Errorf("validate SQLite backup: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	// Link is an atomic no-replace publication on the same filesystem. Fail
	// closed on filesystems that do not support hard links; never copy over an
	// existing backup or expose a partially-written destination.
	if err := os.Link(tmpPath, absPath); err != nil {
		return fmt.Errorf("publish SQLite backup without replacement: %w", err)
	}
	if err := os.Remove(tmpPath); err != nil {
		return fmt.Errorf("SQLite backup was published at %q, but temporary-link cleanup failed: %w", absPath, err)
	}
	if runtime.GOOS != "windows" {
		dir, err := os.Open(parent)
		if err != nil {
			return fmt.Errorf("SQLite backup was published at %q, but opening its directory for sync failed: %w", absPath, err)
		}
		syncErr := dir.Sync()
		closeErr := dir.Close()
		if syncErr != nil {
			return fmt.Errorf("SQLite backup was published at %q, but directory sync failed: %w", absPath, syncErr)
		}
		if closeErr != nil {
			return fmt.Errorf("SQLite backup was published at %q, but closing its directory failed: %w", absPath, closeErr)
		}
	}
	return nil
}

func (s *Store) copyOnlineSnapshot(ctx context.Context, destinationPath string) error {
	conn, err := s.DB.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire SQLite connection for backup: %w", err)
	}
	defer conn.Close()

	err = conn.Raw(func(raw any) error {
		source, ok := raw.(onlineBackupConn)
		if !ok {
			return fmt.Errorf("SQLite driver connection does not expose online backup API")
		}
		backup, err := source.NewBackup(sqliteFileURI(destinationPath))
		if err != nil {
			return fmt.Errorf("start SQLite online backup: %w", err)
		}
		finished := false
		defer func() {
			if !finished {
				_ = backup.Finish()
			}
		}()
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			more, err := backup.Step(sqliteBackupPageBatch)
			if err != nil {
				return fmt.Errorf("copy SQLite backup pages: %w", err)
			}
			if !more {
				break
			}
		}
		if err := backup.Finish(); err != nil {
			finished = true
			return fmt.Errorf("finish SQLite online backup: %w", err)
		}
		finished = true
		return nil
	})
	if err != nil {
		return fmt.Errorf("SQLite online backup: %w", err)
	}
	return nil
}

func sqliteFileURI(path string) string {
	// EscapedPath preserves separators while escaping URI-significant bytes
	// (spaces, '#', '?'). The file: form also works for Windows drive paths.
	return "file:" + (&url.URL{Path: filepath.ToSlash(path)}).EscapedPath()
}

func syncFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	syncErr := f.Sync()
	closeErr := f.Close()
	return errors.Join(syncErr, closeErr)
}

func validateSQLiteBackup(ctx context.Context, path string) error {
	dsn := sqliteFileURI(path) + "?mode=ro"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	var integrity string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil {
		return fmt.Errorf("run integrity_check: %w", err)
	}
	if integrity != "ok" {
		return fmt.Errorf("SQLite integrity_check reported %q", integrity)
	}
	rows, err := db.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return fmt.Errorf("run foreign_key_check: %w", err)
	}
	defer rows.Close()
	if rows.Next() {
		var table string
		var rowID sql.NullInt64
		var parent string
		var fkID int
		if err := rows.Scan(&table, &rowID, &parent, &fkID); err != nil {
			return fmt.Errorf("read foreign_key_check result: %w", err)
		}
		return fmt.Errorf("SQLite foreign key violation in table %q (row %v, parent %q, fk %d)", table, rowID, parent, fkID)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate foreign_key_check results: %w", err)
	}
	return nil
}
