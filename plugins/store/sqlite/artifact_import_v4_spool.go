package sqlite

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
)

// artifactV4Spool keeps the exact validated input bytes on a private temporary
// file so validation and later transactional replay use the same immutable
// archive snapshot rather than rereading a caller-owned stream.
type artifactV4Spool struct {
	file *os.File
	path string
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
	removeErr := os.Remove(s.path)
	if errors.Is(removeErr, os.ErrNotExist) {
		removeErr = nil
	}
	if closeErr != nil {
		return closeErr
	}
	return removeErr
}

// spoolArtifactV4Archive bounds temporary-disk use and returns a rewound,
// synced 0600 spool. The caller must Close it to remove the temporary file.
func spoolArtifactV4Archive(ctx context.Context, source io.Reader, maxBytes int64) (*artifactV4Spool, error) {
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

	file, err := os.CreateTemp("", "loom-artifact-v4-import-*.bin")
	if err != nil {
		return nil, fmt.Errorf("create private artifact V4 spool: %w", err)
	}
	spool := &artifactV4Spool{file: file, path: file.Name()}
	failed := true
	defer func() {
		if failed {
			_ = spool.Close()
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
	return spool, nil
}

const artifactV4MaxArchiveBytes int64 = 512 << 20 // 512 MiB total archive, including framing.
