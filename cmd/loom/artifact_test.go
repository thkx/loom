package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestArtifactCLIRequiresExplicitMemoryOptInAndSupportsRevocation(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "loom.db")
	content := "Loom artifact workflow alpha contains useful implementation notes."
	if err := os.WriteFile(filepath.Join(root, "notes.md"), []byte(content), 0o600); err != nil {
		t.Fatalf("write source file: %v", err)
	}

	captureArgs := []string{"capture", "-db", dbPath, "-workdir", root, "-path", "notes.md", "-max-bytes", "1024"}
	if err := cmdArtifact(captureArgs); err != nil {
		t.Fatalf("capture artifact: %v", err)
	}

	workspacePath, workspaceID, err := resolveWorkspace(root)
	if err != nil {
		t.Fatalf("resolve workspace: %v", err)
	}
	expectedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve expected workspace root: %v", err)
	}
	if workspacePath != expectedRoot {
		t.Fatalf("workspace path = %q, want canonical root %q", workspacePath, expectedRoot)
	}
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	hits, err := store.SearchArtifacts(context.Background(), workspaceID, "notes.md", 10)
	if err != nil {
		t.Fatalf("search captured artifact: %v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("artifact metadata hits = %d, want 1", len(hits))
	}
	refID := hits[0].Ref.ID
	enabled, version, err := store.ArtifactMemoryIndexingEnabled(context.Background(), workspaceID, refID)
	if err != nil {
		t.Fatalf("read initial memory policy: %v", err)
	}
	if enabled || version != 0 {
		t.Fatalf("capture must remain default-off, got enabled=%v version=%d", enabled, version)
	}
	memoryHits, err := store.SearchArtifactMemory(context.Background(), workspaceID, "artifact workflow alpha", 10)
	if err != nil {
		t.Fatalf("search memory before opt-in: %v", err)
	}
	if len(memoryHits) != 0 {
		t.Fatalf("default-off artifact appeared in memory search: %+v", memoryHits)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	if err := cmdArtifact([]string{"memory", "enable", "-db", dbPath, "-workdir", root, "-ref", refID}); err != nil {
		t.Fatalf("enable artifact memory: %v", err)
	}
	store, err = sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	memoryHits, err = store.SearchArtifactMemory(context.Background(), workspaceID, "artifact workflow alpha", 10)
	if err != nil {
		t.Fatalf("search opted-in artifact memory: %v", err)
	}
	if len(memoryHits) != 1 || memoryHits[0].Artifact == nil || !strings.Contains(memoryHits[0].Payload, "artifact workflow alpha") {
		t.Fatalf("opted-in artifact memory result = %+v", memoryHits)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	if err := cmdArtifact([]string{"memory", "disable", "-db", dbPath, "-workdir", root, "-ref", refID}); err != nil {
		t.Fatalf("disable artifact memory: %v", err)
	}
	store, err = sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("reopen store after revoke: %v", err)
	}
	defer store.Close()
	memoryHits, err = store.SearchArtifactMemory(context.Background(), workspaceID, "artifact workflow alpha", 10)
	if err != nil {
		t.Fatalf("search memory after revoke: %v", err)
	}
	if len(memoryHits) != 0 {
		t.Fatalf("revoked artifact remained searchable: %+v", memoryHits)
	}
	enabled, version, err = store.ArtifactMemoryIndexingEnabled(context.Background(), workspaceID, refID)
	if err != nil {
		t.Fatalf("read revoked policy: %v", err)
	}
	if enabled || version != 1 {
		t.Fatalf("revoked policy = enabled:%v version:%d, want false/1", enabled, version)
	}
}

func TestArtifactCLICaptureRejectsTraversalAndOversizeFiles(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "loom.db")
	if err := os.WriteFile(filepath.Join(root, "large.txt"), []byte("more than three bytes"), 0o600); err != nil {
		t.Fatalf("write source file: %v", err)
	}
	if err := cmdArtifact([]string{"capture", "-db", dbPath, "-workdir", root, "-path", "large.txt", "-max-bytes", "3"}); err == nil {
		t.Fatal("expected oversized capture to fail")
	}
	if err := cmdArtifact([]string{"capture", "-db", dbPath, "-workdir", root, "-path", "../outside.txt"}); err == nil {
		t.Fatal("expected workspace traversal to fail")
	}

	_, workspaceID, err := resolveWorkspace(root)
	if err != nil {
		t.Fatalf("resolve workspace: %v", err)
	}
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	hits, err := store.SearchArtifacts(context.Background(), workspaceID, "large.txt", 10)
	if err != nil {
		t.Fatalf("search after rejected captures: %v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("rejected captures left Artifact refs: %+v", hits)
	}
}

func TestArtifactCLIReadIsBoundedAndWorkspaceScoped(t *testing.T) {
	base := t.TempDir()
	workspaceA := filepath.Join(base, "workspace-a")
	workspaceB := filepath.Join(base, "workspace-b")
	if err := os.MkdirAll(workspaceA, 0o700); err != nil {
		t.Fatalf("create workspace A: %v", err)
	}
	if err := os.MkdirAll(workspaceB, 0o700); err != nil {
		t.Fatalf("create workspace B: %v", err)
	}
	dbPath := filepath.Join(base, "loom.db")
	payload := "bounded artifact payload"
	if err := os.WriteFile(filepath.Join(workspaceA, "result.txt"), []byte(payload), 0o600); err != nil {
		t.Fatalf("write source file: %v", err)
	}
	if err := cmdArtifact([]string{"capture", "-db", dbPath, "-workdir", workspaceA, "-path", "result.txt"}); err != nil {
		t.Fatalf("capture artifact: %v", err)
	}
	_, workspaceID, err := resolveWorkspace(workspaceA)
	if err != nil {
		t.Fatalf("resolve workspace A: %v", err)
	}
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	hits, err := store.SearchArtifacts(context.Background(), workspaceID, "result.txt", 10)
	if err != nil {
		t.Fatalf("search artifact: %v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("artifact hits = %d, want 1", len(hits))
	}
	refID := hits[0].Ref.ID
	if err := store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	if err := cmdArtifact([]string{"read", "-db", dbPath, "-workdir", workspaceA, "-ref", refID, "-max-bytes", "3"}); err == nil {
		t.Fatal("expected read larger than explicit limit to fail")
	}

	if err := cmdArtifact([]string{"read", "-db", dbPath, "-workdir", workspaceB, "-ref", refID}); err == nil {
		t.Fatal("expected cross-workspace read to fail")
	}

	oldStdout := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("create stdout pipe: %v", err)
	}
	os.Stdout = writer
	readErr := cmdArtifact([]string{"read", "-db", dbPath, "-workdir", workspaceA, "-ref", refID, "-max-bytes", "1024"})
	if err := writer.Close(); err != nil {
		t.Fatalf("close stdout writer: %v", err)
	}
	os.Stdout = oldStdout
	output, pipeErr := io.ReadAll(reader)
	if err := reader.Close(); err != nil {
		t.Fatalf("close stdout reader: %v", err)
	}
	if pipeErr != nil {
		t.Fatalf("read captured stdout: %v", pipeErr)
	}
	if readErr != nil {
		t.Fatalf("read artifact through CLI: %v", readErr)
	}
	if string(output) != payload {
		t.Fatalf("CLI read payload = %q, want %q", string(output), payload)
	}
}

func TestArtifactCLIPurgeDefaultsToDryRunAndDeletesOnlyTargetWorkspace(t *testing.T) {
	base := t.TempDir()
	workspaceA := filepath.Join(base, "workspace-a")
	workspaceB := filepath.Join(base, "workspace-b")
	for _, root := range []string{workspaceA, workspaceB} {
		if err := os.MkdirAll(root, 0o700); err != nil {
			t.Fatalf("create workspace %s: %v", root, err)
		}
		if err := os.WriteFile(filepath.Join(root, "same.txt"), []byte("same artifact payload"), 0o600); err != nil {
			t.Fatalf("write source file in %s: %v", root, err)
		}
	}
	dbPath := filepath.Join(base, "loom.db")
	for _, root := range []string{workspaceA, workspaceB} {
		if err := cmdArtifact([]string{"capture", "-db", dbPath, "-workdir", root, "-path", "same.txt"}); err != nil {
			t.Fatalf("capture artifact in %s: %v", root, err)
		}
	}
	_, workspaceAID, err := resolveWorkspace(workspaceA)
	if err != nil {
		t.Fatalf("resolve workspace A: %v", err)
	}
	_, workspaceBID, err := resolveWorkspace(workspaceB)
	if err != nil {
		t.Fatalf("resolve workspace B: %v", err)
	}
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	hitsA, err := store.SearchArtifacts(context.Background(), workspaceAID, "same.txt", 10)
	if err != nil {
		t.Fatalf("search workspace A: %v", err)
	}
	hitsB, err := store.SearchArtifacts(context.Background(), workspaceBID, "same.txt", 10)
	if err != nil {
		t.Fatalf("search workspace B: %v", err)
	}
	if len(hitsA) != 1 || len(hitsB) != 1 {
		t.Fatalf("artifact refs A=%d B=%d, want one each", len(hitsA), len(hitsB))
	}
	refA, refB := hitsA[0].Ref.ID, hitsB[0].Ref.ID
	if _, _, err := store.ReadArtifact(context.Background(), workspaceAID, refA, 1024); err != nil {
		t.Fatalf("read workspace A before purge: %v", err)
	}
	if _, _, err := store.ReadArtifact(context.Background(), workspaceBID, refB, 1024); err != nil {
		t.Fatalf("read workspace B before purge: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	if err := cmdMemoryPurgeWorkspace([]string{"-db", dbPath, "-workdir", workspaceA}); err != nil {
		t.Fatalf("dry-run workspace purge: %v", err)
	}
	store, err = sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("reopen store after dry-run: %v", err)
	}
	if _, _, err := store.ReadArtifact(context.Background(), workspaceAID, refA, 1024); err != nil {
		t.Fatalf("dry-run unexpectedly removed workspace A artifact: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close store after dry-run: %v", err)
	}

	if err := cmdMemoryPurgeWorkspace([]string{"-db", dbPath, "-workdir", workspaceA, "-apply"}); err != nil {
		t.Fatalf("apply workspace purge: %v", err)
	}
	store, err = sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("reopen store after apply: %v", err)
	}
	defer store.Close()
	if _, _, err := store.ReadArtifact(context.Background(), workspaceAID, refA, 1024); err == nil {
		t.Fatal("purged workspace A artifact remains readable")
	}
	if _, _, err := store.ReadArtifact(context.Background(), workspaceBID, refB, 1024); err != nil {
		t.Fatalf("workspace B artifact was affected by workspace A purge: %v", err)
	}
}

func TestArtifactCLIAcceptanceAuditIsReadOnlyAndWorkspaceScoped(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "loom.db")
	if err := os.MkdirAll(filepath.Join(root, ".loom"), 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	oldStdout := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = writer
	auditErr := cmdArtifact([]string{"audit-acceptances", "-db", dbPath, "-workdir", root})
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	os.Stdout = oldStdout
	output, readErr := io.ReadAll(reader)
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if readErr != nil {
		t.Fatal(readErr)
	}
	if auditErr != nil {
		t.Fatalf("read-only acceptance audit: %v", auditErr)
	}
	if strings.TrimSpace(string(output)) != "[]" {
		t.Fatalf("empty audit output = %q, want []", output)
	}

	missingDB := filepath.Join(root, "must-not-be-created.db")
	if err := cmdArtifact([]string{"audit-acceptances", "-db", missingDB, "-workdir", root}); err == nil {
		t.Fatal("audit should reject a missing database")
	}
	if _, err := os.Stat(missingDB); !os.IsNotExist(err) {
		t.Fatalf("read-only audit created missing database: %v", err)
	}
}
