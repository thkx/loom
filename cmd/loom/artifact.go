package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path"
	"strings"

	"github.com/thkx/loom/plugins/store/sqlite"
)

// cmdArtifact exposes the existing workspace-scoped Artifact APIs without
// introducing another storage layer. Capture never enables Memory indexing.
func cmdArtifact(args []string) error {
	if len(args) == 0 {
		return errors.New("artifact 需要 capture、search、read、audit-acceptances 或 memory 子命令")
	}
	switch args[0] {
	case "capture":
		return cmdArtifactCapture(args[1:])
	case "search":
		return cmdArtifactSearch(args[1:])
	case "read":
		return cmdArtifactRead(args[1:])
	case "memory":
		return cmdArtifactMemory(args[1:])
	case "audit-acceptances":
		return cmdArtifactAuditAcceptances(args[1:])
	default:
		return fmt.Errorf("未知 artifact 子命令 %q", args[0])
	}
}

func resolveArtifactWorkspace(workDir string) (string, string, error) {
	root, workspaceID, err := resolveWorkspace(workDir)
	if err != nil {
		return "", "", err
	}
	info, err := os.Stat(root)
	if err != nil {
		return "", "", fmt.Errorf("检查 artifact workspace 失败: %w", err)
	}
	if !info.IsDir() {
		return "", "", fmt.Errorf("artifact workspace 不是目录: %s", root)
	}
	return root, workspaceID, nil
}

func openArtifactStore(dbPath string) (*sqlite.Store, error) {
	store, err := sqlite.Open(dbPath)
	if err != nil {
		return nil, fmt.Errorf("打开 Loom 数据库失败: %w", err)
	}
	return store, nil
}

func newArtifactRefID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("生成 Artifact Ref ID: %w", err)
	}
	return "art-" + hex.EncodeToString(raw[:]), nil
}

func cmdArtifactCapture(args []string) error {
	fs := flag.NewFlagSet("artifact capture", flag.ContinueOnError)
	dbPath := fs.String("db", "loom.db", "SQLite 数据库文件路径")
	workDir := fs.String("workdir", "", "工作区根目录，默认当前目录")
	source := fs.String("path", "", "工作区内的相对文件路径")
	maxBytes := fs.Int64("max-bytes", 1<<20, "最大捕获字节数")
	jobID := fs.String("job", "", "可选的来源 Job ID")
	stepID := fs.String("step", "", "可选的来源 Step ID，需要同时指定 -job")
	eventID := fs.String("event", "", "可选的来源 Event ID，需要同时指定 -job")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("artifact capture 不接受额外参数: %v", fs.Args())
	}
	if strings.TrimSpace(*source) == "" {
		return errors.New("artifact capture 必须指定 -path")
	}
	if *maxBytes <= 0 || *maxBytes >= int64(^uint64(0)>>1) {
		return errors.New("-max-bytes 必须是正数且小于 MaxInt64")
	}
	root, workspaceID, err := resolveArtifactWorkspace(*workDir)
	if err != nil {
		return err
	}
	refID, err := newArtifactRefID()
	if err != nil {
		return err
	}
	store, err := openArtifactStore(*dbPath)
	if err != nil {
		return err
	}
	defer store.Close()

	ref, err := store.CaptureArtifactFromWorkspace(context.Background(), root, sqlite.ArtifactCapture{
		WorkspaceID: workspaceID,
		RefID:       refID,
		JobID:       strings.TrimSpace(*jobID),
		StepID:      strings.TrimSpace(*stepID),
		EventID:     strings.TrimSpace(*eventID),
		SourcePath:  *source,
		FileName:    path.Base(strings.ReplaceAll(*source, "\\", "/")),
		MaxBytes:    *maxBytes,
	})
	if err != nil {
		return fmt.Errorf("捕获 Artifact 失败: %w", err)
	}
	out, err := json.MarshalIndent(ref, "", "  ")
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stdout, string(out))
	fmt.Fprintln(os.Stderr, "Artifact 已保存；Memory 索引默认关闭，需要显式执行 artifact memory enable。")
	return nil
}

