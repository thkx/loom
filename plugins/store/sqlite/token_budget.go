package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"
)

var (
	ErrTokenBudgetExceeded      = errors.New("token budget exceeded")
	ErrTokenReservationConflict = errors.New("token reservation identity conflict")
	ErrTokenSettlementConflict  = errors.New("token reservation settlement conflict")
)

type TokenBudgetSnapshot struct {
	Name     string
	Limit    int64
	Spent    int64
	Reserved int64
	Unknown  int64
}

func (s TokenBudgetSnapshot) Remaining() int64 {
	if s.Spent >= s.Limit {
		return 0
	}
	available := s.Limit - s.Spent
	if s.Reserved >= available {
		return 0
	}
	return available - s.Reserved
}

// ConfigureTokenBudget creates or updates a durable account. Lowering the limit
// below already-spent plus outstanding reservations is rejected.
func (s *Store) ConfigureTokenBudget(ctx context.Context, name string, limit int64) error {
	if name == "" || limit <= 0 {
		return fmt.Errorf("token budget name and positive limit are required")
	}
	now := time.Now().Unix()
	return withImmediateConnTx(ctx, s.DB, func(conn *sql.Conn) error {
		var spent, held int64
		err := conn.QueryRowContext(ctx, `SELECT spent_tokens FROM token_budget_accounts WHERE name=?`, name).Scan(&spent)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if err == sql.ErrNoRows {
			_, err = conn.ExecContext(ctx, `INSERT INTO token_budget_accounts(name,limit_tokens,spent_tokens,updated_at) VALUES(?,?,0,?)`, name, limit, now)
			return err
		}
		if err := conn.QueryRowContext(ctx, `SELECT COALESCE(SUM(reserved_tokens),0) FROM token_budget_reservations WHERE account=? AND status IN ('reserved','unknown')`, name).Scan(&held); err != nil {
			return err
		}
		if spent > limit || held > limit-spent {
			return fmt.Errorf("new token budget limit %d is below committed and held usage", limit)
		}
		_, err = conn.ExecContext(ctx, `UPDATE token_budget_accounts SET limit_tokens=?,updated_at=? WHERE name=?`, limit, now, name)
		return err
	})
}

// ReserveTokenBudget atomically reserves capacity before a provider request.
// Reusing an ID is idempotent only when account and reservation size match.
func (s *Store) ReserveTokenBudget(ctx context.Context, name, id string, tokens int64) error {
	if name == "" || id == "" || tokens <= 0 {
		return fmt.Errorf("account, reservation ID and positive token amount are required")
	}
	now := time.Now().Unix()
	return withImmediateConnTx(ctx, s.DB, func(conn *sql.Conn) error {
		var account, status string
		var reserved int64
		err := conn.QueryRowContext(ctx, `SELECT account,reserved_tokens,status FROM token_budget_reservations WHERE id=?`, id).Scan(&account, &reserved, &status)
		if err == nil {
			if account == name && reserved == tokens && status == "reserved" {
				return nil
			}
			return ErrTokenReservationConflict
		}
		if err != sql.ErrNoRows {
			return err
		}
		var limit, spent int64
		if err := conn.QueryRowContext(ctx, `SELECT limit_tokens,spent_tokens FROM token_budget_accounts WHERE name=?`, name).Scan(&limit, &spent); err != nil {
			if err == sql.ErrNoRows {
				return fmt.Errorf("token budget account %q is not configured", name)
			}
			return err
		}
		var held int64
		if err := conn.QueryRowContext(ctx, `SELECT COALESCE(SUM(reserved_tokens),0) FROM token_budget_reservations WHERE account=? AND status IN ('reserved','unknown')`, name).Scan(&held); err != nil {
			return err
		}
		if spent > limit || held > limit-spent {
			return fmt.Errorf("%w: account %s has no available capacity", ErrTokenBudgetExceeded, name)
		}
		available := limit - spent - held
		if tokens > available {
			return fmt.Errorf("%w: account %s has %d tokens available, requested %d", ErrTokenBudgetExceeded, name, available, tokens)
		}
		_, err = conn.ExecContext(ctx, `INSERT INTO token_budget_reservations(id,account,reserved_tokens,status,created_at,updated_at) VALUES(?,?,?,'reserved',?,?)`, id, name, tokens, now, now)
		return err
	})
}

