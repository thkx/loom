package sqlite

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func openTokenBudgetStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "token-budget.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.DB.Close() })
	return s
}

func TestTokenBudgetReservationIsDurableAndIdempotent(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "durable.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ConfigureTokenBudget(ctx, "provider", 1000); err != nil {
		t.Fatal(err)
	}
	if err := s.ReserveTokenBudget(ctx, "provider", "call-1", 300); err != nil {
		t.Fatal(err)
	}
	if err := s.ReserveTokenBudget(ctx, "provider", "call-1", 300); err != nil {
		t.Fatalf("same reservation retry: %v", err)
	}
	if err := s.DB.Close(); err != nil {
		t.Fatal(err)
	}

	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.DB.Close()
	snap, err := s.TokenBudget(ctx, "provider")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Limit != 1000 || snap.Spent != 0 || snap.Reserved != 300 || snap.Remaining() != 700 {
		t.Fatalf("unexpected recovered budget: %+v", snap)
	}
	actual := int64(180)
	if err := s.SettleTokenBudget(ctx, "call-1", &actual); err != nil {
		t.Fatal(err)
	}
	if err := s.SettleTokenBudget(ctx, "call-1", &actual); err != nil {
		t.Fatalf("same settlement retry: %v", err)
	}
	snap, err = s.TokenBudget(ctx, "provider")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Spent != 180 || snap.Reserved != 0 || snap.Remaining() != 820 {
		t.Fatalf("unexpected settled budget: %+v", snap)
	}
}

func TestTokenBudgetConcurrentReservationsCannotExceedLimit(t *testing.T) {
	ctx := context.Background()
	s := openTokenBudgetStore(t)
	if err := s.ConfigureTokenBudget(ctx, "shared", 1000); err != nil {
		t.Fatal(err)
	}
	var accepted atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			err := s.ReserveTokenBudget(ctx, "shared", string(rune('a'+i)), 100)
			if err == nil {
				accepted.Add(1)
			} else if !errors.Is(err, ErrTokenBudgetExceeded) {
				t.Errorf("unexpected reserve error: %v", err)
			}
		}(i)
	}
	wg.Wait()
	if got := accepted.Load(); got != 10 {
		t.Fatalf("accepted %d reservations, want exactly 10", got)
	}
	snap, err := s.TokenBudget(ctx, "shared")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Reserved != 1000 || snap.Remaining() != 0 {
		t.Fatalf("budget oversubscribed: %+v", snap)
	}
}