func cmdArtifactSearch(args []string) error {
	fs := flag.NewFlagSet("artifact search", flag.ContinueOnError)
	dbPath := fs.String("db", "loom.db", "SQLite 数据库文件路径")
	workDir := fs.String("workdir", "", "工作区根目录，默认当前目录")
	query := fs.String("query", "", "按文件名、来源路径、Job/Step/Event ID 或 SHA-256 搜索")
	limit := fs.Int("limit", 10, "最多返回条数（1–100）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("artifact search 不接受额外参数: %v", fs.Args())
	}
	if strings.TrimSpace(*query) == "" {
		return errors.New("artifact search 必须指定非空 -query")
	}
	root, workspaceID, err := resolveArtifactWorkspace(*workDir)
	if err != nil {
		return err
	}
	_ = root
	store, err := openArtifactStore(*dbPath)
	if err != nil {
		return err
	}
	defer store.Close()
	hits, err := store.SearchArtifacts(context.Background(), workspaceID, *query, *limit)
	if err != nil {
		return fmt.Errorf("搜索 Artifact 失败: %w", err)
	}
	out, err := json.MarshalIndent(hits, "", "  ")
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stdout, string(out))
	return nil
}

func cmdArtifactRead(args []string) error {
	fs := flag.NewFlagSet("artifact read", flag.ContinueOnError)
	dbPath := fs.String("db", "loom.db", "SQLite 数据库文件路径")
	workDir := fs.String("workdir", "", "工作区根目录，默认当前目录")
	refID := fs.String("ref", "", "Artifact Ref ID")
	maxBytes := fs.Int64("max-bytes", 1<<20, "最大读取字节数")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("artifact read 不接受额外参数: %v", fs.Args())
	}
	if strings.TrimSpace(*refID) == "" {
		return errors.New("artifact read 必须指定 -ref")
	}
	if *maxBytes <= 0 {
		return errors.New("-max-bytes 必须为正数")
	}
	_, workspaceID, err := resolveArtifactWorkspace(*workDir)
	if err != nil {
		return err
	}
	store, err := openArtifactStore(*dbPath)
	if err != nil {
		return err
	}
	defer store.Close()
	ref, payload, err := store.ReadArtifact(context.Background(), workspaceID, *refID, *maxBytes)
	if err != nil {
		return fmt.Errorf("读取 Artifact 失败: %w", err)
	}
	if _, err := os.Stdout.Write(payload); err != nil {
		return fmt.Errorf("写出 Artifact 内容: %w", err)
	}
	fmt.Fprintf(os.Stderr, "\n读取 Artifact %s (%d bytes, sha256=%s)。\n", ref.ID, ref.Size, ref.SHA256)
	return nil
}