// SettleTokenBudget settles a completed call using actual usage. A nil actual
// value records an unknown outcome and deliberately keeps the reservation held.
// An unknown outcome can later be reconciled by calling this with actual usage.
func (s *Store) SettleTokenBudget(ctx context.Context, id string, actual *int64) error {
	if id == "" {
		return fmt.Errorf("reservation ID is required")
	}
	if actual != nil && *actual < 0 {
		return fmt.Errorf("actual token usage cannot be negative")
	}
	now := time.Now().Unix()
	return withImmediateConnTx(ctx, s.DB, func(conn *sql.Conn) error {
		var account, status string
		var reserved, spent int64
		var prior sql.NullInt64
		if err := conn.QueryRowContext(ctx, `SELECT account,reserved_tokens,status,actual_tokens FROM token_budget_reservations WHERE id=?`, id).Scan(&account, &reserved, &status, &prior); err != nil {
			return err
		}
		if actual == nil {
			if status == "unknown" {
				return nil
			}
			if status != "reserved" {
				return ErrTokenSettlementConflict
			}
			_, err := conn.ExecContext(ctx, `UPDATE token_budget_reservations SET status='unknown',updated_at=? WHERE id=?`, now, id)
			return err
		}
		if status == "settled" {
			if prior.Valid && prior.Int64 == *actual {
				return nil
			}
			return ErrTokenSettlementConflict
		}
		if status != "reserved" && status != "unknown" {
			return ErrTokenSettlementConflict
		}
		if err := conn.QueryRowContext(ctx, `SELECT spent_tokens FROM token_budget_accounts WHERE name=?`, account).Scan(&spent); err != nil {
			return err
		}
		if *actual > math.MaxInt64-spent {
			return fmt.Errorf("settled token usage would overflow account total")
		}
		if _, err := conn.ExecContext(ctx, `UPDATE token_budget_reservations SET status='settled',actual_tokens=?,updated_at=? WHERE id=?`, *actual, now, id); err != nil {
			return err
		}
		_, err := conn.ExecContext(ctx, `UPDATE token_budget_accounts SET spent_tokens=spent_tokens+?,updated_at=? WHERE name=?`, *actual, now, account)
		return err
	})
}

// ReleaseTokenBudget is only for a provider call known not to have been sent or
// known to have incurred no usage. Ambiguous transport failures must be settled unknown.
func (s *Store) ReleaseTokenBudget(ctx context.Context, id string) error {
	if id == "" {
		return fmt.Errorf("reservation ID is required")
	}
	return withImmediateConnTx(ctx, s.DB, func(conn *sql.Conn) error {
		var status string
		if err := conn.QueryRowContext(ctx, `SELECT status FROM token_budget_reservations WHERE id=?`, id).Scan(&status); err != nil {
			return err
		}
		if status == "released" {
			return nil
		}
		if status != "reserved" {
			return ErrTokenSettlementConflict
		}
		_, err := conn.ExecContext(ctx, `UPDATE token_budget_reservations SET status='released',updated_at=? WHERE id=?`, time.Now().Unix(), id)
		return err
	})
}

func (s *Store) TokenBudget(ctx context.Context, name string) (TokenBudgetSnapshot, error) {
	var out TokenBudgetSnapshot
	out.Name = name
	err := s.DB.QueryRowContext(ctx, `SELECT limit_tokens,spent_tokens FROM token_budget_accounts WHERE name=?`, name).Scan(&out.Limit, &out.Spent)
	if err != nil {
		return out, err
	}
	err = s.DB.QueryRowContext(ctx, `SELECT COALESCE(SUM(reserved_tokens),0),COALESCE(SUM(CASE WHEN status='unknown' THEN reserved_tokens ELSE 0 END),0) FROM token_budget_reservations WHERE account=? AND status IN ('reserved','unknown')`, name).Scan(&out.Reserved, &out.Unknown)
	return out, err
}

// RemainingTokenBudget returns capacity after committed usage and all active
// reservations. The router reserves this entire amount for strict first-version
// enforcement because prompt-token estimates are not a hard upper bound.
type TokenBudgetReservation struct {
	ID        string
	Account   string
	Reserved  int64
	Actual    *int64
	Status    string
	CreatedAt int64
	UpdatedAt int64
}

