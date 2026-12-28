package ctl

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thkx/loom/plugins/orchestrate/loop"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func acceptedArtifactDownloadFixture(t *testing.T) (*Server, *sqlite.Store, string, string) {
	t.Helper()
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "artifact-download.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.JobStart("parent-download", "deliver artifact", "workspace", "/workspace/parent"); err != nil {
		t.Fatal(err)
	}
	if err := store.JobStart("child-download", "build artifact", "workspace", "/workspace/child"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`INSERT INTO delegation_plans(parent_job,tool_call_id,version,plan_json,created_at)
		VALUES('parent-download','call-download',1,'{"version":1,"tasks":[{"id":"build","agent":"builder","objective":"build"}]}',1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`INSERT INTO delegation_tasks(parent_job,tool_call_id,task_id,ordinal,child_job,task_json,status,created_at,updated_at)
		VALUES('parent-download','call-download','build',0,'child-download','{"id":"build","agent":"builder","objective":"build"}','planned',1,1)`); err != nil {
		t.Fatal(err)
	}
	ref, err := store.CaptureArtifact(context.Background(), sqlite.ArtifactCapture{
		WorkspaceID: "workspace", RefID: "artifact-download-ref", JobID: "child-download",
		SourcePath: "dist/output.bin", FileName: "output.bin",
		Reader: strings.NewReader("verified artifact bytes"), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	acceptance, _, err := store.BeginChildArtifactAcceptance(
		context.Background(), "workspace", "parent-download", "child-download",
		ref.ID, ref.SHA256, "dist/output.bin", ref.Size,
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetChildArtifactAcceptanceStatus(context.Background(), acceptance, "accepted"); err != nil {
		t.Fatal(err)
	}
	app := &loop.App{WorkspaceID: "workspace", Store: store, EventLog: store}
	return &Server{App: app}, store, ref.ID, ref.SHA256
}

func artifactDownloadRequest(values url.Values) *http.Request {
	return httptest.NewRequest(http.MethodGet, "/artifact/download?"+values.Encode(), nil)
}

func validArtifactDownloadQuery(refID string) url.Values {
	return url.Values{
		"job":       {"parent-download"},
		"tool_call": {"call-download"},
		"task":      {"build"},
		"child":     {"child-download"},
		"ref":       {refID},
		"target":    {"dist/output.bin"},
	}
}

func TestHandleAcceptedArtifactDownloadVerifiesScopeAndReturnsAttachment(t *testing.T) {
	server, _, refID, _ := acceptedArtifactDownloadFixture(t)
	w := httptest.NewRecorder()
	server.handleAcceptedArtifactDownload(w, artifactDownloadRequest(validArtifactDownloadQuery(refID)))
	if w.Code != http.StatusOK {
		t.Fatalf("download status = %d, body=%s", w.Code, w.Body.String())
	}
	if got, want := w.Body.String(), "verified artifact bytes"; got != want {
		t.Fatalf("download body = %q, want %q", got, want)
	}
	if got := w.Header().Get("Content-Disposition"); got != `attachment; filename=output.bin` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	if got, want := w.Header().Get("Content-Length"), "23"; got != want {
		t.Fatalf("Content-Length = %q, want %q", got, want)
	}
	if w.Header().Get("Content-Type") != "application/octet-stream" ||
		w.Header().Get("Cache-Control") != "no-store" ||
		w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("unsafe download headers: %#v", w.Header())
	}
}

func TestHandleAcceptedArtifactDownloadRejectsForgedChildAndNonAcceptedRecord(t *testing.T) {
	server, store, refID, _ := acceptedArtifactDownloadFixture(t)
	t.Run("forged child", func(t *testing.T) {
		query := validArtifactDownloadQuery(refID)
		query.Set("child", "another-child")
		w := httptest.NewRecorder()
		server.handleAcceptedArtifactDownload(w, artifactDownloadRequest(query))
		if w.Code != http.StatusNotFound {
			t.Fatalf("forged Child returned %d, want 404: %s", w.Code, w.Body.String())
		}
	})
	t.Run("publishing status", func(t *testing.T) {
		if _, err := store.DB.Exec(`INSERT INTO child_artifact_acceptances(
			workspace_id,parent_job,tool_call_id,task_id,child_job,artifact_ref,artifact_sha256,target_name,size,status,created_at,updated_at
		) SELECT workspace_id,parent_job,tool_call_id,task_id,child_job,artifact_ref,artifact_sha256,'dist/pending.bin',size,'publishing',created_at,updated_at
		FROM child_artifact_acceptances WHERE artifact_ref=?`, refID); err != nil {
			t.Fatal(err)
		}
		query := validArtifactDownloadQuery(refID)
		query.Set("target", "dist/pending.bin")
		w := httptest.NewRecorder()
		server.handleAcceptedArtifactDownload(w, artifactDownloadRequest(query))
		if w.Code != http.StatusNotFound {
			t.Fatalf("non-accepted record returned %d, want 404: %s", w.Code, w.Body.String())
		}
	})
}

func TestHandleAcceptedArtifactDownloadRejectsBlobDigestMismatch(t *testing.T) {
	server, store, refID, _ := acceptedArtifactDownloadFixture(t)
	if _, err := store.DB.Exec("UPDATE artifact_blobs SET payload=? WHERE sha256=?", []byte(strings.Repeat("x", 22)), func() string {
		var sha string
		if err := store.DB.QueryRow("SELECT sha256 FROM artifact_refs WHERE id=?", refID).Scan(&sha); err != nil {
			t.Fatal(err)
		}
		return sha
	}()); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	server.handleAcceptedArtifactDownload(w, artifactDownloadRequest(validArtifactDownloadQuery(refID)))
	if w.Code != http.StatusConflict {
		t.Fatalf("tampered blob returned %d, want 409: %s", w.Code, w.Body.String())
	}
}

func TestAcceptedArtifactDownloadFilenameCannotInjectHeadersOrPaths(t *testing.T) {
	for _, input := range []string{"../../report.txt", `../../evil
X-Evil: yes`, ".", ".."} {
		got := acceptedArtifactDownloadFilename(input)
		if strings.ContainsAny(got, "/\\\r\n:") || got == "" {
			t.Fatalf("unsafe download filename %q from %q", got, input)
		}
	}
}

func TestHandleAcceptedArtifactDownloadRejectsOversizedLedgerRecord(t *testing.T) {
	server, store, refID, _ := acceptedArtifactDownloadFixture(t)
	if _, err := store.DB.Exec(`INSERT INTO child_artifact_acceptances(
		workspace_id,parent_job,tool_call_id,task_id,child_job,artifact_ref,artifact_sha256,target_name,size,status,created_at,updated_at
	) SELECT workspace_id,parent_job,tool_call_id,task_id,child_job,artifact_ref,artifact_sha256,
		'dist/oversized.bin',?,'accepted',created_at,updated_at
	FROM child_artifact_acceptances WHERE artifact_ref=?`,
		maxAcceptedArtifactDownloadBytes+1, refID,
	); err != nil {
		t.Fatal(err)
	}
	query := validArtifactDownloadQuery(refID)
	query.Set("target", "dist/oversized.bin")
	w := httptest.NewRecorder()
	server.handleAcceptedArtifactDownload(w, artifactDownloadRequest(query))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized accepted artifact returned %d, want 413: %s", w.Code, w.Body.String())
	}
}
