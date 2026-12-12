package trace

import (
	"errors"
	"fmt"
	"os"
	"sync"
)

var ErrRotatingFileClosed = errors.New("trace rotating file is closed")
var ErrTraceRecordTooLarge = errors.New("trace record exceeds maximum file size")

// RotatingFile is a bounded append-only JSONL destination. It keeps the active
// file plus maxFiles numbered backups (path.1 is the newest backup).
type RotatingFile struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	maxFiles int
	file     *os.File
	size     int64
	closed   bool
}

func NewRotatingFile(path string, maxBytes int64, maxFiles int) (*RotatingFile, error) {
	if path == "" {
		return nil, errors.New("trace file path is empty")
	}
	if maxBytes <= 0 {
		return nil, fmt.Errorf("trace maximum file size must be positive: %d", maxBytes)
	}
	if maxFiles < 1 {
		return nil, fmt.Errorf("trace backup count must be at least one: %d", maxFiles)
	}
	f, err := openPrivateAppendFile(path)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("stat trace file: %w", err)
	}
	return &RotatingFile{path: path, maxBytes: maxBytes, maxFiles: maxFiles, file: f, size: info.Size()}, nil
}

func openPrivateAppendFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("restrict trace file permissions: %w", err)
	}
	return f, nil
}

func (w *RotatingFile) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, ErrRotatingFileClosed
	}
	if int64(len(p)) > w.maxBytes {
		return 0, ErrTraceRecordTooLarge
	}
	if w.size > 0 && w.size+int64(len(p)) > w.maxBytes {
		if err := w.rotateLocked(); err != nil {
			return 0, err
		}
	}
	n, err := w.file.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *RotatingFile) rotateLocked() error {
	if err := w.file.Close(); err != nil {
		return fmt.Errorf("close trace file before rotation: %w", err)
	}
	w.file = nil

	for i := w.maxFiles - 1; i >= 1; i-- {
		oldPath := fmt.Sprintf("%s.%d", w.path, i)
		newPath := fmt.Sprintf("%s.%d", w.path, i+1)
		if err := os.Remove(newPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return w.reopenAfterRotationError(fmt.Errorf("remove old trace backup: %w", err))
		}
		if err := os.Chmod(oldPath, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
			return w.reopenAfterRotationError(fmt.Errorf("restrict trace backup permissions: %w", err))
		}
		if err := os.Rename(oldPath, newPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return w.reopenAfterRotationError(fmt.Errorf("rotate trace backup: %w", err))
		}
	}
	backup := w.path + ".1"
	if err := os.Remove(backup); err != nil && !errors.Is(err, os.ErrNotExist) {
		return w.reopenAfterRotationError(fmt.Errorf("remove newest trace backup: %w", err))
	}
	if err := os.Rename(w.path, backup); err != nil {
		return w.reopenAfterRotationError(fmt.Errorf("rotate active trace file: %w", err))
	}
	f, err := openPrivateAppendFile(w.path)
	if err != nil {
		return w.reopenAfterRotationError(fmt.Errorf("create trace file after rotation: %w", err))
	}
	w.file = f
	w.size = 0
	return nil
}

func (w *RotatingFile) reopenAfterRotationError(cause error) error {
	f, err := openPrivateAppendFile(w.path)
	if err != nil {
		w.closed = true
		return fmt.Errorf("%v; reopen trace file: %w", cause, err)
	}
	info, statErr := f.Stat()
	if statErr != nil {
		_ = f.Close()
		w.closed = true
		return fmt.Errorf("%v; stat reopened trace file: %w", cause, statErr)
	}
	w.file = f
	w.size = info.Size()
	return cause
}

func (w *RotatingFile) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	w.closed = true
	if w.file == nil {
		return nil
	}
	return w.file.Close()
}
