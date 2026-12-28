package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestWriteFileAtomicallyNoReplacePublishesCompleteFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "memory.jsonl")
	want := "complete archive\n"

	if err := writeFileAtomicallyNoReplace(target, func(out *os.File) error {
		_, err := out.WriteString(want)
		return err
	}); err != nil {
		t.Fatalf("publish archive: %v", err)
	}

	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read published archive: %v", err)
	}
	if string(got) != want {
		t.Fatalf("published archive is incomplete: got %q want %q", got, want)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatalf("stat published archive: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("published archive permissions = %04o, want 0600", info.Mode().Perm())
	}
}

func TestWriteFileAtomicallyNoReplaceNeverOverwritesExistingPath(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "existing.jsonl")
	if err := os.WriteFile(target, []byte("original"), 0o600); err != nil {
		t.Fatalf("create existing target: %v", err)
	}

	err := writeFileAtomicallyNoReplace(target, func(out *os.File) error {
		_, err := out.WriteString("replacement")
		return err
	})
	if err == nil {
		t.Fatal("expected existing destination to reject publication")
	}
	got, readErr := os.ReadFile(target)
	if readErr != nil {
		t.Fatalf("read original target: %v", readErr)
	}
	if string(got) != "original" {
		t.Fatalf("existing target was overwritten: %q", got)
	}
}

func TestWriteFileAtomicallyNoReplaceCleansFailedTemporaryOutput(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "failed.jsonl")
	writeErr := errors.New("injected writer failure")

	err := writeFileAtomicallyNoReplace(target, func(out *os.File) error {
		if _, err := out.WriteString("partial"); err != nil {
			return err
		}
		return writeErr
	})
	if !errors.Is(err, writeErr) {
		t.Fatalf("expected injected writer error, got %v", err)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed export published a target: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read export directory: %v", err)
	}
	if len(entries) != 0 {
		var names []string
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		t.Fatalf("failed export left temporary files: %s", strings.Join(names, ", "))
	}
}

func TestWriteFileAtomicallyNoReplaceConcurrentPublishHasSingleWinner(t *testing.T) {
	target := filepath.Join(t.TempDir(), "concurrent.jsonl")
	start := make(chan struct{})
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for _, payload := range []string{"archive-a", "archive-b"} {
		payload := payload
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results <- writeFileAtomicallyNoReplace(target, func(out *os.File) error {
				_, err := out.WriteString(payload)
				return err
			})
		}()
	}
	close(start)
	wg.Wait()
	close(results)

	winners := 0
	for err := range results {
		if err == nil {
			winners++
		}
	}
	if winners != 1 {
		t.Fatalf("expected exactly one atomic publisher, got %d", winners)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read published archive: %v", err)
	}
	if string(got) != "archive-a" && string(got) != "archive-b" {
		t.Fatalf("published file is partial or unexpected: %q", got)
	}
}
