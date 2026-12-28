package sqlite

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
)

type artifactV4SpoolFile interface {
	io.Reader
	io.Writer
	Sync() error
	Seek(int64, int) (int64, error)
	Close() error
	Name() string
}

type artifactV4SpoolFS interface {
	CreateTemp(dir, pattern string) (artifactV4SpoolFile, error)
	Remove(path string) error
}

type osArtifactV4SpoolFS struct{}

func (osArtifactV4SpoolFS) CreateTemp(dir, pattern string) (artifactV4SpoolFile, error) {
	return os.CreateTemp(dir, pattern)
}

func (osArtifactV4SpoolFS) Remove(path string) error {
	return os.Remove(path)
}

// artifactV4Spool keeps the exact validated input bytes on a private temporary
// file so validation and later transactional replay use the same immutable
// archive snapshot rather than rereading a caller-owned stream.
type artifactV4Spool struct {
	file artifactV4SpoolFile
	path string
	fs   artifactV4SpoolFS
}

func (s *artifactV4Spool) Close() error {
	if s == nil {
		return nil
	}
	var closeErr error
	if s.file != nil {
		closeErr = s.file.Close()
		s.file = nil
	}
	var removeErr error
	if s.path != "" {
		removeErr = s.fs.Remove(s.path)
		if errors.Is(removeErr, os.ErrNotExist) {
			removeErr = nil
		}
	}
	return errors.Join(closeErr, removeErr)
}

// spoolArtifactV4Archive bounds temporary-disk use and returns a rewound,
// synced 0600 spool. The caller must Close it to remove the temporary file.
func spoolArtifactV4Archive(ctx context.Context, source io.Reader, maxBytes int64) (*artifactV4Spool, error) {
	return spoolArtifactV4ArchiveWithFS(ctx, source, maxBytes, osArtifactV4SpoolFS{})
}

// spoolArtifactV4ArchiveWithFS keeps the injectable seam local to this
// lifecycle. Production callers always use the operating-system filesystem.
func spoolArtifactV4ArchiveWithFS(ctx context.Context, source io.Reader, maxBytes int64, fs artifactV4SpoolFS) (spool *artifactV4Spool, retErr error) {
	if ctx == nil {
		return nil, errors.New("artifact V4 spool context is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if source == nil {
		return nil, errors.New("artifact V4 spool reader is required")
	}
	if maxBytes <= 0 || maxBytes == math.MaxInt64 {
		return nil, errors.New("artifact V4 archive limit must be positive and below MaxInt64")
	}
	if fs == nil {
		return nil, errors.New("artifact V4 spool filesystem is required")
	}

	file, err := fs.CreateTemp("", "loom-artifact-v4-import-*.bin")
	if err != nil {
		return nil, fmt.Errorf("create private artifact V4 spool: %w", err)
	}
	createdSpool := &artifactV4Spool{file: file, path: file.Name(), fs: fs}
	failed := true
	defer func() {
		if failed {
			if cleanupErr := createdSpool.Close(); cleanupErr != nil {
				retErr = errors.Join(retErr, fmt.Errorf("cleanup failed artifact V4 spool: %w", cleanupErr))
			}
		}
	}()

	n, err := io.Copy(file, io.LimitReader(contextReader{ctx: ctx, reader: source}, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("write artifact V4 spool: %w", err)
	}
	if n > maxBytes {
		return nil, fmt.Errorf("artifact V4 archive exceeds %d-byte limit", maxBytes)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := file.Sync(); err != nil {
		return nil, fmt.Errorf("sync artifact V4 spool: %w", err)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("rewind artifact V4 spool: %w", err)
	}
	failed = false
	return createdSpool, nil
}
