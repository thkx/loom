package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/thkx/loom/internal/memoryeval"
)

// cmdMemoryCorpusReport writes only aggregate annotation diagnostics to a new
// private file. It never modifies the source worksheet or manifest.
func cmdMemoryCorpusReport(args []string) error {
	flags := flag.NewFlagSet("memory corpus-report", flag.ContinueOnError)
	worksheetPath := flags.String("worksheet", "", "本地标注工作表 JSON")
	manifestPath := flags.String("manifest", "", "私有 source manifest JSON（仅本地读取）")
	outPath := flags.String("out", "", "新的私有聚合报告 JSON")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("memory corpus-report 不接受额外参数")
	}
	if strings.TrimSpace(*worksheetPath) == "" ||
		strings.TrimSpace(*manifestPath) == "" ||
		strings.TrimSpace(*outPath) == "" {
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
		return errors.New("报告输出路径不能覆盖 worksheet 或 private manifest")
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

	report, err := memoryeval.AnalyzeWorksheet(worksheet, manifest)
	if err != nil {
		return fmt.Errorf("分析 annotation worksheet: %w", err)
	}
	if err := writePrivateJSON(outAbs, report); err != nil {
		return fmt.Errorf("写入新的私有聚合报告: %w", err)
	}
	fmt.Fprintf(os.Stdout,
		"本地标注质量报告已生成：%s\nqueries=%d candidates=%d reused_evidence_aliases=%d split_isolation=%s\n",
		outAbs, report.Queries, report.Candidates, report.EvidenceAliasesReused, report.SplitIsolation)
	return nil
}
