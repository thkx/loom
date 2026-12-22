package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/thkx/loom/plugins/store/sqlite"
)

const defaultTokenBudgetAccount = "provider:default"

type tokenBudgetReport struct {
	Snapshot     sqlite.TokenBudgetSnapshot      `json:"snapshot"`
	Reservations []sqlite.TokenBudgetReservation `json:"active_reservations"`
	Audit        []sqlite.TokenBudgetAuditEntry  `json:"recent_operator_actions"`
}

// cmdBudget keeps operator actions local and offline. It never contacts a Provider.
func cmdBudget(args []string) error {
	return cmdBudgetWithOutput(args, os.Stdout)
}

func cmdBudgetWithOutput(args []string, output io.Writer) error {
	if len(args) == 0 {
		return errors.New("budget 需要 show、set 或 reconcile 子命令")
	}
	switch args[0] {
	case "show":
		return cmdBudgetShow(args[1:], output)
	case "set":
		return cmdBudgetSet(args[1:], output)
	case "reconcile":
		return cmdBudgetReconcile(args[1:], output)
	default:
		return fmt.Errorf("未知 budget 子命令 %q", args[0])
	}
}

func cmdBudgetShow(args []string, output io.Writer) error {
	fs := flag.NewFlagSet("budget show", flag.ContinueOnError)
	dbPath := fs.String("db", "loom.db", "SQLite 数据库文件路径")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("budget show 不接受额外参数: %v", fs.Args())
	}
	if _, err := os.Stat(*dbPath); err != nil {
		return fmt.Errorf("SQLite database %q is not accessible: %w", *dbPath, err)
	}
	store, err := sqlite.OpenReadOnly(*dbPath)
	if err != nil {
		return fmt.Errorf("以只读模式打开 Loom 数据库失败: %w", err)
	}
	snapshot, readErr := store.TokenBudget(context.Background(), defaultTokenBudgetAccount)
	var reservations []sqlite.TokenBudgetReservation
	var audit []sqlite.TokenBudgetAuditEntry
	if readErr == nil {
		reservations, readErr = store.ActiveTokenBudgetReservations(context.Background(), defaultTokenBudgetAccount)
	}
	if readErr == nil {
		audit, readErr = store.RecentTokenBudgetAudit(context.Background(), defaultTokenBudgetAccount, 20)
	}
	closeErr := store.Close()
	if readErr != nil {
		return fmt.Errorf("读取 Token Budget 失败: %w", readErr)
	}
	if closeErr != nil {
		return fmt.Errorf("关闭只读 Loom 数据库失败: %w", closeErr)
	}
	encoder := json.NewEncoder(output)
	encoder.SetIndent("", "  ")
	return encoder.Encode(tokenBudgetReport{Snapshot: snapshot, Reservations: reservations, Audit: audit})
}

func openExistingBudgetStore(dbPath string) (*sqlite.Store, error) {
	if _, err := os.Stat(dbPath); err != nil {
		return nil, fmt.Errorf("SQLite database %q is not accessible: %w", dbPath, err)
	}
	store, err := sqlite.Open(dbPath)
	if err != nil {
		return nil, fmt.Errorf("打开 Loom 数据库失败: %w", err)
	}
	return store, nil
}

func cmdBudgetSet(args []string, output io.Writer) error {
	fs := flag.NewFlagSet("budget set", flag.ContinueOnError)
	dbPath := fs.String("db", "loom.db", "SQLite 数据库文件路径")
	limit := fs.Int64("limit", 0, "新的累计 Token 预算上限")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("budget set 不接受额外参数: %v", fs.Args())
	}
	if *limit <= 0 {
		return errors.New("-limit 必须为正数")
	}
	store, err := openExistingBudgetStore(*dbPath)
	if err != nil {
		return err
	}
	ctx := context.Background()
	configureErr := store.ConfigureTokenBudget(ctx, defaultTokenBudgetAccount, *limit)
	if configureErr != nil {
		_ = store.Close()
		return fmt.Errorf("调整 Token Budget 失败: %w", configureErr)
	}
	auditErr := store.RecordTokenBudgetAudit(ctx, sqlite.TokenBudgetOperatorActor, "budget.set", defaultTokenBudgetAccount, "", map[string]int64{"limit_tokens": *limit})
	closeErr := store.Close()
	if auditErr != nil {
		return fmt.Errorf("预算上限已更新，但审计记录写入失败: %w", auditErr)
	}
	if closeErr != nil {
		return fmt.Errorf("关闭 Loom 数据库失败: %w", closeErr)
	}
	_, err = fmt.Fprintf(output, "已更新 %s 累计预算上限：%d tokens。\n", defaultTokenBudgetAccount, *limit)
	return err
}

func cmdBudgetReconcile(args []string, output io.Writer) error {
	fs := flag.NewFlagSet("budget reconcile", flag.ContinueOnError)
	dbPath := fs.String("db", "loom.db", "SQLite 数据库文件路径")
	reservationID := fs.String("reservation", "", "需要人工对账的 Reservation ID")
	actual := fs.Int64("actual-tokens", -1, "Provider 确认的实际 Token 用量")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("budget reconcile 不接受额外参数: %v", fs.Args())
	}
	id := strings.TrimSpace(*reservationID)
	if id == "" || *actual < 0 {
		return errors.New("必须提供 -reservation 和非负的 -actual-tokens")
	}
	store, err := openExistingBudgetStore(*dbPath)
	if err != nil {
		return err
	}
	ctx := context.Background()
	active, readErr := store.ActiveTokenBudgetReservations(ctx, defaultTokenBudgetAccount)
	if readErr != nil {
		_ = store.Close()
		return fmt.Errorf("读取活动 Reservation 失败: %w", readErr)
	}
	foundUnknown := false
	for _, item := range active {
		if item.ID == id && item.Account == defaultTokenBudgetAccount && item.Status == "unknown" {
			foundUnknown = true
			break
		}
	}
	if !foundUnknown {
		_ = store.Close()
		return fmt.Errorf("Reservation %q 不存在、非 unknown，或不属于 %s", id, defaultTokenBudgetAccount)
	}
	actualTokens := *actual
	settleErr := store.SettleTokenBudget(ctx, id, &actualTokens)
	if settleErr != nil {
		_ = store.Close()
		return fmt.Errorf("人工对账失败: %w", settleErr)
	}
	auditErr := store.RecordTokenBudgetAudit(ctx, sqlite.TokenBudgetOperatorActor, "budget.reconcile", defaultTokenBudgetAccount, id, map[string]int64{"actual_tokens": actualTokens})
	closeErr := store.Close()
	if auditErr != nil {
		return fmt.Errorf("Reservation 已完成对账，但审计记录写入失败: %w", auditErr)
	}
	if closeErr != nil {
		return fmt.Errorf("关闭 Loom 数据库失败: %w", closeErr)
	}
	_, err = fmt.Fprintf(output, "已对账 Reservation %s：实际用量 %d tokens。\n", id, actualTokens)
	return err
}
