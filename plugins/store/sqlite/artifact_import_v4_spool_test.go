package sqlite

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestSpoolArtifactV4ArchiveCreatesPrivateRewoundSnapshot(t *testing.T) {
	input := []byte("LOOMAR4\narchive-payload")
	spool, err := spoolArtifactV4Archive(context.Background(), bytes.NewReader(input), int64(len(input)))
	if err != nil {
		t.Fatal(err)
	}
	path := spool.path
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("spool permissions = %o, want 600", info.Mode().Perm())
	}
	got := make([]byte, len(input))
	if _, err := spool.file.Read(got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, input) {
		t.Fatalf("spooled bytes = %q, want %q", got, input)
	}
	if err := spool.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("spool file still exists after close: %v", err)
	}
}

func TestSpoolArtifactV4ArchiveRejectsOversizedInput(t *testing.T) {
	_, err := spoolArtifactV4Archive(context.Background(), bytes.NewReader([]byte("12345")), 4)
	if err == nil {
		t.Fatal("expected archive size limit error")
	}
}

func TestSpoolArtifactV4ArchiveRejectsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := spoolArtifactV4Archive(ctx, bytes.NewReader([]byte("archive")), 100); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

type artifactV4ErrorReader struct {
	err error
}

func (r artifactV4ErrorReader) Read([]byte) (int, error) {
	return 0, r.err
}

func TestSpoolArtifactV4ArchiveRemovesPartialFileOnSourceReadFailure(t *testing.T) {
	tempDir := t.TempDir()
	t.Setenv("TMPDIR", tempDir)
	if os.TempDir() != tempDir {
		t.Skipf("platform temp directory does not honor TMPDIR: %q", os.TempDir())
	}

	readErr := errors.New("injected source read failure")
	source := io.MultiReader(bytes.NewReader([]byte("partial archive")), artifactV4ErrorReader{err: readErr})
	if _, err := spoolArtifactV4Archive(context.Background(), source, 1024); !errors.Is(err, readErr) {
		t.Fatalf("spool error = %v, want source read failure", err)
	}

	entries, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("failed spool left temporary files behind: %v", entries)
	}
}

type failingArtifactV4SpoolFile struct {
	*os.File
	writeErr error
	syncErr  error
	seekErr  error
	closeErr error
}

func (f *failingArtifactV4SpoolFile) Write(p []byte) (int, error) {
	if f.writeErr != nil {
		if len(p) == 0 {
			return 0, f.writeErr
		}
		n, _ := f.File.Write(p[:1])
		return n, f.writeErr
	}
	return f.File.Write(p)
}

func (f *failingArtifactV4SpoolFile) Sync() error {
	if f.syncErr != nil {
		return f.syncErr
	}
	return f.File.Sync()
}

func (f *failingArtifactV4SpoolFile) Seek(offset int64, whence int) (int64, error) {
	if f.seekErr != nil {
		return 0, f.seekErr
	}
	return f.File.Seek(offset, whence)
}

func (f *failingArtifactV4SpoolFile) Close() error {
	err := f.File.Close()
	return errors.Join(err, f.closeErr)
}

type failingArtifactV4SpoolFS struct {
	dir       string
	createErr error
	removeErr error
	file      *failingArtifactV4SpoolFile
	path      string
}

func (fs *failingArtifactV4SpoolFS) CreateTemp(_ string, pattern string) (artifactV4SpoolFile, error) {
	if fs.createErr != nil {
		return nil, fs.createErr
	}
	file, err := os.CreateTemp(fs.dir, pattern)
	if err != nil {
		return nil, err
	}
	fs.path = file.Name()
	fs.file = &failingArtifactV4SpoolFile{File: file}
	return fs.file, nil
}

func (fs *failingArtifactV4SpoolFS) Remove(path string) error {
	if fs.removeErr != nil {
		return fs.removeErr
	}
	return os.Remove(path)
}

func TestSpoolArtifactV4ArchiveCleansUpFilesystemFailures(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(*failingArtifactV4SpoolFile, *failingArtifactV4SpoolFS, error)
	}{
		{name: "write", set: func(f *failingArtifactV4SpoolFile, _ *failingArtifactV4SpoolFS, err error) { f.writeErr = err }},
		{name: "sync", set: func(f *failingArtifactV4SpoolFile, _ *failingArtifactV4SpoolFS, err error) { f.syncErr = err }},
		{name: "seek", set: func(f *failingArtifactV4SpoolFile, _ *failingArtifactV4SpoolFS, err error) { f.seekErr = err }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := &failingArtifactV4SpoolFS{dir: t.TempDir()}
			injected := errors.New("injected " + tc.name + " failure")
			// Install the failure after creation through a source reader callback.
			source := artifactV4ConfigureSpoolReader{fs: fs, configure: func(file *failingArtifactV4SpoolFile) {
				tc.set(file, fs, injected)
			}, reader: bytes.NewReader([]byte("archive payload"))}
			_, err := spoolArtifactV4ArchiveWithFS(context.Background(), source, 1024, fs)
			if !errors.Is(err, injected) {
				t.Fatalf("error = %v, want injected failure", err)
			}
			if _, statErr := os.Stat(fs.path); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("failed spool was not removed: %v", statErr)
			}
		})
	}
}

