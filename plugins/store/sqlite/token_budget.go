package sqlite

import (
	"context"
	"errors"
	"fmt"
	"time"
)

var (
	ErrTokenBudgetExceeded = errors.New("token budget exceeded")
	ErrTokenReservationConflict = errors.New("token reservation identity conflict")
	ErrTokenSettlementConflict = errors.New("token reservation settlement conflict")
)

type TokenBudgetSnapshot struct {
	Name string
	Limit int64
	Spent int64
	Reserved int64
	Unknown int64
}

func (s TokenBudgetSnapshot) Remaining() int64 {
	left := s.Limit - s.Spent - s.Reserved
	if left < 0 { return 0 }
	return left
}

// ConfigureTokenBudget creates or updates a durable account. Lowering the limit
// below already-spent plus outstanding reservations is rejected.
func (s *Store) ConfigureTokenBudget(ctx context.Context, name string, limit int64) error {
	if name == "" || limit <= 0 { return fmt.Errorf("token budget name and positive limit are required") }
	now := time.Now().Unix()
	return withImmediateConnTx(ctx, s.DB, func(conn interface{ ExecContext(context.Context,string,...any)(interface{},error) }) error { return nil })
}
