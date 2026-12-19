package workspacesnapshot

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestVerifyMaterializedAcceptsExactSnapshot(t *testing.T) {
	root := initRepo(t)
	snapshot, err := Inspect(context.Background(), root, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(filepath.Dir(root), "verified-child")
	if err := Materialize(context.Background(), snapshot, destination, Limits{}); err != nil {
		t.Fatal(err)
	}
	if err := VerifyMaterialized(snapshot, destination); err != nil {
		t.Fatalf("VerifyMaterialized() error = %v", err)
	}
}

func TestVerifyMaterializedRejectsContentDrift(t *testing.T) {
	root := initRepo(t)
	snapshot, err := Inspect(context.Background(), root, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(filepath.Dir(root), "drifted-child")
	if err := Materialize(context.Background(), snapshot, destination, Limits{}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(destination, "tracked.txt"), []byte("tampered!"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := VerifyMaterialized(snapshot, destination); err == nil || !strings.Contains(err.Error(), "content does not match") {
		t.Fatalf("VerifyMaterialized() error = %v, want content drift rejection", err)
	}
}

func TestVerifyMaterializedRejectsExtraAndMissingFiles(t *testing.T) {
	for _, test := range []struct {
		name string
		edit func(string) error
		want string
	}{
		{
			name: "extra",
			edit: func(root string) error {
				return os.WriteFile(filepath.Join(root, "extra.txt"), []byte("extra"), 0600)
			},
			want: "unexpected file",
		},
		{
			name: "missing",
			edit: func(root string) error {
				return os.Remove(filepath.Join(root, "tracked.txt"))
			},
			want: "requires 1",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := initRepo(t)
			snapshot, err := Inspect(context.Background(), root, Limits{})
			if err != nil {
				t.Fatal(err)
			}
			destination := filepath.Join(filepath.Dir(root), "child-"+test.name)
			if err := Materialize(context.Background(), snapshot, destination, Limits{}); err != nil {
				t.Fatal(err)
			}
			if err := test.edit(destination); err != nil {
				t.Fatal(err)
			}
			if err := VerifyMaterialized(snapshot, destination); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("VerifyMaterialized() error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestVerifyMaterializedRejectsSymlinksAndUnexpectedDirectories(t *testing.T) {
	root := initRepo(t)
	snapshot, err := Inspect(context.Background(), root, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(filepath.Dir(root), "child-with-link")
	if err := Materialize(context.Background(), snapshot, destination, Limits{}); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("tracked.txt", filepath.Join(destination, "link")); err != nil {
		t.Fatal(err)
	}
	if err := VerifyMaterialized(snapshot, destination); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("VerifyMaterialized() error = %v, want symlink rejection", err)
	}
	if err := os.Remove(filepath.Join(destination, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(destination, "empty"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := VerifyMaterialized(snapshot, destination); err == nil || !strings.Contains(err.Error(), "unexpected directory") {
		t.Fatalf("VerifyMaterialized() error = %v, want unexpected directory rejection", err)
	}
}

func TestVerifyMaterializedDoesNotNeedSourceRepository(t *testing.T) {
	root := initRepo(t)
	snapshot, err := Inspect(context.Background(), root, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(filepath.Dir(root), "child-without-source")
	if err := Materialize(context.Background(), snapshot, destination, Limits{}); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	if err := VerifyMaterialized(snapshot, destination); err != nil {
		t.Fatalf("VerifyMaterialized() unexpectedly required source repo: %v", err)
	}
}

func TestVerifyMaterializedExecutableMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not expose Git executable bits through os.FileMode")
	}
	root := initRepo(t)
	path := filepath.Join(root, "run.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "add", "run.sh")
	runGit(t, root, "commit", "-m", "add executable")
	snapshot, err := Inspect(context.Background(), root, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(filepath.Dir(root), "child-executable")
	if err := Materialize(context.Background(), snapshot, destination, Limits{}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(destination, "run.sh"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := VerifyMaterialized(snapshot, destination); err == nil || !strings.Contains(err.Error(), "executable mode") {
		t.Fatalf("VerifyMaterialized() error = %v, want executable-mode rejection", err)
	}
}
