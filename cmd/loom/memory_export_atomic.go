package main

import (
	"fmt"
	"os"
	"path/filepath"
)

// writeFileAtomicallyNoReplace writes to a private temporary file beside path,
// syncs and closes it, then publishes it with an atomic hard link. os.Link fails
// when path already exists, so concurrent exporters cannot overwrite each other.
// Chmod(0600) provides owner-only permissions on POSIX filesystems; on Windows,
// Go's chmod does not set a restrictive DACL, so access follows the parent
// directory's inherited ACL. The temporary file is removed on normal return;
// abrupt process termination may leave a hidden temporary file, but never
// exposes partial data at the final path.
func writeFileAtomicallyNoReplace(path string, write func(*os.File) error) error {
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	temp, err := os.CreateTemp(dir, "."+base+".tmp-*")
	if err != nil {
		return fmt.Errorf("create temporary export: %w", err)
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)

	if err := temp.Chmod(0o600); err != nil {
		temp.Close()
		return fmt.Errorf("set temporary export permissions: %w", err)
	}
	if err := write(temp); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return fmt.Errorf("sync temporary export: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close temporary export: %w", err)
	}
	if err := os.Link(tempPath, path); err != nil {
		return fmt.Errorf("publish export without replacing existing path: %w", err)
	}
	return nil
}