type artifactV4ConfigureSpoolReader struct {
	fs         *failingArtifactV4SpoolFS
	configure  func(*failingArtifactV4SpoolFile)
	reader     io.Reader
	configured bool
}

func (r artifactV4ConfigureSpoolReader) Read(p []byte) (int, error) {
	if !r.configured && r.fs.file != nil {
		r.configure(r.fs.file)
		r.configured = true
	}
	return r.reader.Read(p)
}

func TestSpoolArtifactV4ArchiveReportsCleanupFailures(t *testing.T) {
	t.Run("close and remove", func(t *testing.T) {
		fs := &failingArtifactV4SpoolFS{dir: t.TempDir()}
		closeErr := errors.New("injected close failure")
		removeErr := errors.New("injected remove failure")
		source := artifactV4ConfigureSpoolReader{fs: fs, reader: bytes.NewReader([]byte("archive")), configure: func(file *failingArtifactV4SpoolFile) {
			file.writeErr = errors.New("stop before cleanup")
			file.closeErr = closeErr
			fs.removeErr = removeErr
		}}
		_, err := spoolArtifactV4ArchiveWithFS(context.Background(), source, 1024, fs)
		if !errors.Is(err, closeErr) || !errors.Is(err, removeErr) {
			t.Fatalf("error = %v, want close and remove errors", err)
		}
		if _, statErr := os.Stat(fs.path); statErr != nil {
			t.Fatalf("expected injected remove failure to leave file for cleanup, stat error = %v", statErr)
		}
		if err := os.Remove(fs.path); err != nil {
			t.Fatalf("remove test residue: %v", err)
		}
	})

	t.Run("remove after successful spool close", func(t *testing.T) {
		fs := &failingArtifactV4SpoolFS{dir: t.TempDir()}
		spool, err := spoolArtifactV4SpoolForTest(fs)
		if err != nil {
			t.Fatal(err)
		}
		removeErr := errors.New("injected remove failure")
		fs.removeErr = removeErr
		if err := spool.Close(); !errors.Is(err, removeErr) {
			t.Fatalf("close error = %v, want remove error", err)
		}
		if _, statErr := os.Stat(fs.path); statErr != nil {
			t.Fatalf("expected file to remain after injected remove failure, stat error = %v", statErr)
		}
		if err := os.Remove(fs.path); err != nil {
			t.Fatalf("remove test residue: %v", err)
		}
	})
}

func spoolArtifactV4SpoolForTest(fs *failingArtifactV4SpoolFS) (*artifactV4Spool, error) {
	return spoolArtifactV4ArchiveWithFS(context.Background(), bytes.NewReader([]byte("archive")), 1024, fs)
}

func TestFailingArtifactV4SpoolFSUsesPrivateDirectory(t *testing.T) {
	dir := t.TempDir()
	fs := &failingArtifactV4SpoolFS{dir: dir}
	spool, err := spoolArtifactV4SpoolForTest(fs)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(spool.path) != dir {
		t.Fatalf("spool path = %q, want directory %q", spool.path, dir)
	}
	if err := spool.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestSpoolArtifactV4ArchiveReportsCreateFailure(t *testing.T) {
	createErr := errors.New("injected create failure")
	fs := &failingArtifactV4SpoolFS{dir: t.TempDir(), createErr: createErr}
	if _, err := spoolArtifactV4ArchiveWithFS(context.Background(), bytes.NewReader([]byte("archive")), 1024, fs); !errors.Is(err, createErr) {
		t.Fatalf("error = %v, want create failure", err)
	}
}

func TestArtifactV4SpoolCloseReportsCloseFailureAndStillRemovesFile(t *testing.T) {
	fs := &failingArtifactV4SpoolFS{dir: t.TempDir()}
	spool, err := spoolArtifactV4SpoolForTest(fs)
	if err != nil {
		t.Fatal(err)
	}
	closeErr := errors.New("injected close failure")
	fs.file.closeErr = closeErr
	if err := spool.Close(); !errors.Is(err, closeErr) {
		t.Fatalf("close error = %v, want close failure", err)
	}
	if _, err := os.Stat(fs.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("spool file remains after close failure and successful removal: %v", err)
	}
}
