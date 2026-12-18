package sqlite

import (
	"database/sql"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thkx/loom/internal/workspacesnapshot"
)

func snapshotEntriesDigest(commit string, entries []JobWorkspaceSnapshotEntry) string {
	manifestEntries := make([]workspacesnapshot.Entry, len(entries))
	for i, entry := range entries {
		manifestEntries[i] = workspacesnapshot.Entry{Path: entry.Path, Mode: entry.Mode, Blob: entry.Blob, Size: entry.Size}
	}
	return workspacesnapshot.ManifestDigest(commit, manifestEntries)
}

func snapshotFixture(jobID, executionPath string) JobWorkspaceSnapshot {
	snapshot := JobWorkspaceSnapshot{
		JobID:           jobID,
		ExecutionPath:   executionPath,
		SourceRoot:      "/workspace/parent",
		SourceCommit:    strings.Repeat("a", 40),
		ManifestVersion: 1,
		Entries: []JobWorkspaceSnapshotEntry{
			{Path: "README.md", Mode: "100644", Blob: strings.Repeat("c", 40), Size: 12},
			{Path: "bin/tool", Mode: "100755", Blob: strings.Repeat("d", 40), Size: 128},
		},
		CreatedAt: time.Unix(100, 0),
	}
	snapshot.ManifestDigest = snapshotEntriesDigest(snapshot.SourceCommit, snapshot.Entries)
	return snapshot
}

func TestAssignJobWorkspaceSnapshotIsAtomicImmutableAndIdempotent(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	if err := store.JobStart("child-job", "child task", "workspace", "/workspace/parent"); err != nil {
		t.Fatalf("start child Job: %v", err)
	}

	snapshot := snapshotFixture("child-job", filepath.Join(t.TempDir(), "child-job"))
	if err := store.AssignJobWorkspaceSnapshot(snapshot); err != nil {
		t.Fatalf("assign snapshot: %v", err)
	}
	if err := store.AssignJobWorkspaceSnapshot(snapshot); err != nil {
		t.Fatalf("repeat identical assignment: %v", err)
	}

	got, err := store.JobWorkspaceSnapshot("child-job")
	if err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	if got.AllocationState != "pending" {
		t.Fatalf("allocation state = %q, want pending", got.AllocationState)
	}
	if got.ExecutionPath != snapshot.ExecutionPath ||
		got.SourceRoot != snapshot.SourceRoot ||
		got.SourceCommit != snapshot.SourceCommit ||
		got.ManifestVersion != snapshot.ManifestVersion ||
		got.ManifestDigest != snapshot.ManifestDigest ||
		len(got.Entries) != len(snapshot.Entries) ||
		got.Entries[1] != snapshot.Entries[1] {
		t.Fatalf("loaded snapshot differs from assignment: %#v", got)
	}
	if !got.CreatedAt.Equal(snapshot.CreatedAt) {
		t.Fatalf("created_at = %v, want %v", got.CreatedAt, snapshot.CreatedAt)
	}
	path, err := store.JobExecutionPath("child-job")
	if err != nil || path != snapshot.ExecutionPath {
		t.Fatalf("Job execution path = %q, err=%v; want %q", path, err, snapshot.ExecutionPath)
	}

	conflict := snapshot
	conflict.ManifestDigest = strings.Repeat("e", 64)
	if err := store.AssignJobWorkspaceSnapshot(conflict); err == nil {
		t.Fatal("different manifest assignment unexpectedly succeeded")
	}
	conflict = snapshot
	conflict.ExecutionPath = filepath.Join(t.TempDir(), "other-child")
	if err := store.AssignJobWorkspaceSnapshot(conflict); err == nil {
		t.Fatal("different execution path assignment unexpectedly succeeded")
	}
}

func TestAssignJobWorkspaceSnapshotRollsBackPartialAssignment(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	if err := store.JobStart("child-job", "child task", "workspace", "/workspace/parent"); err != nil {
		t.Fatalf("start child Job: %v", err)
	}
	assignedPath := filepath.Join(t.TempDir(), "already-assigned")
	if err := store.SetJobExecutionPath("child-job", assignedPath); err != nil {
		t.Fatalf("set conflicting execution path: %v", err)
	}

	snapshot := snapshotFixture("child-job", filepath.Join(t.TempDir(), "requested-child"))
	if err := store.AssignJobWorkspaceSnapshot(snapshot); err == nil {
		t.Fatal("assignment with conflicting execution path unexpectedly succeeded")
	}
	if _, err := store.JobWorkspaceSnapshot("child-job"); err == nil {
		t.Fatal("partial snapshot record survived failed assignment")
	}
	path, err := store.JobExecutionPath("child-job")
	if err != nil || path != assignedPath {
		t.Fatalf("execution path after failed assignment = %q, err=%v; want original %q", path, err, assignedPath)
	}
}