// ActiveTokenBudgetReservations returns reservations that still hold capacity.
// It exposes IDs so an operator can reconcile unknown provider outcomes using
// SettleTokenBudget, or release a reservation only after proving no request was sent.
func (s *Store) ActiveTokenBudgetReservations(ctx context.Context, name string) ([]TokenBudgetReservation, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id,account,reserved_tokens,actual_tokens,status,created_at,updated_at
		FROM token_budget_reservations
		WHERE account=? AND status IN ('reserved','unknown')
		ORDER BY created_at,id`, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []TokenBudgetReservation
	for rows.Next() {
		var item TokenBudgetReservation
		var actual sql.NullInt64
		if err := rows.Scan(&item.ID, &item.Account, &item.Reserved, &actual, &item.Status, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		if actual.Valid {
			value := actual.Int64
			item.Actual = &value
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) RemainingTokenBudget(ctx context.Context, name string) (int64, error) {
	snapshot, err := s.TokenBudget(ctx, name)
	if err != nil {
		return 0, err
	}
	return snapshot.Remaining(), nil
}

// EnsureTokenBudget creates an account only when it does not exist. Startup
// uses this to establish a default without overwriting an operator-adjusted limit.
func (s *Store) EnsureTokenBudget(ctx context.Context, name string, limit int64) error {
	if name == "" || limit <= 0 {
		return fmt.Errorf("token budget name and positive limit are required")
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO token_budget_accounts(name,limit_tokens,spent_tokens,updated_at)
		VALUES(?,?,0,?) ON CONFLICT(name) DO NOTHING`, name, limit, time.Now().Unix())
	return err
}

// ConfigureTokenBudgetWithAudit changes the account limit and records the
// operator action in the same SQLite transaction.
func (s *Store) ConfigureTokenBudgetWithAudit(ctx context.Context, name string, limit int64, actor string) error {
	if name == "" || limit <= 0 || actor == "" {
		return fmt.Errorf("token budget name, positive limit and audit actor are required")
	}
	now := time.Now().Unix()
	return withImmediateConnTx(ctx, s.DB, func(conn *sql.Conn) error {
		var spent, held int64
		err := conn.QueryRowContext(ctx, `SELECT spent_tokens FROM token_budget_accounts WHERE name=?`, name).Scan(&spent)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if err == sql.ErrNoRows {
			if _, err := conn.ExecContext(ctx, `INSERT INTO token_budget_accounts(name,limit_tokens,spent_tokens,updated_at) VALUES(?,?,0,?)`, name, limit, now); err != nil {
				return err
			}
		} else {
			if err := conn.QueryRowContext(ctx, `SELECT COALESCE(SUM(reserved_tokens),0) FROM token_budget_reservations WHERE account=? AND status IN ('reserved','unknown')`, name).Scan(&held); err != nil {
				return err
			}
			if spent > limit || held > limit-spent {
				return fmt.Errorf("new token budget limit %d is below committed and held usage", limit)
			}
			if _, err := conn.ExecContext(ctx, `UPDATE token_budget_accounts SET limit_tokens=?,updated_at=? WHERE name=?`, limit, now, name); err != nil {
				return err
			}
		}
		return insertTokenBudgetAuditTx(ctx, conn, actor, "budget.set", name, "", map[string]int64{"limit_tokens": limit})
	})
}

// ReconcileTokenBudgetWithAudit settles an active reservation (reserved or unknown)
// and records the operator reconciliation atomically. Callers must ensure a reserved
// entry is no longer associated with an in-flight process before reconciling it.
func (s *Store) ReconcileTokenBudgetWithAudit(ctx context.Context, id, account string, actual int64, actor string) error {
	if id == "" || account == "" || actor == "" || actual < 0 {
		return fmt.Errorf("reservation ID, account, audit actor and non-negative actual usage are required")
	}
	now := time.Now().Unix()
	return withImmediateConnTx(ctx, s.DB, func(conn *sql.Conn) error {
		var rowAccount, status string
		var prior sql.NullInt64
		if err := conn.QueryRowContext(ctx, `SELECT account,status,actual_tokens FROM token_budget_reservations WHERE id=?`, id).Scan(&rowAccount, &status, &prior); err != nil {
			return err
		}
		if rowAccount != account || (status != "unknown" && status != "reserved") {
			return ErrTokenSettlementConflict
		}
		var spent int64
		if err := conn.QueryRowContext(ctx, `SELECT spent_tokens FROM token_budget_accounts WHERE name=?`, account).Scan(&spent); err != nil {
			return err
		}
		if actual > math.MaxInt64-spent {
			return fmt.Errorf("settled token usage would overflow account total")
		}
		if _, err := conn.ExecContext(ctx, `UPDATE token_budget_reservations SET status='settled',actual_tokens=?,updated_at=? WHERE id=? AND status IN ('unknown','reserved')`, actual, now, id); err != nil {
			return err
		}
		result, err := conn.ExecContext(ctx, `UPDATE token_budget_accounts SET spent_tokens=spent_tokens+?,updated_at=? WHERE name=?`, actual, now, account)
		if err != nil {
			return err
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if changed != 1 {
			return fmt.Errorf("token budget account %q disappeared during reconciliation", account)
		}
		return insertTokenBudgetAuditTx(ctx, conn, actor, "budget.reconcile", account, id, map[string]int64{"actual_tokens": actual})
	})
}
