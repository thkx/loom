package sqlite

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/eventlog"
)

func TestApplyWorkspacePurgeRollsBackAllDeletesOnFailure(t *testing.T) {
	s := openArtifactTestStore(t)
	ctx := context.Background()

	if err := s.JobStart("job-rollback", "task", "ws-rollback", "/workspace/rollback"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveStep("job-rollback", "step-1", "agent", "", "done", "", "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`INSERT INTO facts(job,key,value,version,updated_at)
		VALUES('job-rollback','rollback','{}',1,1)`); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendEvent(eventlog.Row{
		ID: "rollback-event", SessionID: "job-rollback:step-1", Seq: 1,
		Kind: "tool", Time: time.Now(),
		Payload: `{"message":"rollback-search-needle"}`,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CaptureArtifact(ctx, ArtifactCapture{
		WorkspaceID: "ws-rollback", RefID: "rollback-ref", SourcePath: "artifact.bin",
		FileName: "artifact.bin", Reader: strings.NewReader("rollback bytes"), MaxBytes: 100,
	}); err != nil {
		t.Fatal(err)
	}

	// Fail late in Apply, after Jobs and their dependent rows plus session
	// events have already been deleted inside the transaction.
	if _, err := s.DB.Exec(`CREATE TRIGGER fail_workspace_purge_artifact_ref
		BEFORE DELETE ON artifact_refs
		BEGIN
			SELECT RAISE(ABORT, 'injected workspace purge failure');
		END`); err != nil {
		t.Fatal(err)
	}

	if _, err := s.ApplyWorkspacePurge(ctx, "ws-rollback"); err == nil {
		t.Fatal("ApplyWorkspacePurge() succeeded despite injected delete failure")
	}

	for table, query := range map[string]string{
		"jobs":           "SELECT COUNT(*) FROM jobs WHERE id='job-rollback'",
		"steps":          "SELECT COUNT(*) FROM steps WHERE job='job-rollback'",
		"facts":          "SELECT COUNT(*) FROM facts WHERE job='job-rollback'",
		"session_events": "SELECT COUNT(*) FROM session_events WHERE id='rollback-event'",
		"artifact_refs":  "SELECT COUNT(*) FROM artifact_refs WHERE id='rollback-ref'",
		"artifact_blobs": "SELECT COUNT(*) FROM artifact_blobs WHERE workspace_id='ws-rollback'",
	} {
		var count int
		if err := s.DB.QueryRow(query).Scan(&count); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		if count != 1 {
			t.Errorf("%s after rollback = %d, want 1", table, count)
		}
	}

	hits, err := s.SearchEvents(ctx, "ws-rollback", "rollback-search-needle", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("search hits after rollback = %d, want 1", len(hits))
	}
}
