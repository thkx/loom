package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/thkx/loom/internal/memoryeval"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func cmdMemoryCorpusBootstrap(args []string) error {
	fs := flag.NewFlagSet("memory corpus-bootstrap", flag.ContinueOnError)
	dbPath := fs.String("db", "loom.db", "SQLite 数据库文件路径")
	workDir := fs.String("workdir", "", "精确选择一个 Loom 工作区，默认当前目录")
	outDir := fs.String("out", "", "必须指定一个不存在的私有输出目录")
	maxJobs := fs.Int("max-jobs", 20, "最多产出的有效查询（1..30；会继续扫描后续候选）")
	maxCandidates := fs.Int("candidates", 8, "每个查询最多生成的候选事件（1..12）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("memory corpus-bootstrap 不接受额外参数")
	}
	if strings.TrimSpace(*outDir) == "" {
		return errors.New("必须通过 -out 指定一个新的私有输出目录")
	}
	workspacePath, workspaceID, err := resolveWorkspace(*workDir)
	if err != nil {
		return err
	}
	if strings.TrimSpace(workspaceID) == "" {
		return errors.New("无法解析唯一工作区身份；拒绝执行全局或空工作区语料发现")
	}
	_ = workspacePath

	absoluteOut, err := filepath.Abs(*outDir)
	if err != nil {
		return fmt.Errorf("resolve corpus output directory: %w", err)
	}
	if err := os.Mkdir(absoluteOut, 0o700); err != nil {
		return fmt.Errorf("create new private corpus output directory (existing paths are never overwritten): %w", err)
	}
	if err := os.Chmod(absoluteOut, 0o700); err != nil {
		_ = os.Remove(absoluteOut)
		return fmt.Errorf("secure corpus output directory permissions: %w", err)
	}
	published := false
	snapshotPath := filepath.Join(absoluteOut, "source-snapshot.sqlite")
	defer func() {
		if !published {
			_ = os.Remove(filepath.Join(absoluteOut, "annotation-worksheet.json"))
			_ = os.Remove(filepath.Join(absoluteOut, "source-manifest.private.json"))
			_ = os.Remove(snapshotPath)
			_ = os.Remove(snapshotPath + "-wal")
			_ = os.Remove(snapshotPath + "-shm")
			_ = os.Remove(snapshotPath + "-journal")
			_ = os.Remove(absoluteOut)
		}
	}()

	ctx := context.Background()
	source, err := sqlite.OpenReadOnly(*dbPath)
	if err != nil {
		return fmt.Errorf("open selected Loom database read-only: %w", err)
	}
	defer source.Close()
	if err := source.BackupTo(ctx, snapshotPath); err != nil {
		return fmt.Errorf("create consistent local SQLite snapshot: %w", err)
	}
	if err := os.Chmod(snapshotPath, 0o600); err != nil {
		return fmt.Errorf("secure local SQLite snapshot permissions: %w", err)
	}

	snapshot, err := sqlite.OpenReadOnly(snapshotPath)
	if err != nil {
		return fmt.Errorf("open consistent local snapshot read-only: %w", err)
	}
	worksheet, manifest, buildErr := snapshot.BuildMemoryCorpusWorksheet(
		ctx, workspaceID, *maxJobs, *maxCandidates,
	)
	closeErr := snapshot.Close()
	if buildErr != nil {
		return fmt.Errorf("discover local annotation candidates: %w", buildErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close local evaluation snapshot: %w", closeErr)
	}
	snapshotDigest, err := sha256File(snapshotPath)
	if err != nil {
		return fmt.Errorf("fingerprint local source snapshot: %w", err)
	}
	manifest.DatabaseSnapshotSHA256 = snapshotDigest

	worksheetPath := filepath.Join(absoluteOut, "annotation-worksheet.json")
	manifestPath := filepath.Join(absoluteOut, "source-manifest.private.json")
	if err := writePrivateJSON(worksheetPath, worksheet); err != nil {
		return fmt.Errorf("write private annotation worksheet: %w", err)
	}
	if err := writePrivateJSON(manifestPath, manifest); err != nil {
		return fmt.Errorf("write private source manifest: %w", err)
	}
	published = true

	candidateCount := 0
	for _, query := range worksheet.Queries {
		candidateCount += len(query.Candidates)
	}
	fmt.Fprintf(os.Stdout,
		"local-only corpus worksheet created: queries=%d candidates=%d; private output directory=%s\n",
		len(worksheet.Queries), candidateCount, absoluteOut,
	)
	fmt.Fprintln(os.Stdout, "The exact source-snapshot.sqlite used for candidate discovery is retained privately for reproducible evaluation.")
	fmt.Fprintln(os.Stdout, "No relevance labels were assigned. Review and minimize the worksheet locally; keep the snapshot and source-manifest.private.json private.")
	return nil
}

