package sqlite

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCaptureArtifactDeduplicatesBlobAndCollectsLastRef(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "loom.db")
	store, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "result.txt"), []byte("artifact payload"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := store.JobStart("job-a", "task", "workspace-a", root); err != nil {
		t.Fatal(err)
	}

	first, err := store.CaptureArtifact(ctx, "workspace-a", root, "result.txt", "job-a", "", "", "", 1024)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.CaptureArtifact(ctx, "workspace-a", root, "result.txt", "job-a", "", "", "", 1024)
	if err != nil {
		t.Fatal(err)
	}
	if first.SHA256 != second.SHA256 || first.ID == second.ID {
		t.Fatalf("unexpected refs: first=%+v second=%+v", first, second)
	}

	var blobs, refs int
	if err := store.DB.QueryRow("SELECT count(*) FROM artifact_blobs").Scan(&blobs); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow("SELECT count(*) FROM artifact_refs").Scan(&refs); err != nil {
		t.Fatal(err)
	}
	if blobs != 1 || refs != 2 {
		t.Fatalf("blobs=%d refs=%d, want 1 and 2", blobs, refs)
	}

	deleted, err := store.DeleteArtifactRef(ctx, "workspace-a", first.ID)
	if err != nil || !deleted {
		t.Fatalf("delete first ref = %v, %v", deleted, err)
	}
	if err := store.DB.QueryRow("SELECT count(*) FROM artifact_blobs").Scan(&blobs); err != nil {
		t.Fatal(err)
	}
	if blobs != 1 {
		t.Fatalf("blob collected while another ref exists: %d", blobs)
	}

	deleted, err = store.DeleteArtifactRef(ctx, "workspace-a", second.ID)
	if err != nil || !deleted {
		t.Fatalf("delete second ref = %v, %v", deleted, err)
	}
	if err := store.DB.QueryRow("SELECT count(*) FROM artifact_blobs").Scan(&blobs); err != nil {
		t.Fatal(err)
	}
	if blobs != 0 {
		t.Fatalf("last-reference GC left %d blobs", blobs)
	}
}

func TestCaptureArtifactRejectsWorkspaceMismatchAndTraversal(t *testing.T) {
	ctx := context.Background()
	store, err := Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "result.txt"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := store.JobStart("job-a", "task", "workspace-a", root); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CaptureArtifact(ctx, "workspace-b", root, "result.txt", "job-a", "", "", "", 10); err == nil {
		t.Fatal("expected workspace mismatch")
	}

	otherRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(otherRoot, "result.txt"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CaptureArtifact(ctx, "workspace-a", otherRoot, "result.txt", "job-a", "", "", "", 10); err == nil {
		t.Fatal("expected persisted workspace root mismatch")
	}

	for _, name := range []string{"../outside", "/absolute", ""} {
		if _, err := store.CaptureArtifact(ctx, "workspace-a", root, name, "job-a", "", "", "", 10); err == nil {
			t.Fatalf("expected source path rejection for %q", name)
		}
	}
}

func TestArtifactRefsRestrictJobAndStepDeletion(t *testing.T) {
	ctx := context.Background()
	store, err := Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "result.txt"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := store.JobStart("job-a", "task", "workspace-a", root); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveStep("job-a", "step-a", "", "", "done", "", "", nil); err != nil {
		t.Fatal(err)
	}
	ref, err := store.CaptureArtifact(ctx, "workspace-a", root, "result.txt", "job-a", "step-a", "", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec("DELETE FROM steps WHERE job=? AND id=?", "job-a", "step-a"); err == nil {
		t.Fatal("step deletion succeeded while an artifact ref points to it")
	}
	if _, err := store.DB.Exec("DELETE FROM jobs WHERE id=?", "job-a"); err == nil {
		t.Fatal("job deletion succeeded while an artifact ref points to it")
	}
	if deleted, err := store.DeleteArtifactRef(ctx, "workspace-a", ref.ID); err != nil || !deleted {
		t.Fatalf("delete artifact ref = %v, %v", deleted, err)
	}
	if _, err := store.DB.Exec("DELETE FROM steps WHERE job=? AND id=?", "job-a", "step-a"); err != nil {
		t.Fatalf("delete step after ref removal: %v", err)
	}
	if _, err := store.DB.Exec("DELETE FROM jobs WHERE id=?", "job-a"); err != nil {
		t.Fatalf("delete job after ref removal: %v", err)
	}
}
