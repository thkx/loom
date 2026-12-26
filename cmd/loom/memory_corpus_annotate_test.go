package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMemoryCorpusAnnotateCreatesPrivateOfflinePage(t *testing.T) {
	root := t.TempDir()
	worksheetPath := filepath.Join(root, "worksheet.json")
	manifestPath := filepath.Join(root, "manifest.json")
	outPath := filepath.Join(root, "annotate.html")
	worksheet := "{\"version\":1,\"workspace_alias\":\"workspace-a\",\"queries\":[{\"query_alias\":\"query-a\",\"query_seed\":\"find the build decision\",\"category\":\"literal\",\"split\":\"development\",\"candidates\":[{\"evidence_alias\":\"event-a\",\"kind\":\"session_event\",\"candidate_relation\":\"exact\",\"excerpt\":\"safe evidence <script>alert(1)</script>\"}]}]}"
	manifest := "{\"version\":1,\"workspace_alias\":\"workspace-a\"}"
	if err := os.WriteFile(worksheetPath, []byte(worksheet), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cmdMemoryCorpusAnnotate([]string{"-worksheet", worksheetPath, "-manifest", manifestPath, "-out", outPath}); err != nil {
		t.Fatalf("generate page: %v", err)
	}
	info, err := os.Stat(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("HTML mode=%04o, want 0600", got)
	}
	page, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	content := string(page)
	if strings.Contains(content, "<script>alert(1)</script>") ||
		!strings.Contains(content, "\\u003cscript\\u003ealert(1)\\u003c/script\\u003e") {
		t.Fatal("untrusted excerpt was not JSON escaped")
	}
	if strings.Contains(content, "\"workspace_id\"") || strings.Contains(content, "manifest.json") {
		t.Fatal("private manifest fields leaked into the page")
	}
	if !strings.Contains(content, "setTimeout(()=>URL.revokeObjectURL(url),1000)") {\n\t\tt.Fatal("download URL is revoked before the browser has time to consume it")\n\t}\n\tif strings.Contains(content, "https://") || strings.Contains(content, "http://") {
		t.Fatal("offline page unexpectedly references network URLs")
	}
	if err := cmdMemoryCorpusAnnotate([]string{"-worksheet", worksheetPath, "-manifest", manifestPath, "-out", outPath}); err == nil {
		t.Fatal("existing output must not be overwritten")
	}
}

func TestMemoryCorpusAnnotateRejectsMismatchedManifest(t *testing.T) {
	root := t.TempDir()
	worksheetPath := filepath.Join(root, "worksheet.json")
	manifestPath := filepath.Join(root, "manifest.json")
	outPath := filepath.Join(root, "annotate.html")
	worksheet := "{\"version\":1,\"workspace_alias\":\"workspace-a\",\"queries\":[{\"query_alias\":\"q\",\"query_seed\":\"x\",\"candidates\":[{\"evidence_alias\":\"e\",\"kind\":\"session_event\",\"excerpt\":\"x\"}]}]}"
	manifest := "{\"version\":1,\"workspace_alias\":\"workspace-b\"}"
	if err := os.WriteFile(worksheetPath, []byte(worksheet), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cmdMemoryCorpusAnnotate([]string{"-worksheet", worksheetPath, "-manifest", manifestPath, "-out", outPath}); err == nil {
		t.Fatal("expected mismatched manifest rejection")
	}
	if _, err := os.Stat(outPath); !os.IsNotExist(err) {
		t.Fatalf("page should not exist: %v", err)
	}
}