func TestAssignJobWorkspaceSnapshotConcurrentSameAssignment(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	if err := store.JobStart("child-concurrent", "child task", "workspace", "/workspace/parent"); err != nil {
		t.Fatalf("start child Job: %v", err)
	}
	snapshot := snapshotFixture("child-concurrent", filepath.Join(t.TempDir(), "child"))
	start := make(chan struct{})
	errs := make(chan error, 8)
	var wg sync.WaitGroup
	for i := 0; i < cap(errs); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs <- store.AssignJobWorkspaceSnapshot(snapshot)
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("concurrent identical assignment: %v", err)
		}
	}
	if _, err := store.JobWorkspaceSnapshot("child-concurrent"); err != nil {
		t.Fatalf("load assigned snapshot after concurrent calls: %v", err)
	}
}

func TestJobWorkspaceSnapshotSurvivesStoreReopen(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "loom.db")
	store, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open initial store: %v", err)
	}
	if err := store.JobStart("child-reopen", "child task", "workspace", "/workspace/parent"); err != nil {
		store.Close()
		t.Fatalf("start child Job: %v", err)
	}
	snapshot := snapshotFixture("child-reopen", filepath.Join(t.TempDir(), "persisted-child"))
	if err := store.AssignJobWorkspaceSnapshot(snapshot); err != nil {
		store.Close()
		t.Fatalf("assign snapshot: %v", err)
	}
	if err := store.MarkJobWorkspaceSnapshotReady("child-reopen"); err != nil {
		store.Close()
		t.Fatalf("mark snapshot ready: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close initial store: %v", err)
	}

	reopened, err := Open(dbPath)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer reopened.Close()
	got, err := reopened.JobWorkspaceSnapshot("child-reopen")
	if err != nil {
		t.Fatalf("load snapshot after reopen: %v", err)
	}
	if got.ManifestDigest != snapshot.ManifestDigest || got.ExecutionPath != snapshot.ExecutionPath ||
		got.AllocationState != "ready" || len(got.Entries) != len(snapshot.Entries) {
		t.Fatalf("reopened snapshot differs from original: %#v", got)
	}
}

func TestJobWorkspaceSnapshotRejectsPersistedIdentityDrift(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	if err := store.JobStart("child-corrupt", "child task", "workspace", "/workspace/parent"); err != nil {
		t.Fatalf("start child Job: %v", err)
	}
	snapshot := snapshotFixture("child-corrupt", filepath.Join(t.TempDir(), "child"))
	if err := store.AssignJobWorkspaceSnapshot(snapshot); err != nil {
		t.Fatalf("assign snapshot: %v", err)
	}
	if _, err := store.DB.Exec("UPDATE jobs SET execution_path=? WHERE id=?",
		filepath.Join(t.TempDir(), "tampered"), "child-corrupt"); err != nil {
		t.Fatalf("tamper Job execution path: %v", err)
	}
	if _, err := store.JobWorkspaceSnapshot("child-corrupt"); err == nil {
		t.Fatal("snapshot read accepted a mismatched Job execution path")
	}
	if err := store.AssignJobWorkspaceSnapshot(snapshot); err == nil {
		t.Fatal("idempotent assignment accepted a mismatched Job execution path")
	}
	if _, err := store.DB.Exec("UPDATE jobs SET execution_path=? WHERE id=?",
		snapshot.ExecutionPath, "child-corrupt"); err != nil {
		t.Fatalf("restore Job execution path: %v", err)
	}
	if _, err := store.DB.Exec("UPDATE job_workspace_snapshots SET entries_json='[]' WHERE job_id=?",
		"child-corrupt"); err != nil {
		t.Fatalf("tamper persisted manifest: %v", err)
	}
	if _, err := store.JobWorkspaceSnapshot("child-corrupt"); err == nil {
		t.Fatal("snapshot read accepted a persisted manifest digest mismatch")
	}
}

func TestAssignJobWorkspaceSnapshotRejectsInvalidIdentity(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	if err := store.JobStart("child-invalid", "child task", "workspace", "/workspace/parent"); err != nil {
		t.Fatalf("start child Job: %v", err)
	}

	tests := map[string]func(*JobWorkspaceSnapshot){
		"relative execution path":      func(s *JobWorkspaceSnapshot) { s.ExecutionPath = "child" },
		"relative source root":         func(s *JobWorkspaceSnapshot) { s.SourceRoot = "parent" },
		"invalid commit":               func(s *JobWorkspaceSnapshot) { s.SourceCommit = "not-a-commit" },
		"invalid digest":               func(s *JobWorkspaceSnapshot) { s.ManifestDigest = "not-a-digest" },
		"unsupported manifest version": func(s *JobWorkspaceSnapshot) { s.ManifestVersion = 2 },
		"invalid file mode":            func(s *JobWorkspaceSnapshot) { s.Entries[0].Mode = "120000" },
		"invalid blob":                 func(s *JobWorkspaceSnapshot) { s.Entries[0].Blob = "invalid" },
		"Git metadata path":            func(s *JobWorkspaceSnapshot) { s.Entries[0].Path = ".git/config" },
		"negative size":                func(s *JobWorkspaceSnapshot) { s.Entries[0].Size = -1 },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			snapshot := snapshotFixture("child-invalid", filepath.Join(t.TempDir(), "child"))
			mutate(&snapshot)
			if err := store.AssignJobWorkspaceSnapshot(snapshot); err == nil {
				t.Fatal("invalid snapshot assignment unexpectedly succeeded")
			}
		})
	}
	if _, err := store.JobWorkspaceSnapshot("child-invalid"); err == nil {
		t.Fatal("invalid assignments persisted a snapshot")
	}
	path, err := store.JobExecutionPath("child-invalid")
	if err != nil || path != "" {
		t.Fatalf("invalid assignment changed execution path to %q, err=%v", path, err)
	}
}