func TestTokenBudgetUnknownOutcomeBlocksFurtherCallsUntilReconciled(t *testing.T) {
	ctx := context.Background()
	s := openTokenBudgetStore(t)
	if err := s.ConfigureTokenBudget(ctx, "guarded", 500); err != nil {
		t.Fatal(err)
	}
	if err := s.ReserveTokenBudget(ctx, "guarded", "uncertain-call", 400); err != nil {
		t.Fatal(err)
	}
	if err := s.SettleTokenBudget(ctx, "uncertain-call", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.ReserveTokenBudget(ctx, "guarded", "uncertain-call", 400); !errors.Is(err, ErrTokenReservationConflict) {
		t.Fatalf("unknown reservation ID was reused for another provider attempt: %v", err)
	}
	if err := s.ReserveTokenBudget(ctx, "guarded", "next-call", 101); !errors.Is(err, ErrTokenBudgetExceeded) {
		t.Fatalf("unknown usage did not retain reservation: %v", err)
	}
	snap, err := s.TokenBudget(ctx, "guarded")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Unknown != 400 || snap.Reserved != 400 {
		t.Fatalf("unknown reservation not visible: %+v", snap)
	}
	actual := int64(250)
	if err := s.SettleTokenBudget(ctx, "uncertain-call", &actual); err != nil {
		t.Fatal(err)
	}
	if err := s.ReserveTokenBudget(ctx, "guarded", "next-call", 251); !errors.Is(err, ErrTokenBudgetExceeded) {
		t.Fatalf("expected 250 tokens spent and 250 remaining: %v", err)
	}
	if err := s.ReserveTokenBudget(ctx, "guarded", "last-call", 250); err != nil {
		t.Fatalf("remaining capacity should be reservable: %v", err)
	}
}

func TestActiveTokenBudgetReservationsExposesUnknownForReconciliation(t *testing.T) {
	ctx := context.Background()
	s := openTokenBudgetStore(t)
	if err := s.ConfigureTokenBudget(ctx, "provider", 1000); err != nil {
		t.Fatal(err)
	}
	if err := s.ReserveTokenBudget(ctx, "provider", "ambiguous-call", 1000); err != nil {
		t.Fatal(err)
	}
	if err := s.SettleTokenBudget(ctx, "ambiguous-call", nil); err != nil {
		t.Fatal(err)
	}

	reservations, err := s.ActiveTokenBudgetReservations(ctx, "provider")
	if err != nil {
		t.Fatal(err)
	}
	if len(reservations) != 1 {
		t.Fatalf("active reservations = %d, want 1: %+v", len(reservations), reservations)
	}
	got := reservations[0]
	if got.ID != "ambiguous-call" || got.Account != "provider" || got.Reserved != 1000 || got.Status != "unknown" || got.Actual != nil {
		t.Fatalf("unexpected unknown reservation: %+v", got)
	}

	actual := int64(320)
	if err := s.SettleTokenBudget(ctx, got.ID, &actual); err != nil {
		t.Fatal(err)
	}
	reservations, err = s.ActiveTokenBudgetReservations(ctx, "provider")
	if err != nil {
		t.Fatal(err)
	}
	if len(reservations) != 0 {
		t.Fatalf("settled reservation still holds capacity: %+v", reservations)
	}
}

func TestTokenBudgetRejectsConflictingReservationAndSettlement(t *testing.T) {
	ctx := context.Background()
	s := openTokenBudgetStore(t)
	if err := s.ConfigureTokenBudget(ctx, "strict", 100); err != nil {
		t.Fatal(err)
	}
	if err := s.ReserveTokenBudget(ctx, "strict", "same-id", 50); err != nil {
		t.Fatal(err)
	}
	if err := s.ReserveTokenBudget(ctx, "strict", "same-id", 51); !errors.Is(err, ErrTokenReservationConflict) {
		t.Fatalf("expected reservation identity conflict, got %v", err)
	}
	actual := int64(40)
	if err := s.SettleTokenBudget(ctx, "same-id", &actual); err != nil {
		t.Fatal(err)
	}
	other := int64(41)
	if err := s.SettleTokenBudget(ctx, "same-id", &other); !errors.Is(err, ErrTokenSettlementConflict) {
		t.Fatalf("expected settlement conflict, got %v", err)
	}
	if err := s.ReserveTokenBudget(ctx, "strict", "same-id", 50); !errors.Is(err, ErrTokenReservationConflict) {
		t.Fatalf("settled reservation ID was reused: %v", err)
	}
	if err := s.ReserveTokenBudget(ctx, "strict", "release-id", 20); err != nil {
		t.Fatal(err)
	}
	if err := s.ReleaseTokenBudget(ctx, "release-id"); err != nil {
		t.Fatal(err)
	}
	if err := s.ReserveTokenBudget(ctx, "strict", "release-id", 20); !errors.Is(err, ErrTokenReservationConflict) {
		t.Fatalf("released reservation ID was reused: %v", err)
	}
}

func TestEnsureTokenBudgetDoesNotOverwriteExistingLimit(t *testing.T) {
	ctx := context.Background()
	s := openTokenBudgetStore(t)
	if err := s.EnsureTokenBudget(ctx, "provider", 10_000_000); err != nil {
		t.Fatal(err)
	}
	if err := s.ConfigureTokenBudget(ctx, "provider", 2_000_000); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureTokenBudget(ctx, "provider", 10_000_000); err != nil {
		t.Fatal(err)
	}
	snapshot, err := s.TokenBudget(ctx, "provider")
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Limit != 2_000_000 {
		t.Fatalf("startup ensure overwrote configured limit: got %d", snapshot.Limit)
	}
}

func TestTokenBudgetRecordsUsageAboveReservationAndBlocksNextCall(t *testing.T) {
	ctx := context.Background()
	s := openTokenBudgetStore(t)
	if err := s.EnsureTokenBudget(ctx, "provider", 100); err != nil {
		t.Fatal(err)
	}
	if err := s.ReserveTokenBudget(ctx, "provider", "call-overrun", 100); err != nil {
		t.Fatal(err)
	}
	actual := int64(125)
	if err := s.SettleTokenBudget(ctx, "call-overrun", &actual); err != nil {
		t.Fatal(err)
	}
	snapshot, err := s.TokenBudget(ctx, "provider")
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Spent != 125 || snapshot.Remaining() != 0 {
		t.Fatalf("provider overrun was not fully recorded: %+v", snapshot)
	}
	if err := s.ReserveTokenBudget(ctx, "provider", "next-call", 1); !errors.Is(err, ErrTokenBudgetExceeded) {
		t.Fatalf("expected overrun to block subsequent call, got %v", err)
	}
}

func TestTokenBudgetArithmeticRejectsOverflow(t *testing.T) {
	ctx := context.Background()
	s := openTokenBudgetStore(t)
	if err := s.ConfigureTokenBudget(ctx, "max", math.MaxInt64); err != nil {
		t.Fatal(err)
	}
	if err := s.ReserveTokenBudget(ctx, "max", "large", math.MaxInt64-10); err != nil {
		t.Fatal(err)
	}
	if err := s.ReserveTokenBudget(ctx, "max", "tail", 10); err != nil {
		t.Fatal(err)
	}

	largeActual := int64(math.MaxInt64 - 5)
	if err := s.SettleTokenBudget(ctx, "large", &largeActual); err != nil {
		t.Fatal(err)
	}
	tailActual := int64(10)
	if err := s.SettleTokenBudget(ctx, "tail", &tailActual); err == nil {
		t.Fatal("settlement overflow unexpectedly succeeded")
	}
	snapshot, err := s.TokenBudget(ctx, "max")
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Spent != math.MaxInt64-5 || snapshot.Reserved != 10 || snapshot.Remaining() != 0 {
		t.Fatalf("overflow changed durable accounting: %+v", snapshot)
	}
	if err := s.ConfigureTokenBudget(ctx, "max", math.MaxInt64); err == nil {
		t.Fatal("configuration accepted spent + held usage above MaxInt64 budget")
	}
	if err := s.ReserveTokenBudget(ctx, "max", "extra", 1); !errors.Is(err, ErrTokenBudgetExceeded) {
		t.Fatalf("reservation with overflowing held total = %v, want budget exceeded", err)
	}
}

func TestTokenBudgetSnapshotRemainingDoesNotOverflow(t *testing.T) {
	snapshot := TokenBudgetSnapshot{Limit: math.MaxInt64, Spent: math.MaxInt64 - 2, Reserved: 10}
	if got := snapshot.Remaining(); got != 0 {
		t.Fatalf("Remaining() = %d, want 0", got)
	}
}

func TestConfigureTokenBudgetWithAuditRollsBackOnAuditFailure(t *testing.T) {
	ctx := context.Background()
	s := openTokenBudgetStore(t)
	if err := s.EnsureTokenBudget(ctx, "provider", 100); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`CREATE TRIGGER reject_budget_audit BEFORE INSERT ON token_budget_audit BEGIN SELECT RAISE(ABORT, 'audit unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.ConfigureTokenBudgetWithAudit(ctx, "provider", 200, TokenBudgetOperatorActor); err == nil {
		t.Fatal("expected audit failure")
	}
	snapshot, err := s.TokenBudget(ctx, "provider")
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Limit != 100 {
		t.Fatalf("budget limit changed despite audit rollback: %+v", snapshot)
	}
	entries, err := s.RecentTokenBudgetAudit(ctx, "provider", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("audit unexpectedly committed: %+v", entries)
	}
}

func TestReconcileTokenBudgetWithAuditRollsBackOnAuditFailure(t *testing.T) {
	ctx := context.Background()
	s := openTokenBudgetStore(t)
	if err := s.EnsureTokenBudget(ctx, "provider", 100); err != nil {
		t.Fatal(err)
	}
	if err := s.ReserveTokenBudget(ctx, "provider", "unknown-call", 80); err != nil {
		t.Fatal(err)
	}
	if err := s.SettleTokenBudget(ctx, "unknown-call", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`CREATE TRIGGER reject_budget_audit BEFORE INSERT ON token_budget_audit BEGIN SELECT RAISE(ABORT, 'audit unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.ReconcileTokenBudgetWithAudit(ctx, "unknown-call", "provider", 30, TokenBudgetOperatorActor); err == nil {
		t.Fatal("expected audit failure")
	}
	snapshot, err := s.TokenBudget(ctx, "provider")
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Spent != 0 || snapshot.Unknown != 80 || snapshot.Reserved != 80 {
		t.Fatalf("reservation/account changed despite audit rollback: %+v", snapshot)
	}
	entries, err := s.RecentTokenBudgetAudit(ctx, "provider", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("audit unexpectedly committed: %+v", entries)
	}
}

func TestReconcileReservedTokenBudgetWithAudit(t *testing.T) {
	s := openTokenBudgetStore(t)
	ctx := context.Background()
	if err := s.EnsureTokenBudget(ctx, "provider", 100); err != nil {
		t.Fatal(err)
	}
	if err := s.ReserveTokenBudget(ctx, "provider", "orphaned-reservation", 80); err != nil {
		t.Fatal(err)
	}
	if err := s.ReconcileTokenBudgetWithAudit(ctx, "orphaned-reservation", "provider", 0, TokenBudgetOperatorActor); err != nil {
		t.Fatalf("reconcile confirmed-not-sent reservation: %v", err)
	}
	snapshot, err := s.TokenBudget(ctx, "provider")
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Spent != 0 || snapshot.Reserved != 0 || snapshot.Unknown != 0 || snapshot.Remaining() != 100 {
		t.Fatalf("unexpected budget after zero-usage reconciliation: %+v", snapshot)
	}
	entries, err := s.RecentTokenBudgetAudit(ctx, "provider", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Action != "budget.reconcile" || entries[0].Subject != "orphaned-reservation" ||
		!strings.Contains(entries[0].Details, `"previous_status":"reserved"`) {
		t.Fatalf("reconciliation was not audited with its prior state: %+v", entries)
	}
}
