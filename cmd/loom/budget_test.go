package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestBudgetCLIShowSetAndReconcileUnknown(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "loom.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open setup store: %v", err)
	}
	ctx := context.Background()
	if err := store.EnsureTokenBudget(ctx, defaultTokenBudgetAccount, 100); err != nil {
		t.Fatalf("ensure budget: %v", err)
	}
	if err := store.ReserveTokenBudget(ctx, defaultTokenBudgetAccount, "reservation-unknown", 80); err != nil {
		t.Fatalf("reserve budget: %v", err)
	}
	if err := store.SettleTokenBudget(ctx, "reservation-unknown", nil); err != nil {
		t.Fatalf("mark reservation unknown: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close setup store: %v", err)
	}

	var output bytes.Buffer
	if err := cmdBudgetWithOutput([]string{"show", "-db", dbPath}, &output); err != nil {
		t.Fatalf("show budget: %v", err)
	}
	if !strings.Contains(output.String(), `"Unknown": 80`) || !strings.Contains(output.String(), "reservation-unknown") {
		t.Fatalf("budget report omitted unknown reservation: %s", output.String())
	}

	if err := cmdBudgetWithOutput([]string{"set", "-db", dbPath, "-limit", "70"}, &output); err == nil {
		t.Fatal("expected limit below held reservation to be rejected")
	}
	if err := cmdBudgetWithOutput([]string{"set", "-db", dbPath, "-limit", "120"}, &output); err != nil {
		t.Fatalf("increase budget limit: %v", err)
	}

	if err := cmdBudgetWithOutput([]string{"reconcile", "-db", dbPath, "-reservation", "reservation-unknown", "-actual-tokens", "95"}, &output); err != nil {
		t.Fatalf("reconcile unknown reservation: %v", err)
	}
	store, err = sqlite.OpenReadOnly(dbPath)
	if err != nil {
		t.Fatalf("open result store read-only: %v", err)
	}
	snapshot, err := store.TokenBudget(ctx, defaultTokenBudgetAccount)
	if err != nil {
		t.Fatalf("read reconciled budget: %v", err)
	}
	if snapshot.Spent != 95 || snapshot.Unknown != 0 || snapshot.Remaining() != 25 {
		t.Fatalf("unexpected reconciled snapshot: %+v remaining=%d", snapshot, snapshot.Remaining())
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close result store: %v", err)
	}
}

func TestBudgetCLIReconcileRequiresStoppedConfirmationForReservedAndRejectsInvalidInputs(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "loom.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open setup store: %v", err)
	}
	ctx := context.Background()
	if err := store.EnsureTokenBudget(ctx, defaultTokenBudgetAccount, 100); err != nil {
		t.Fatalf("ensure budget: %v", err)
	}
	if err := store.ReserveTokenBudget(ctx, defaultTokenBudgetAccount, "reservation-active", 50); err != nil {
		t.Fatalf("reserve budget: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close setup store: %v", err)
	}
	args := []string{"reconcile", "-db", dbPath, "-reservation", "reservation-active", "-actual-tokens", "10"}
	if err := cmdBudgetWithOutput(args, &bytes.Buffer{}); err == nil {
		t.Fatal("expected reserved reconciliation to require stopped-process confirmation")
	}
	args = append(args, "-confirm-stopped")
	if err := cmdBudgetWithOutput(args, &bytes.Buffer{}); err != nil {
		t.Fatalf("reconcile orphaned reservation after confirming process stopped: %v", err)
	}
	args = []string{"reconcile", "-db", dbPath, "-reservation", "reservation-active", "-actual-tokens", "-1", "-confirm-stopped"}
	if err := cmdBudgetWithOutput(args, &bytes.Buffer{}); err == nil {
		t.Fatal("expected negative actual usage to be rejected")
	}
}

func TestBudgetCLIShowDoesNotCreateMissingDatabase(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "missing.db")
	if err := cmdBudgetWithOutput([]string{"show", "-db", dbPath}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected show to reject a missing database")
	}
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatalf("show unexpectedly created database: stat err=%v", err)
	}
}

func TestBudgetCLISetAndReconcileDoNotCreateMissingDatabase(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "missing.db")
	for _, args := range [][]string{
		{"set", "-db", dbPath, "-limit", "100"},
		{"reconcile", "-db", dbPath, "-reservation", "missing", "-actual-tokens", "1"},
	} {
		if err := cmdBudgetWithOutput(args, &bytes.Buffer{}); err == nil {
			t.Fatalf("expected command %v to reject a missing database", args)
		}
	}
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatalf("budget mutation unexpectedly created database: stat err=%v", err)
	}
}

func TestBudgetCLIRecordsOperatorAudit(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "loom.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open setup store: %v", err)
	}
	if err := store.EnsureTokenBudget(context.Background(), defaultTokenBudgetAccount, 100); err != nil {
		t.Fatalf("ensure budget: %v", err)
	}
	if err := store.ReserveTokenBudget(context.Background(), defaultTokenBudgetAccount, "unknown-audit", 40); err != nil {
		t.Fatalf("reserve budget: %v", err)
	}
	if err := store.SettleTokenBudget(context.Background(), "unknown-audit", nil); err != nil {
		t.Fatalf("mark unknown: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close setup store: %v", err)
	}
	var output bytes.Buffer
	if err := cmdBudgetWithOutput([]string{"set", "-db", dbPath, "-limit", "120"}, &output); err != nil {
		t.Fatalf("set budget: %v", err)
	}
	if err := cmdBudgetWithOutput([]string{"reconcile", "-db", dbPath, "-reservation", "unknown-audit", "-actual-tokens", "35"}, &output); err != nil {
		t.Fatalf("reconcile budget: %v", err)
	}
	store, err = sqlite.OpenReadOnly(dbPath)
	if err != nil {
		t.Fatalf("open read-only store: %v", err)
	}
	entries, err := store.RecentTokenBudgetAudit(context.Background(), defaultTokenBudgetAccount, 20)
	if err != nil {
		t.Fatalf("read audit: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected two operator audit entries, got %+v", entries)
	}
	if entries[0].Action != "budget.reconcile" || entries[0].Subject != "unknown-audit" || !strings.Contains(entries[0].Details, "35") {
		t.Fatalf("unexpected reconciliation audit entry: %+v", entries[0])
	}
	if entries[1].Action != "budget.set" || !strings.Contains(entries[1].Details, "120") {
		t.Fatalf("unexpected budget update audit entry: %+v", entries[1])
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close read-only store: %v", err)
	}
}
