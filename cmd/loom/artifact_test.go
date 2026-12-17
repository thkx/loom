package main

import (
	"context"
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
	if workspacePath != root {
		t.Fatalf("workspace path = %q, want %q", workspacePath, root)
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
