package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestMemoryCorpusPrepareCreatesPrivateSnapshotWorksheetAndOfflinePage(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "loom.db")
	workspacePath, workspaceID, err := resolveWorkspace(root)
	if err != nil {
		t.Fatalf("resolve workspace: %v", err)
	}
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open fixture database: %v", err)
	}
	if err := store.JobStart("private-job-id", "Investigate memory retrieval quality", workspaceID, workspacePath); err != nil {
		t.Fatalf("start fixture Job: %v", err)
	}
	if err := store.AppendEvent(eventlog.Row{
		ID: "private-event-id", SessionID: "private-job-id:main", Seq: 1,
		Kind: "assistant_message", Time: time.Unix(100, 0),
		Payload: `{"text":"memory retrieval quality and ranking evaluation"}`,
	}); err != nil {
		t.Fatalf("append fixture event: %v", err)
	}
	if err := store.JobEnd("private-job-id", "done", 0, map[string]any{"ok": true}, ""); err != nil {
		t.Fatalf("finish fixture Job: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close fixture database: %v", err)
	}

	outDir := filepath.Join(root, "private-corpus")
	if err := cmdMemoryCorpusPrepare([]string{
		"-db", dbPath, "-workdir", root, "-out", outDir,
	}); err != nil {
		t.Fatalf("prepare corpus: %v", err)
	}
	for _, name := range []string{
		"source-snapshot.sqlite",
		"annotation-worksheet.json",
		"source-manifest.private.json",
		"annotate.html",
	} {
		path := filepath.Join(outDir, name)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat %s: %v", name, err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("%s permissions = %04o, want 0600", name, info.Mode().Perm())
		}
	}
	dirInfo, err := os.Stat(outDir)
	if err != nil {
		t.Fatalf("stat output directory: %v", err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("output directory permissions = %04o, want 0700", dirInfo.Mode().Perm())
	}
	worksheet, err := os.ReadFile(filepath.Join(outDir, "annotation-worksheet.json"))
	if err != nil {
		t.Fatalf("read worksheet: %v", err)
	}
	for _, forbidden := range []string{"private-job-id", "private-event-id", workspaceID} {
		if strings.Contains(string(worksheet), forbidden) {
			t.Fatalf("public worksheet leaked private source value %q", forbidden)
		}
	}
	page, err := os.ReadFile(filepath.Join(outDir, "annotate.html"))
	if err != nil {
		t.Fatalf("read annotation page: %v", err)
	}
	if !strings.Contains(string(page), "Loom 本地记忆检索标注") ||
		!strings.Contains(string(page), "annotation-worksheet") {
		t.Fatalf("generated page is missing its offline annotation UI")
	}
	if strings.Contains(string(page), "private-job-id") || strings.Contains(string(page), "private-event-id") {
		t.Fatal("offline annotation page leaked private source identifiers")
	}

	// The combined command must preserve bootstrap's no-overwrite contract.
	if err := cmdMemoryCorpusPrepare([]string{
		"-db", dbPath, "-workdir", root, "-out", outDir,
	}); err == nil {
		t.Fatal("expected existing private output directory to be rejected")
	}
}
