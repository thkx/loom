package loop

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/kernel/trace"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestJobTraceIdentityIsInheritedAndResumedAsNewRoot(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "trace-resume.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	if err := store.JobStart("child-job", "child task", "", ""); err != nil {
		t.Fatal(err)
	}
	app := &App{Store: store}

	parentCtx, parentSpan := trace.Start(context.Background(), "parent")
	childCtx, childSpan, err := app.startJobTrace(parentCtx, "child-job", "child", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := trace.TraceID(childCtx); got != parentSpan.TraceID {
		t.Fatalf("child TraceID = %q, want parent TraceID %q", got, parentSpan.TraceID)
	}
	if childSpan.ParentSpanID != parentSpan.SpanID {
		t.Fatalf("child ParentSpanID = %q, want %q", childSpan.ParentSpanID, parentSpan.SpanID)
	}
	childSpan.End(nil)
	parentSpan.End(nil)

	// Simulate a process restart: resume must recover the identity from SQLite,
	// not from the previous process's in-memory context.
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	app.Store = reopened

	resumeCtx, resumeSpan, err := app.startJobTrace(context.Background(), "child-job", "child.resume", true)
	if err != nil {
		t.Fatal(err)
	}
	if got := trace.TraceID(resumeCtx); got != childSpan.TraceID {
		t.Fatalf("resumed TraceID = %q, want original %q", got, childSpan.TraceID)
	}
	if resumeSpan.ParentSpanID != "" {
		t.Fatalf("resumed span must be a new root, got parent %q", resumeSpan.ParentSpanID)
	}
	if resumeSpan.SpanID == childSpan.SpanID {
		t.Fatal("resume must create a new SpanID")
	}
	resumeSpan.End(nil)
}

func TestEventLogKeepsTraceAcrossResumeWithNewSpan(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "event-trace-resume.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.JobStart("event-trace-job", "trace event resume", "", ""); err != nil {
		t.Fatal(err)
	}
	app := &App{Store: store}
	firstCtx, firstRoot, err := app.startJobTrace(context.Background(), "event-trace-job", "job.first", false)
	if err != nil {
		t.Fatal(err)
	}
	firstCtx, firstAgent := trace.Start(firstCtx, "session.first")
	logger := eventlog.New(eventlog.StoreAdapter{Backend: store}, "event-trace-job")
	if err := logger.LogStepBoundary(firstCtx, 0); err != nil {
		t.Fatal(err)
	}
	firstAgent.End(nil)
	firstRoot.End(nil)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	app.Store = reopened
	resumeCtx, resumeRoot, err := app.startJobTrace(context.Background(), "event-trace-job", "job.resume", true)
	if err != nil {
		t.Fatal(err)
	}
	defer resumeRoot.End(nil)
	resumeCtx, resumeAgent := trace.Start(resumeCtx, "session.resume")
	defer resumeAgent.End(nil)
	resumedLogger := eventlog.New(eventlog.StoreAdapter{Backend: reopened}, "event-trace-job")
	if err := resumedLogger.LogStepBoundary(resumeCtx, 1); err != nil {
		t.Fatal(err)
	}

	events, err := (eventlog.StoreAdapter{Backend: reopened}).Load(context.Background(), "event-trace-job")
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("got %d events, want 2", len(events))
	}
	if events[0].TraceID == "" || events[0].TraceID != events[1].TraceID {
		t.Fatalf("TraceID did not survive resume: first=%q resumed=%q", events[0].TraceID, events[1].TraceID)
	}
	if events[0].SpanID == "" || events[1].SpanID == "" || events[0].SpanID == events[1].SpanID {
		t.Fatalf("resume should create a new SpanID: first=%q resumed=%q", events[0].SpanID, events[1].SpanID)
	}
}

func TestLegacyResumeDoesNotInheritCallerTrace(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.JobStart("legacy-job", "legacy task", "", ""); err != nil {
		t.Fatal(err)
	}
	app := &App{Store: store}
	callerCtx, callerSpan := trace.Start(context.Background(), "unrelated caller")
	defer callerSpan.End(nil)

	resumeCtx, resumeSpan, err := app.startJobTrace(callerCtx, "legacy-job", "legacy.resume", true)
	if err != nil {
		t.Fatal(err)
	}
	defer resumeSpan.End(nil)
	if got := trace.TraceID(resumeCtx); got == callerSpan.TraceID {
		t.Fatalf("legacy resume inherited unrelated caller TraceID %q", got)
	}
	if resumeSpan.ParentSpanID != "" {
		t.Fatalf("legacy resume must be a new root, got parent %q", resumeSpan.ParentSpanID)
	}
}

type traceFailingStore struct {
	*sqlite.Store
}

func (s traceFailingStore) GetOrCreateJobTraceID(string, string) (string, error) {
	return "", errors.New("trace storage unavailable")
}

func TestResumeFinalizesJobWhenTraceIdentityCannotBePersisted(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.JobStart("trace-fail-job", "resume with trace storage failure", "", ""); err != nil {
		t.Fatal(err)
	}

	app := &App{Store: traceFailingStore{Store: store}}
	if _, err := app.Resume(context.Background(), "trace-fail-job"); err == nil {
		t.Fatal("expected Resume to fail when TraceID persistence is unavailable")
	}
	status, err := store.JobStatus("trace-fail-job")
	if err != nil {
		t.Fatal(err)
	}
	if status != "failed" {
		t.Fatalf("Job status after trace persistence failure=%q, want failed", status)
	}
}
