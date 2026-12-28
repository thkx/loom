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
	configureErr := store.ConfigureTokenBudgetWithAudit(ctx, defaultTokenBudgetAccount, *limit, sqlite.TokenBudgetOperatorActor)
	if configureErr != nil {
		_ = store.Close()
		return fmt.Errorf("调整 Token Budget 失败: %w", configureErr)
	}
	closeErr := store.Close()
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
	confirmStopped := fs.Bool("confirm-stopped", false, "确认 Loom 执行进程已停止；仅对遗留 reserved 状态必需")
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
	active, listErr := store.ActiveTokenBudgetReservations(ctx, defaultTokenBudgetAccount)
	if listErr != nil {
		_ = store.Close()
		return fmt.Errorf("读取活动 Reservation 失败: %w", listErr)
	}
	status := ""
	for _, item := range active {
		if item.ID == id {
			status = item.Status
			break
		}
	}
	if status == "" {
		_ = store.Close()
		return fmt.Errorf("活动 Reservation %q 不存在", id)
	}
	if status == "reserved" && !*confirmStopped {
		_ = store.Close()
		return errors.New("Reservation 仍处于 reserved 状态；确认相关 Loom 执行进程已停止后，添加 -confirm-stopped 再对账")
	}
	actualTokens := *actual
	reconcileErr := store.ReconcileTokenBudgetWithAudit(ctx, id, defaultTokenBudgetAccount, actualTokens, sqlite.TokenBudgetOperatorActor)
	if reconcileErr != nil {
		_ = store.Close()
		return fmt.Errorf("人工对账失败: %w", reconcileErr)
	}
	closeErr := store.Close()
	if closeErr != nil {
		return fmt.Errorf("关闭 Loom 数据库失败: %w", closeErr)
	}
	_, err = fmt.Fprintf(output, "已对账 Reservation %s：实际用量 %d tokens。\n", id, actualTokens)
	return err
}