func cmdArtifactMemory(args []string) error {
	if len(args) == 0 {
		return errors.New("artifact memory 需要 enable、disable 或 search")
	}
	switch args[0] {
	case "enable":
		fs := flag.NewFlagSet("artifact memory enable", flag.ContinueOnError)
		dbPath := fs.String("db", "loom.db", "SQLite 数据库文件路径")
		workDir := fs.String("workdir", "", "工作区根目录，默认当前目录")
		refID := fs.String("ref", "", "Artifact Ref ID")
		version := fs.Int("policy-version", 1, "Memory 索引策略版本")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return fmt.Errorf("artifact memory enable 不接受额外参数: %v", fs.Args())
		}
		if strings.TrimSpace(*refID) == "" || *version <= 0 {
			return errors.New("artifact memory enable 需要 -ref，且 -policy-version 必须为正数")
		}
		_, workspaceID, err := resolveArtifactWorkspace(*workDir)
		if err != nil {
			return err
		}
		store, err := openArtifactStore(*dbPath)
		if err != nil {
			return err
		}
		defer store.Close()
		ctx := context.Background()
		if err := store.SetArtifactMemoryIndexing(ctx, workspaceID, *refID, true, *version); err != nil {
			return fmt.Errorf("启用 Artifact Memory 索引失败: %w", err)
		}
		indexed, err := store.RebuildArtifactMemoryIndex(ctx, workspaceID)
		if err != nil {
			return fmt.Errorf("重建 Artifact Memory 索引失败（授权已保存；可再次执行 enable 重试）: %w", err)
		}
		fmt.Fprintf(os.Stdout, "已显式授权 Ref %s 进入 Memory 索引；当前工作区共索引 %d 个 Artifact。\n", *refID, indexed)
		return nil
	case "disable":
		fs := flag.NewFlagSet("artifact memory disable", flag.ContinueOnError)
		dbPath := fs.String("db", "loom.db", "SQLite 数据库文件路径")
		workDir := fs.String("workdir", "", "工作区根目录，默认当前目录")
		refID := fs.String("ref", "", "Artifact Ref ID")
		version := fs.Int("policy-version", 1, "Memory 索引策略版本")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return fmt.Errorf("artifact memory disable 不接受额外参数: %v", fs.Args())
		}
		if strings.TrimSpace(*refID) == "" || *version <= 0 {
			return errors.New("artifact memory disable 需要 -ref，且 -policy-version 必须为正数")
		}
		_, workspaceID, err := resolveArtifactWorkspace(*workDir)
		if err != nil {
			return err
		}
		store, err := openArtifactStore(*dbPath)
		if err != nil {
			return err
		}
		defer store.Close()
		if err := store.SetArtifactMemoryIndexing(context.Background(), workspaceID, *refID, false, *version); err != nil {
			return fmt.Errorf("撤销 Artifact Memory 索引授权失败: %w", err)
		}
		fmt.Fprintf(os.Stdout, "已撤销 Ref %s 的 Memory 索引授权，并清除其派生索引。\n", *refID)
		return nil
	case "search":
		fs := flag.NewFlagSet("artifact memory search", flag.ContinueOnError)
		dbPath := fs.String("db", "loom.db", "SQLite 数据库文件路径")
		workDir := fs.String("workdir", "", "工作区根目录，默认当前目录")
		query := fs.String("query", "", "检索已授权并脱敏的 Artifact 内容")
		limit := fs.Int("limit", 10, "最多返回条数（1–100）")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return fmt.Errorf("artifact memory search 不接受额外参数: %v", fs.Args())
		}
		if strings.TrimSpace(*query) == "" {
			return errors.New("artifact memory search 必须指定非空 -query")
		}
		_, workspaceID, err := resolveArtifactWorkspace(*workDir)
		if err != nil {
			return err
		}
		store, err := openArtifactStore(*dbPath)
		if err != nil {
			return err
		}
		defer store.Close()
		hits, err := store.SearchArtifactMemory(context.Background(), workspaceID, *query, *limit)
		if err != nil {
			return fmt.Errorf("搜索 Artifact Memory 失败: %w", err)
		}
		out, err := json.MarshalIndent(hits, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(os.Stdout, string(out))
		return nil
	default:
		return fmt.Errorf("未知 artifact memory 子命令 %q", args[0])
	}
}

// cmdArtifactAuditAcceptances reports historical duplicate active target claims.
// It opens the database read-only and never changes ledger or workspace files.
func cmdArtifactAuditAcceptances(args []string) error {
	fs := flag.NewFlagSet("artifact audit-acceptances", flag.ContinueOnError)
	dbPath := fs.String("db", "loom.db", "SQLite 数据库文件路径")
	workDir := fs.String("workdir", "", "工作区根目录，默认当前目录")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("artifact audit-acceptances 不接受额外参数: %v", fs.Args())
	}
	_, workspaceID, err := resolveArtifactWorkspace(*workDir)
	if err != nil {
		return err
	}
	if _, err := os.Stat(*dbPath); err != nil {
		return fmt.Errorf("SQLite database %q is not accessible: %w", *dbPath, err)
	}
	store, err := sqlite.OpenReadOnly(*dbPath)
	if err != nil {
		return fmt.Errorf("以只读模式打开 Loom 数据库失败: %w", err)
	}
	conflicts, auditErr := store.FindChildArtifactAcceptanceConflicts(context.Background(), workspaceID)
	closeErr := store.Close()
	if auditErr != nil {
		return fmt.Errorf("审计 Child Artifact acceptance 失败: %w", auditErr)
	}
	if closeErr != nil {
		return fmt.Errorf("关闭只读 Loom 数据库失败: %w", closeErr)
	}
	out, err := json.MarshalIndent(conflicts, "", "  ")
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stdout, string(out))
	if len(conflicts) > 0 {
		fmt.Fprintf(os.Stderr, "发现 %d 组历史目标名冲突；此命令只报告，不会自动修改 Ledger 或文件。\\n", len(conflicts))
	}
	return nil
}
