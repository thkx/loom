package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/eventlog"
)

func TestSearchEventsReturnsRawEvidenceWithinWorkspace(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "memory.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("job-a", "inspect project A", "workspace-a", "/work/a"); err != nil {
		t.Fatalf("create job A: %v", err)
	}
	if err := store.JobStart("job-b", "inspect project B", "workspace-b", "/work/b"); err != nil {
		t.Fatalf("create job B: %v", err)
	}
	rawA := `{"text":"项目记忆检索与 PostgreSQL 连接池分析"}`
	rawB := `{"text":"SQLite 数据库备份与恢复"}`
	if err := store.AppendEvent(eventlog.Row{
		ID: "event-a", SessionID: "job-a:inspect", Seq: 0, Kind: "tool_call",
		Time: time.Unix(100, 0), Payload: []byte(rawA),
	}); err != nil {
		t.Fatalf("append event A: %v", err)
	}
	if err := store.AppendEvent(eventlog.Row{
		ID: "event-b", SessionID: "job-b:inspect", Seq: 0, Kind: "tool_call",
		Time: time.Unix(101, 0), Payload: []byte(rawB),
	}); err != nil {
		t.Fatalf("append event B: %v", err)
	}

	hits, err := store.SearchEvents(context.Background(), "workspace-a", "记忆检索", 10)
	if err != nil {
		t.Fatalf("search workspace A: %v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("expected one workspace A result, got %d: %+v", len(hits), hits)
	}
	if hits[0].JobID != "job-a" || hits[0].Event.ID != "event-a" || hits[0].Event.SessionID != "job-a:inspect" {
		t.Fatalf("unexpected source provenance: %+v", hits[0])
	}
	if string(hits[0].Event.Payload) != rawA {
		t.Fatalf("search must return original raw payload, got %s", hits[0].Event.Payload)
	}

	other, err := store.SearchEvents(context.Background(), "workspace-b", "记忆检索", 10)
	if err != nil {
		t.Fatalf("search workspace B: %v", err)
	}
	if len(other) != 0 {
		t.Fatalf("workspace B must not see workspace A evidence: %+v", other)
	}

	short, err := store.SearchEvents(context.Background(), "workspace-b", "备份", 10)
	if err != nil {
		t.Fatalf("short query fallback: %v", err)
	}
	if len(short) != 1 || short[0].Event.ID != "event-b" {
		t.Fatalf("expected short-query fallback to find event B, got %+v", short)
	}
}

func TestSearchEventsCanRebuildIndexFromRawEvents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rebuild.db")
	store, err := Open(path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err := store.JobStart("job-rebuild", "rebuild index", "workspace-rebuild", "/work/rebuild"); err != nil {
		t.Fatalf("create job: %v", err)
	}
	if err := store.AppendEvent(eventlog.Row{
		ID: "event-rebuild", SessionID: "job-rebuild:step", Seq: 0, Kind: "tool_call",
		Time: time.Now(), Payload: []byte(`{"text":"rebuildable raw evidence"}`),
	}); err != nil {
		t.Fatalf("append raw event: %v", err)
	}
	if _, err := store.DB.Exec("DROP TRIGGER session_events_fts_ai"); err != nil {
		t.Fatalf("drop FTS trigger: %v", err)
	}
	if _, err := store.DB.Exec("DROP TABLE session_events_fts"); err != nil {
		t.Fatalf("drop derived index: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	rebuilt, err := Open(path)
	if err != nil {
		t.Fatalf("reopen store and rebuild FTS: %v", err)
	}
	defer rebuilt.Close()
	hits, err := rebuilt.SearchEvents(context.Background(), "workspace-rebuild", "rebuildable", 10)
	if err != nil {
		t.Fatalf("search rebuilt index: %v", err)
	}
	if len(hits) != 1 || hits[0].Event.ID != "event-rebuild" {
		t.Fatalf("expected raw event to be indexed after rebuild, got %+v", hits)
	}
}
