package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// cmdMemoryCorpusPrepare combines the read-only corpus bootstrap and offline
// annotation-page generation so local setup does not require two CLI commands.
func cmdMemoryCorpusPrepare(args []string) error {
	fs := flag.NewFlagSet("memory corpus-prepare", flag.ContinueOnError)
	fs.String("db", "loom.db", "SQLite 数据库文件路径")
	fs.String("workdir", "", "精确选择一个 Loom 工作区，默认当前目录")
	outDir := fs.String("out", "", "必须指定一个不存在的私有输出目录")
	fs.Int("max-jobs", 20, "最多采样的已完成 Job（1..30）")
	fs.Int("candidates", 8, "每个查询最多生成的候选事件（1..12）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("memory corpus-prepare 不接受额外参数")
	}
	if strings.TrimSpace(*outDir) == "" {
		return errors.New("必须通过 -out 指定一个新的私有输出目录")
	}

	// Keep bootstrap as the single implementation of workspace scoping,
	// read-only snapshot creation, source provenance, and private file modes.
	if err := cmdMemoryCorpusBootstrap(args); err != nil {
		return err
	}
	absoluteOut, err := filepath.Abs(*outDir)
	if err != nil {
		return fmt.Errorf("resolve corpus output directory: %w", err)
	}
	worksheetPath := filepath.Join(absoluteOut, "annotation-worksheet.json")
	manifestPath := filepath.Join(absoluteOut, "source-manifest.private.json")
	annotationPath := filepath.Join(absoluteOut, "annotate.html")
	if err := cmdMemoryCorpusAnnotate([]string{
		"-worksheet", worksheetPath,
		"-manifest", manifestPath,
		"-out", annotationPath,
	}); err != nil {
		return fmt.Errorf("generate offline annotation page: %w", err)
	}
	fmt.Fprintln(os.Stdout, "下一步：在本地浏览器打开 annotate.html，完成必要的人工相关性判断并导出标注 JSON。")
	return nil
}
