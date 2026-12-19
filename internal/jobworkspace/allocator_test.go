package jobworkspace

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/thkx/loom/internal/workspacesnapshot"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func newAllocatorFixture(t *testing.T) (*Allocator, *sqlite.Store, string, string) {
	t.Helper()
	parent := t.TempDir()
	source := filepath.Join(parent, "source")
	if err := os.Mkdir(source, 0700); err != nil {
		t.Fatal(err)
	}
	runGit(t, source, "init")
	runGit(t, source, "config", "user.email", "loom-test@example.invalid")
	runGit(t, source, "config", "user.name", "Loom Test")
	if err := os.WriteFile(filepath.Join(source, "README.md"), []byte("parent baseline\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit(t, source, "add", "README.md")
	runGit(t, source, "commit", "-m", "baseline")

	store, err := sqlite.Open(filepath.Join(parent, "loom.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.JobStart("child-job", "child objective", "workspace", source); err != nil {
		t.Fatal(err)
	}
	allocator := &Allocator{Store: store, Root: filepath.Join(parent, "children")}
	return allocator, store, source, parent
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
}

func TestAllocatePersistsIntentAndPublishesReadyWorkspace(t *testing.T) {
	allocator, store, source, _ := newAllocatorFixture(t)
	path, err := allocator.Allocate(context.Background(), "child-job", source)
	if err != nil {
		t.Fatal(err)
	}
	record, err := store.JobWorkspaceSnapshot("child-job")
	if err != nil {
		t.Fatal(err)
	}
	if record.AllocationState != "ready" {
		t.Fatalf("allocation state = %q, want ready", record.AllocationState)
	}
	if record.ExecutionPath != path {
		t.Fatalf("execution path = %q, want %q", record.ExecutionPath, path)
	}
	if err := workspacesnapshot.VerifyMaterialized(snapshotFromRecord(record), path); err != nil {
		t.Fatalf("verify allocated workspace: %v", err)
	}
}

func TestAllocateReadyWorkspacePreservesChildChanges(t *testing.T) {
	allocator, store, source, _ := newAllocatorFixture(t)
	path, err := allocator.Allocate(context.Background(), "child-job", source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "child.txt"), []byte("child work"), 0600); err != nil {
		t.Fatal(err)
	}
	recovered, err := allocator.Allocate(context.Background(), "child-job", source)
	if err != nil {
		t.Fatal(err)
	}
	if recovered != path {
		t.Fatalf("recovered path = %q, want %q", recovered, path)
	}
	if _, err := os.Stat(filepath.Join(path, "child.txt")); err != nil {
		t.Fatalf("Child work was lost during ready recovery: %v", err)
	}
	record, err := store.JobWorkspaceSnapshot("child-job")
	if err != nil || record.AllocationState != "ready" {
		t.Fatalf("snapshot state = %q, err=%v", record.AllocationState, err)
	}
}

func TestAllocateRejectsDifferentSourceRootForExistingAssignment(t *testing.T) {
	allocator, _, source, parent := newAllocatorFixture(t)
	if _, err := allocator.Allocate(context.Background(), "child-job", source); err != nil {
		t.Fatal(err)
	}

	other := filepath.Join(parent, "other-source")
	if err := os.Mkdir(other, 0700); err != nil {
		t.Fatal(err)
	}
	runGit(t, other, "init")
	runGit(t, other, "config", "user.email", "loom-test@example.invalid")
	runGit(t, other, "config", "user.name", "Loom Test")
	if err := os.WriteFile(filepath.Join(other, "README.md"), []byte("different source\\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit(t, other, "add", "README.md")
	runGit(t, other, "commit", "-m", "different baseline")

	if _, err := allocator.Allocate(context.Background(), "child-job", other); err == nil || !strings.Contains(err.Error(), "source root does not match") {
		t.Fatalf("Allocate() error = %v, want persisted source-root mismatch", err)
	}
}

func TestAllocateFailsClosedWhenReadyWorkspaceIsMissing(t *testing.T) {
	allocator, _, source, _ := newAllocatorFixture(t)
	path, err := allocator.Allocate(context.Background(), "child-job", source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if _, err := allocator.Allocate(context.Background(), "child-job", source); err == nil || !strings.Contains(err.Error(), "ready Child workspace is unavailable") {
		t.Fatalf("Allocate() error = %v, want missing ready workspace rejection", err)
	}
}

func TestAllocateRejectsReadyWorkspaceWithRelaxedPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory permission bits are not portable on Windows")
	}
	allocator, _, source, _ := newAllocatorFixture(t)
	path, err := allocator.Allocate(context.Background(), "child-job", source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := allocator.Allocate(context.Background(), "child-job", source); err == nil || !strings.Contains(err.Error(), "permissions must exclude group and other access") {
		t.Fatalf("Allocate() error = %v, want relaxed permission rejection", err)
	}
}

func TestAllocateRecoversPendingAfterAtomicRenameBeforeReady(t *testing.T) {
	allocator, store, source, _ := newAllocatorFixture(t)
	snapshot, err := workspacesnapshot.Inspect(context.Background(), source, workspacesnapshot.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	base, err := ensurePrivateRoot(allocator.Root)
	if err != nil {
		t.Fatal(err)
	}
	jobDir := filepath.Join(base, jobDirectoryName("child-job"))
	final := filepath.Join(jobDir, "workspace")
	if err := os.Mkdir(jobDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := store.AssignJobWorkspaceSnapshot(snapshotRecord("child-job", final, snapshot)); err != nil {
		t.Fatal(err)
	}
	if err := workspacesnapshot.Materialize(context.Background(), snapshot, final, allocator.Limits); err != nil {
		t.Fatal(err)
	}

	recovered, err := allocator.Allocate(context.Background(), "child-job", source)
	if err != nil {
		t.Fatal(err)
	}
	if recovered != final {
		t.Fatalf("recovered path = %q, want %q", recovered, final)
	}
	record, err := store.JobWorkspaceSnapshot("child-job")
	if err != nil || record.AllocationState != "ready" {
		t.Fatalf("snapshot state = %q, err=%v; want ready", record.AllocationState, err)
	}
}

func TestAllocateRebuildsInterruptedStagingDirectory(t *testing.T) {
	allocator, store, source, _ := newAllocatorFixture(t)
	snapshot, err := workspacesnapshot.Inspect(context.Background(), source, workspacesnapshot.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	base, err := ensurePrivateRoot(allocator.Root)
	if err != nil {
		t.Fatal(err)
	}
	jobDir := filepath.Join(base, jobDirectoryName("child-job"))
	if err := os.Mkdir(jobDir, 0700); err != nil {
		t.Fatal(err)
	}
	final := filepath.Join(jobDir, "workspace")
	staging := filepath.Join(jobDir, "workspace.staging")
	if err := store.AssignJobWorkspaceSnapshot(snapshotRecord("child-job", final, snapshot)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(staging, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staging, "partial"), []byte("incomplete"), 0600); err != nil {
		t.Fatal(err)
	}

	path, err := allocator.Allocate(context.Background(), "child-job", source)
	if err != nil {
		t.Fatal(err)
	}
	if path != final {
		t.Fatalf("allocated path = %q, want %q", path, final)
	}
	if _, err := os.Stat(filepath.Join(path, "README.md")); err != nil {
		t.Fatalf("rebuilt snapshot missing README: %v", err)
	}
	if _, err := os.Stat(filepath.Join(path, "partial")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial staging file unexpectedly published: err=%v", err)
	}
}

func TestAllocateRejectsDirtySourceBeforePersistingIntent(t *testing.T) {
	allocator, store, source, _ := newAllocatorFixture(t)
	if err := os.WriteFile(filepath.Join(source, "untracked.txt"), []byte("dirty"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := allocator.Allocate(context.Background(), "child-job", source); err == nil {
		t.Fatal("Allocate() unexpectedly accepted a dirty source workspace")
	}
	if _, err := store.JobWorkspaceSnapshot("child-job"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("dirty source allocation record error = %v, want sql.ErrNoRows", err)
	}
}

func TestAllocateRejectsSymlinkAtAllocationRoot(t *testing.T) {
	allocator, _, source, parent := newAllocatorFixture(t)
	target := filepath.Join(parent, "target")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(parent, "children-link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	allocator.Root = link
	if _, err := allocator.Allocate(context.Background(), "child-job", source); err == nil {
		t.Fatal("Allocate() unexpectedly accepted a symlink allocation root")
	}
}

func TestAllocateCreatesIndependentWorkspacesForTwoChildren(t *testing.T) {
	allocator, store, source, _ := newAllocatorFixture(t)
	if err := store.JobStart("child-job-b", "second child objective", "workspace", source); err != nil {
		t.Fatal(err)
	}

	rootA, err := allocator.Allocate(context.Background(), "child-job", source)
	if err != nil {
		t.Fatal(err)
	}
	rootB, err := allocator.Allocate(context.Background(), "child-job-b", source)
	if err != nil {
		t.Fatal(err)
	}
	if rootA == rootB {
		t.Fatalf("two Child Jobs share execution root %q", rootA)
	}

	if err := os.WriteFile(filepath.Join(rootA, "child-a.txt"), []byte("A only"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootB, "child-b.txt"), []byte("B only"), 0600); err != nil {
		t.Fatal(err)
	}

	for _, check := range []struct {
		root, name string
		present    bool
	}{
		{rootA, "child-a.txt", true},
		{rootA, "child-b.txt", false},
		{rootB, "child-a.txt", false},
		{rootB, "child-b.txt", true},
		{source, "child-a.txt", false},
		{source, "child-b.txt", false},
	} {
		_, err := os.Stat(filepath.Join(check.root, check.name))
		if check.present && err != nil {
			t.Errorf("%s missing from %s: %v", check.name, check.root, err)
		}
		if !check.present && !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s unexpectedly visible from %s: err=%v", check.name, check.root, err)
		}
	}
}

func TestAllocateConcurrentChildrenGetIndependentWorkspaces(t *testing.T) {
	allocator, store, source, _ := newAllocatorFixture(t)
	const childCount = 4
	for i := 1; i < childCount; i++ {
		jobID := fmt.Sprintf("child-job-%d", i)
		if err := store.JobStart(jobID, "concurrent child objective", "workspace", source); err != nil {
			t.Fatal(err)
		}
	}

	start := make(chan struct{})
	type result struct {
		jobID string
		path  string
		err   error
	}
	results := make(chan result, childCount)
	var wg sync.WaitGroup
	for i := 0; i < childCount; i++ {
		jobID := "child-job"
		if i > 0 {
			jobID = fmt.Sprintf("child-job-%d", i)
		}
		wg.Add(1)
		go func(jobID string) {
			defer wg.Done()
			<-start
			path, err := allocator.Allocate(context.Background(), jobID, source)
			results <- result{jobID: jobID, path: path, err: err}
		}(jobID)
	}
	close(start)
	wg.Wait()
	close(results)

	paths := make(map[string]string, childCount)
	for got := range results {
		if got.err != nil {
			t.Errorf("Allocate(%s): %v", got.jobID, got.err)
			continue
		}
		paths[got.jobID] = got.path
	}
	if len(paths) != childCount {
		t.Fatalf("successful allocations = %d, want %d", len(paths), childCount)
	}
	seen := make(map[string]string, childCount)
	for jobID, path := range paths {
		if other, exists := seen[path]; exists {
			t.Errorf("Child Jobs %s and %s share execution path %q", jobID, other, path)
		}
		seen[path] = jobID
		if err := os.WriteFile(filepath.Join(path, jobID+".txt"), []byte(jobID), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for jobID, path := range paths {
		for otherID, otherPath := range paths {
			if jobID == otherID {
				continue
			}
			if _, err := os.Stat(filepath.Join(path, otherID+".txt")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("Child %s unexpectedly sees Child %s file: err=%v", jobID, otherID, err)
			}
			if _, err := os.Stat(filepath.Join(otherPath, jobID+".txt")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("Child %s file unexpectedly exists in Child %s root: err=%v", jobID, otherID, err)
			}
		}
	}
}

func TestAllocateRejectsReadyWorkspaceSymlinkReplacement(t *testing.T) {
	allocator, _, source, parent := newAllocatorFixture(t)
	path, err := allocator.Allocate(context.Background(), "child-job", source)
	if err != nil {
		t.Fatal(err)
	}
	displaced := filepath.Join(parent, "displaced-workspace")
	if err := os.Rename(path, displaced); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(displaced, path); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := allocator.Allocate(context.Background(), "child-job", source); err == nil ||
		!strings.Contains(err.Error(), "ready Child workspace is unavailable") {
		t.Fatalf("Allocate() error = %v, want ready workspace symlink rejection", err)
	}
}

func TestAllocateRejectsJobExecutionPathIdentityDrift(t *testing.T) {
	allocator, store, source, _ := newAllocatorFixture(t)
	path, err := allocator.Allocate(context.Background(), "child-job", source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec("UPDATE jobs SET execution_path=? WHERE id=?", path+"-tampered", "child-job"); err != nil {
		t.Fatal(err)
	}
	if _, err := allocator.Allocate(context.Background(), "child-job", source); err == nil ||
		!strings.Contains(err.Error(), "does not match its immutable snapshot assignment") {
		t.Fatalf("Allocate() error = %v, want immutable execution-path drift rejection", err)
	}
}