func writePrivateJSON(path string, value any) error {
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("encode JSON: %w", err)
	}
	encoded = append(encoded, '\n')
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return err
	}
	if _, err := file.Write(encoded); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

// cmdMemoryCorpusConvert validates a locally annotated worksheet and writes an
// evaluator JSONL file without exposing the private source manifest.
func cmdMemoryCorpusConvert(args []string) error {
	fs := flag.NewFlagSet("memory corpus-convert", flag.ContinueOnError)
	worksheetPath := fs.String("worksheet", "", "本地人工标注工作表 JSON")
	manifestPath := fs.String("manifest", "", "私有 source manifest JSON（仅本地读取）")
	outPath := fs.String("out", "", "必须指定一个不存在的 evaluator JSONL 文件")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("memory corpus-convert 不接受额外参数")
	}
	if strings.TrimSpace(*worksheetPath) == "" || strings.TrimSpace(*manifestPath) == "" || strings.TrimSpace(*outPath) == "" {
		return errors.New("必须同时指定 -worksheet、-manifest 和 -out")
	}
	worksheetAbs, err := filepath.Abs(*worksheetPath)
	if err != nil {
		return err
	}
	manifestAbs, err := filepath.Abs(*manifestPath)
	if err != nil {
		return err
	}
	outAbs, err := filepath.Abs(*outPath)
	if err != nil {
		return err
	}
	if outAbs == worksheetAbs || outAbs == manifestAbs {
		return errors.New("evaluator 输出路径不能覆盖 worksheet 或 private manifest")
	}
	worksheet, err := os.Open(worksheetAbs)
	if err != nil {
		return fmt.Errorf("打开 annotation worksheet: %w", err)
	}
	defer worksheet.Close()
	manifest, err := os.Open(manifestAbs)
	if err != nil {
		return fmt.Errorf("打开 private source manifest: %w", err)
	}
	defer manifest.Close()
	output, err := os.OpenFile(outAbs, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("创建新的私有 evaluator 输出文件（不会覆盖已有文件）: %w", err)
	}
	published := false
	defer func() {
		if !published {
			_ = output.Close()
			_ = os.Remove(outAbs)
		}
	}()
	if err := output.Chmod(0o600); err != nil {
		return fmt.Errorf("设置 evaluator 文件权限: %w", err)
	}
	if err := memoryeval.ConvertWorksheet(worksheet, manifest, output); err != nil {
		return fmt.Errorf("转换并校验 annotation worksheet: %w", err)
	}
	if err := output.Sync(); err != nil {
		return fmt.Errorf("同步 evaluator 文件: %w", err)
	}
	if err := output.Close(); err != nil {
		return fmt.Errorf("关闭 evaluator 文件: %w", err)
	}
	published = true
	fmt.Fprintf(os.Stdout, "本地 evaluator JSONL 已生成：%s\n", outAbs)
	fmt.Fprintln(os.Stdout, "输出仅含合成 workspace/query/evidence aliases；private manifest 未写入输出。")
	return nil
}
