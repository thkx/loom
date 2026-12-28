package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const TokenBudgetOperatorActor = "local-cli"

type TokenBudgetAuditEntry struct {
	ID      int64
	Time    int64
	Actor   string
	Action  string
	Account string
	Subject string
	Details string
}

// insertTokenBudgetAuditTx appends an operator action inside the caller's transaction.
func insertTokenBudgetAuditTx(ctx context.Context, exec interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, actor, action, account, subject string, details any) error {
	if actor == "" || action == "" || account == "" {
		return errors.New("token budget audit actor, action and account are required")
	}
	encoded, err := json.Marshal(details)
	if err != nil {
		return fmt.Errorf("encode token budget audit details: %w", err)
	}
	_, err = exec.ExecContext(ctx, `INSERT INTO token_budget_audit(ts,actor,action,account,subject,details)
		VALUES(?,?,?,?,?,?)`, time.Now().Unix(), actor, action, account, subject, string(encoded))
	return err
}

// RecordTokenBudgetAudit appends a standalone local operator action.
func (s *Store) RecordTokenBudgetAudit(ctx context.Context, actor, action, account, subject string, details any) error {
	return insertTokenBudgetAuditTx(ctx, s.DB, actor, action, account, subject, details)
}

func (s *Store) RecentTokenBudgetAudit(ctx context.Context, account string, limit int) ([]TokenBudgetAuditEntry, error) {
	if account == "" || limit <= 0 || limit > 500 {
		return nil, errors.New("token budget audit requires an account and limit between 1 and 500")
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT id,ts,actor,action,account,subject,details
		FROM token_budget_audit WHERE account=? ORDER BY ts DESC,id DESC LIMIT ?`, account, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []TokenBudgetAuditEntry
	for rows.Next() {
		var item TokenBudgetAuditEntry
		if err := rows.Scan(&item.ID, &item.Time, &item.Actor, &item.Action, &item.Account, &item.Subject, &item.Details); err != nil {
			return nil, err
		}
		entries = append(entries, item)
	}
	return entries, rows.Err()
}
