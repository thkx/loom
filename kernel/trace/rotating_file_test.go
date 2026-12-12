package trace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRotatingFileKeepsBoundedBackups(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.jsonl")
	w, err := NewRotatingFile(path, 8, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	for _, record := range []string{"one\n", "two\n", "tri\n", "for\n", "fiv\n"} {
		if _, err := w.Write([]byte(record)); err != nil {
			t.Fatalf("write %q: %v", record, err)
		}
	}

	for _, candidate := range []string{path, path + ".1", path + ".2"} {
		info, err := os.Stat(candidate)
		if err != nil {
			t.Fatalf("stat %s: %v", candidate, err)
		}
		if info.Size() > 8 {
			t.Errorf("%s size = %d, exceeds 8-byte limit", candidate, info.Size())
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Errorf("%s permissions = %04o, want 0600", candidate, got)
		}
	}
	for candidate, want := range map[string]string{
		path:        "fiv\n",
		path + ".1": "tri\nfor\n",
		path + ".2": "one\ntwo\n",
	} {
		got, err := os.ReadFile(candidate)
		if err != nil {
			t.Fatalf("read %s: %v", candidate, err)
		}
		if string(got) != want {
			t.Errorf("%s content = %q, want %q", candidate, got, want)
		}
	}
}

func TestRotatingFileRotatesOversizedExistingFileBeforeAppend(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.jsonl")
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 12)), 0o644); err != nil {
		t.Fatal(err)
	}
	w, err := NewRotatingFile(path, 8, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err := w.Write([]byte("new\n")); err != nil {
		t.Fatal(err)
	}
	active, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	backup, err := os.ReadFile(path + ".1")
	if err != nil {
		t.Fatal(err)
	}
	if string(active) != "new\n" || len(backup) != 12 {
		t.Fatalf("unexpected active/backup contents: active=%q backup=%q", active, backup)
	}
}

func TestRotatingFileRejectsOversizedRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.jsonl")
	w, err := NewRotatingFile(path, 4, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err := w.Write([]byte("12345")); !errors.Is(err, ErrTraceRecordTooLarge) {
		t.Fatalf("Write error = %v, want ErrTraceRecordTooLarge", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != 0 {
		t.Fatalf("oversized record changed file size to %d", info.Size())
	}
}

func TestRotatingFileRejectsWritesAfterClose(t *testing.T) {
	w, err := NewRotatingFile(filepath.Join(t.TempDir(), "trace.jsonl"), 8, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("x")); !errors.Is(err, ErrRotatingFileClosed) {
		t.Fatalf("Write error = %v, want ErrRotatingFileClosed", err)
	}
}

func TestRotatingFileRestrictsExistingBackupPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.jsonl")
	if err := os.WriteFile(path, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".1", []byte("older\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w, err := NewRotatingFile(path, 4, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err := w.Write([]byte("new\n")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path + ".2")
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("rotated backup permissions = %04o, want 0600", got)
	}
}
