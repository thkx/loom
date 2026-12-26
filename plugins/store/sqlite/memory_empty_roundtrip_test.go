package sqlite

import (
	"bytes"
	"context"
	"testing"
)

func TestEmptyWorkspaceMemoryExportImportRoundTrip(t *testing.T) {
	ctx := context.Background()

	source, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open source store: %v", err)
	}
	defer source.Close()

	var first bytes.Buffer
	exported, err := source.ExportWorkspace(ctx, "source-workspace", "/source/workspace", &first)
	if err != nil {
		t.Fatalf("export empty workspace: %v", err)
	}
	if exported != (ExportSummary{}) {
		t.Fatalf("empty export summary = %+v, want zero records", exported)
	}

	firstArchive, err := validateMemoryExport(bytes.NewReader(first.Bytes()))
	if err != nil {
		t.Fatalf("validate empty export: %v", err)
	}
	if firstArchive.Header.WorkspaceID != "source-workspace" ||
		firstArchive.Header.Version != 3 ||
		firstArchive.Summary != (ExportSummary{}) {
		t.Fatalf("unexpected empty export archive: header=%+v summary=%+v",
			firstArchive.Header, firstArchive.Summary)
	}

	destination, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open destination store: %v", err)
	}
	defer destination.Close()

	imported, err := destination.ImportWorkspace(ctx, bytes.NewReader(first.Bytes()),
		"destination-workspace", "/destination/workspace")
	if err != nil {
		t.Fatalf("import empty workspace: %v", err)
	}
	if imported != (ExportSummary{}) {
		t.Fatalf("empty import summary = %+v, want zero records", imported)
	}

	var second bytes.Buffer
	reexported, err := destination.ExportWorkspace(ctx,
		"destination-workspace", "/destination/workspace", &second)
	if err != nil {
		t.Fatalf("re-export empty destination: %v", err)
	}
	if reexported != (ExportSummary{}) {
		t.Fatalf("empty re-export summary = %+v, want zero records", reexported)
	}

	secondArchive, err := validateMemoryExport(bytes.NewReader(second.Bytes()))
	if err != nil {
		t.Fatalf("validate empty re-export: %v", err)
	}
	if secondArchive.Header.WorkspaceID != "destination-workspace" ||
		secondArchive.Header.WorkspacePath != "/destination/workspace" ||
		secondArchive.Header.Version != 3 ||
		secondArchive.Summary != (ExportSummary{}) {
		t.Fatalf("unexpected empty re-export archive: header=%+v summary=%+v",
			secondArchive.Header, secondArchive.Summary)
	}

	records, err := collectMemoryExportRecords(second.Bytes())
	if err != nil {
		t.Fatalf("collect empty re-export records: %v", err)
	}
	if len(records) != 0 {
		t.Fatalf("empty workspace produced %d data records, want zero", len(records))
	}
}