func TestAssignJobWorkspaceSnapshotAllowsEmptyCommittedTree(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	if err := store.JobStart("child-empty", "empty tree task", "workspace", "/workspace/parent"); err != nil {
		t.Fatalf("start child Job: %v", err)
	}
	snapshot := snapshotFixture("child-empty", filepath.Join(t.TempDir(), "empty-child"))
	snapshot.Entries = nil
	snapshot.ManifestDigest = snapshotEntriesDigest(snapshot.SourceCommit, nil)
	if err := store.AssignJobWorkspaceSnapshot(snapshot); err != nil {
		t.Fatalf("assign empty committed tree: %v", err)
	}
	got, err := store.JobWorkspaceSnapshot("child-empty")
	if err != nil {
		t.Fatalf("load empty committed tree: %v", err)
	}
	if len(got.Entries) != 0 || got.ManifestDigest != snapshot.ManifestDigest {
		t.Fatalf("loaded empty snapshot = %#v", got)
	}
}


func TestMarkJobWorkspaceSnapshotReadyIsIdempotentAndRejectsMissingOrDriftedIntent(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	if err := store.JobStart("child-ready", "child task", "workspace", "/workspace/parent"); err != nil {
		t.Fatalf("start child Job: %v", err)
	}
	if err := store.MarkJobWorkspaceSnapshotReady("child-ready"); err == nil {
		t.Fatal("ready transition without a snapshot unexpectedly succeeded")
	}
	snapshot := snapshotFixture("child-ready", filepath.Join(t.TempDir(), "child"))
	if err := store.AssignJobWorkspaceSnapshot(snapshot); err != nil {
		t.Fatalf("assign snapshot: %v", err)
	}
	if err := store.MarkJobWorkspaceSnapshotReady("child-ready"); err != nil {
		t.Fatalf("mark snapshot ready: %v", err)
	}
	if err := store.MarkJobWorkspaceSnapshotReady("child-ready"); err != nil {
		t.Fatalf("repeat ready transition: %v", err)
	}
	got, err := store.JobWorkspaceSnapshot("child-ready")
	if err != nil {
		t.Fatalf("load ready snapshot: %v", err)
	}
	if got.AllocationState != "ready" {
		t.Fatalf("allocation state = %q, want ready", got.AllocationState)
	}
	if _, err := store.DB.Exec("UPDATE jobs SET execution_path=? WHERE id=?",
		filepath.Join(t.TempDir(), "drifted"), "child-ready"); err != nil {
		t.Fatalf("tamper Job execution path: %v", err)
	}
	if err := store.MarkJobWorkspaceSnapshotReady("child-ready"); err == nil {
		t.Fatal("ready transition accepted a drifted execution path")
	}
}


func TestEnsureJobWorkspaceColumnsMigratesLegacySnapshotState(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open legacy database: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE jobs (id TEXT PRIMARY KEY)`); err != nil {
		t.Fatalf("create legacy jobs table: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE job_workspace_snapshots (
		job_id TEXT PRIMARY KEY,
		execution_path TEXT NOT NULL,
		source_root TEXT NOT NULL,
		source_commit TEXT NOT NULL,
		manifest_version INTEGER NOT NULL,
		manifest_digest TEXT NOT NULL,
		entries_json TEXT NOT NULL,
		created_at INTEGER NOT NULL
	)`); err != nil {
		t.Fatalf("create legacy snapshot table: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO job_workspace_snapshots
		(job_id,execution_path,source_root,source_commit,manifest_version,manifest_digest,entries_json,created_at)
		VALUES('legacy-job','/child','/parent','aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',1,
		'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb','[]',1)`); err != nil {
		t.Fatalf("insert legacy snapshot row: %v", err)
	}
	if err := ensureJobWorkspaceColumns(db); err != nil {
		t.Fatalf("upgrade legacy workspace schema: %v", err)
	}
	var state string
	if err := db.QueryRow("SELECT allocation_state FROM job_workspace_snapshots WHERE job_id='legacy-job'").Scan(&state); err != nil {
		t.Fatalf("read migrated allocation state: %v", err)
	}
	if state != "pending" {
		t.Fatalf("migrated allocation state = %q, want pending", state)
	}
}
