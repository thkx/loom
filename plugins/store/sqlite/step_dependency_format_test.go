package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func TestStepDependencyFormatMigratesLegacyRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil { t.Fatal(err) }
	_, err = db.Exec(`CREATE TABLE steps (
		job TEXT NOT NULL, id TEXT NOT NULL, agent TEXT, input TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL, output TEXT, error TEXT, depends_on TEXT, updated_at INTEGER NOT NULL,
		PRIMARY KEY(job,id)
	);`)
	if err != nil { t.Fatal(err) }
	if _, err := db.Exec(`INSERT INTO steps(job,id,status,depends_on,updated_at)
		VALUES('job-legacy','old','done','first,second',1)`); err != nil { t.Fatal(err) }
	if err := db.Close(); err != nil { t.Fatal(err) }

	store, err := Open(path)
	if err != nil { t.Fatalf("open and migrate legacy store: %v", err) }
	defer store.Close()
	rows, err := store.LoadSteps("job-legacy")
	if err != nil { t.Fatal(err) }
	if got := strings.Join(rows["old"].DependsOn, "|"); got != "first|second" {
		t.Fatalf("legacy dependencies changed: %q", got)
	}
	// Reopening is idempotent and must not reinterpret already migrated rows.
	if err := store.Close(); err != nil { t.Fatal(err) }
	store, err = Open(path)
	if err != nil { t.Fatalf("reopen migrated store: %v", err) }
	defer store.Close()
	rows, err = store.LoadSteps("job-legacy")
	if err != nil || strings.Join(rows["old"].DependsOn, "|") != "first|second" {
		t.Fatalf("reopened legacy dependencies = %+v, err=%v", rows, err)
	}
}

func TestStepDependenciesUseJSONArrayAndPreserveCommas(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "structured.db"))
	if err != nil { t.Fatal(err) }
	defer store.Close()
	want := []string{"step,one", "step-two"}
	if err := store.SaveStep("job-a", "target", "", "", "pending", "", "", want); err != nil { t.Fatal(err) }
	got, err := store.LoadSteps("job-a")
	if err != nil { t.Fatal(err) }
	if len(got["target"].DependsOn) != len(want) || got["target"].DependsOn[0] != want[0] || got["target"].DependsOn[1] != want[1] {
		t.Fatalf("structured dependencies did not round-trip: %+v", got["target"].DependsOn)
	}
	var format, stored string
	if err := store.DB.QueryRow("SELECT depends_on_format,depends_on FROM steps WHERE job='job-a' AND id='target'").Scan(&format,&stored); err != nil { t.Fatal(err) }
	if format != "json_array" || stored != "[\"step,one\",\"step-two\"]" {
		t.Fatalf("unexpected structured storage: format=%q value=%q", format, stored)
	}
}

func TestLoadStepsRejectsUnknownDependencyFormat(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "unknown-format.db"))
	if err != nil { t.Fatal(err) }
	defer store.Close()
	if err := store.SaveStep("job-a", "target", "", "", "pending", "", "", nil); err != nil { t.Fatal(err) }
	if _, err := store.DB.Exec("UPDATE steps SET depends_on_format='future_format' WHERE job='job-a'"); err != nil { t.Fatal(err) }
	if _, err := store.LoadSteps("job-a"); err == nil || !strings.Contains(err.Error(), "unknown dependency format") {
		t.Fatalf("expected unknown dependency format error, got %v", err)
	}
}

func TestExportV3RejectsLossyStructuredDependencies(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "lossy-export.db"))
	if err != nil { t.Fatal(err) }
	defer store.Close()
	if err := store.JobStart("job-a", "task", "workspace-a", "/workspace-a"); err != nil { t.Fatal(err) }
	if err := store.SaveStep("job-a", "target", "", "", "pending", "", "", []string{"step,one"}); err != nil { t.Fatal(err) }
	_, err = store.ExportWorkspace(context.Background(), "workspace-a", "/workspace-a", &strings.Builder{})
	if err == nil || !strings.Contains(err.Error(), "cannot export") {
		t.Fatalf("expected explicit lossy V3 export error, got %v", err)
	}
}
