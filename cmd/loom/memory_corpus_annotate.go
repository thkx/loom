package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/thkx/loom/internal/memoryeval"
)

const maxAnnotationInputBytes = 8 << 20

type annotationPage struct {
	Version        int                    \`json:"version"\`
	WorkspaceAlias string                 \`json:"workspace_alias"\`
	Queries        []annotationPageQuery  \`json:"queries"\`
}

type annotationPageQuery struct {
	QueryAlias string                    \`json:"query_alias"\`
	QuerySeed  string                    \`json:"query_seed"\`
	Query      string                    \`json:"query,omitempty"\`
	Category   string                    \`json:"category,omitempty"\`
	Split      string                    \`json:"split,omitempty"\`
	Candidates []annotationPageCandidate \`json:"candidates"\`
}

type annotationPageCandidate struct {
	EvidenceAlias     string \`json:"evidence_alias"\`
	Kind              string \`json:"kind"\`
	CandidateRelation string \`json:"candidate_relation"\`
	Excerpt           string \`json:"excerpt"\`
	Label             string \`json:"label,omitempty"\`
}

type annotationPageManifest struct {
	Version        int    \`json:"version"\`
	WorkspaceAlias string \`json:"workspace_alias"\`
}

// cmdMemoryCorpusAnnotate creates a self-contained, offline HTML annotation
// page. The private manifest is used only for validation and is never embedded.
func cmdMemoryCorpusAnnotate(args []string) error {
	flags := flag.NewFlagSet("memory corpus-annotate", flag.ContinueOnError)
	worksheetPath := flags.String("worksheet", "", "本地 annotation worksheet JSON")
	manifestPath := flags.String("manifest", "", "私有 source manifest JSON（仅本地读取，不嵌入页面）")
	outPath := flags.String("out", "", "新的私有离线 HTML 标注页面")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("memory corpus-annotate 不接受额外参数")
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
		return errors.New("HTML 输出路径不能覆盖 worksheet 或 private manifest")
	}

	worksheetBytes, err := readBoundedAnnotationFile(worksheetAbs)
	if err != nil {
		return fmt.Errorf("读取 annotation worksheet: %w", err)
	}
	manifestBytes, err := readBoundedAnnotationFile(manifestAbs)
	if err != nil {
		return fmt.Errorf("读取 private source manifest: %w", err)
	}

	var worksheet annotationPage
	if err := memoryeval.DecodeStrictJSON(bytes.NewReader(worksheetBytes), &worksheet); err != nil {
		return fmt.Errorf("校验 annotation worksheet JSON: %w", err)
	}
	var manifest map[string]json.RawMessage
	if err := memoryeval.DecodeStrictJSON(bytes.NewReader(manifestBytes), &manifest); err != nil {
		return fmt.Errorf("校验 private source manifest JSON: %w", err)
	}
	var manifestVersion int
	var manifestWorkspaceAlias string
	if err := json.Unmarshal(manifest["version"], &manifestVersion); err != nil {
		return fmt.Errorf("private source manifest 缺少有效 version: %w", err)
	}
	if err := json.Unmarshal(manifest["workspace_alias"], &manifestWorkspaceAlias); err != nil {
		return fmt.Errorf("private source manifest 缺少有效 workspace_alias: %w", err)
	}
	if worksheet.Version != 1 ||
		manifestVersion != 1 ||
		worksheet.WorkspaceAlias == "" ||
		worksheet.WorkspaceAlias != manifestWorkspaceAlias ||
		len(worksheet.Queries) == 0 {
		return errors.New("worksheet 与 manifest 版本、工作区别名不匹配，或 worksheet 没有查询")
	}
	for queryIndex, query := range worksheet.Queries {
		if query.QueryAlias == "" || len(query.Candidates) == 0 {
			return fmt.Errorf("query %d 缺少 query_alias 或 candidates", queryIndex+1)
		}
		for candidateIndex, candidate := range query.Candidates {
			switch candidate.Label {
			case "", "relevant", "partially_relevant", "hard_negative", "ignore":
			default:
				return fmt.Errorf(
					"query %q candidate %d 有不支持的标签 %q",
					query.QueryAlias, candidateIndex+1, candidate.Label,
				)
			}
		}
	}

	payload, err := json.Marshal(worksheet)
	if err != nil {
		return fmt.Errorf("编码离线标注数据: %w", err)
	}
	// encoding/json escapes HTML-sensitive characters, so untrusted excerpts
	// cannot terminate the application/json script element.
	html := strings.Replace(annotationPageHTML, "__WORKSHEET_JSON__", string(payload), 1)
	if err := writePrivateHTMLNoReplace(outAbs, []byte(html)); err != nil {
		return fmt.Errorf("写入私有离线标注页面: %w", err)
	}
	fmt.Fprintf(os.Stdout, "离线标注页面已生成：%s\n", outAbs)
	fmt.Fprintln(os.Stdout, "页面不加载外部资源、不联网；标注完成后点击“导出标注 JSON”，再用导出的文件执行 corpus-convert。")
	return nil
}

func readBoundedAnnotationFile(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, maxAnnotationInputBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxAnnotationInputBytes {
		return nil, fmt.Errorf("文件超过 %d 字节上限", maxAnnotationInputBytes)
	}
	return data, nil
}

func writePrivateHTMLNoReplace(path string, content []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	published := false
	defer func() {
		if !published {
			_ = file.Close()
			_ = os.Remove(path)
		}
	}()
	if err := file.Chmod(0o600); err != nil {
		return err
	}
	written, err := file.Write(content)
	if err != nil {
		return err
	}
	if written != len(content) {
		return fmt.Errorf("short write: wrote %d of %d bytes", written, len(content))
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	published = true
	return nil
}

const annotationPageHTML = "<!doctype html>\n<html lang=\"zh-CN\">\n<head>\n<meta charset=\"utf-8\">\n<meta name=\"viewport\" content=\"width=device-width,initial-scale=1\">\n<meta http-equiv=\"Content-Security-Policy\" content=\"default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'\">\n<title>Loom 本地记忆检索标注</title>\n<style>\n:root{color-scheme:light dark;font:15px/1.55 system-ui,sans-serif}body{max-width:1000px;margin:0 auto;padding:24px}\nheader{position:sticky;top:0;background:Canvas;padding:12px 0;border-bottom:1px solid #888;z-index:2}\nbutton{padding:9px 14px;margin:4px;cursor:pointer}.query{border:1px solid #888;border-radius:10px;padding:16px;margin:18px 0}\n.candidate{border-top:1px solid #888;padding:12px 0}.excerpt{white-space:pre-wrap;overflow-wrap:anywhere;background:color-mix(in srgb,CanvasText 7%,Canvas);padding:12px;border-radius:6px}\n.labels{display:flex;gap:14px;flex-wrap:wrap;margin-top:10px}.labels label{white-space:nowrap}.muted{opacity:.72;font-size:.9em}\n.actions{display:flex;gap:8px;flex-wrap:wrap}#status{font-weight:600}\n</style>\n</head>\n<body>\n<header>\n<strong>Loom 本地记忆检索标注</strong>\n<div id=\"progress\" class=\"muted\"></div>\n<div class=\"actions\">\n<button id=\"export\">导出标注 JSON</button>\n<button id=\"clear\">清除全部标签</button>\n<span id=\"status\" role=\"status\"></span>\n</div>\n<p class=\"muted\">相关：能直接回答查询；部分相关：有帮助但不完整；困难负例：主题接近但不能支持答案；忽略：不参与评估。未标注项不会被当作负例。</p>\n</header>\n<main id=\"app\"></main>\n<script id=\"worksheet\" type=\"application/json\">__WORKSHEET_JSON__</script>\n<script>\n\"use strict\";\nconst data=JSON.parse(document.getElementById(\"worksheet\").textContent);\nconst app=document.getElementById(\"app\");\nconst labels=[[\"relevant\",\"相关\"],[\"partially_relevant\",\"部分相关\"],[\"hard_negative\",\"困难负例\"],[\"ignore\",\"忽略\"]];\nfunction el(tag,cls,value){const n=document.createElement(tag);if(cls)n.className=cls;if(value!==undefined)n.textContent=value;return n}\nfunction updateProgress(){\n let total=0,done=0;\n for(const q of data.queries)for(const c of q.candidates){total++;if(c.label)done++}\n document.getElementById(\"progress\").textContent=\"已标注 \"+done+\" / \"+total+\" 项；共 \"+data.queries.length+\" 个查询\";\n}\nfunction render(){\n app.replaceChildren();\n data.queries.forEach((q,qi)=>{\n  const section=el(\"section\",\"query\");\n  section.append(el(\"h2\",\"\",\"查询 \"+(qi+1)+\" · \"+q.query_alias));\n  section.append(el(\"p\",\"\",q.query||q.query_seed));\n  section.append(el(\"p\",\"muted\",\"类别：\"+(q.category||\"未分类\")+\" · 数据集：\"+(q.split||\"未分配\")+\" · 候选：\"+q.candidates.length));\n  q.candidates.forEach((c,ci)=>{\n   const item=el(\"article\",\"candidate\");\n   item.append(el(\"strong\",\"\",\"证据 \"+(ci+1)+\" · \"+c.evidence_alias+\" · \"+c.kind));\n   item.append(el(\"p\",\"muted\",c.candidate_relation||\"候选证据\"));\n   item.append(el(\"div\",\"excerpt\",c.excerpt));\n   const group=el(\"div\",\"labels\");\n   for(const pair of labels){\n    const value=pair[0],title=pair[1],label=el(\"label\"),input=document.createElement(\"input\");\n    input.type=\"radio\";input.name=\"q\"+qi+\"c\"+ci;input.value=value;input.checked=c.label===value;\n    input.addEventListener(\"change\",()=>{c.label=value;updateProgress();document.getElementById(\"status\").textContent=\"已更新\"});\n    label.append(input,document.createTextNode(\" \"+title));group.append(label);\n   }\n   const unlabeled=el(\"label\"),none=document.createElement(\"input\");\n   none.type=\"radio\";none.name=\"q\"+qi+\"c\"+ci;none.value=\"\";none.checked=!c.label;\n   none.addEventListener(\"change\",()=>{delete c.label;updateProgress();document.getElementById(\"status\").textContent=\"已清除\"});\n   unlabeled.append(none,document.createTextNode(\" 未判断\"));group.append(unlabeled);\n   item.append(group);section.append(item);\n  });\n  app.append(section);\n });\n updateProgress();\n}\ndocument.getElementById(\"export\").addEventListener(\"click\",()=>{\n const blob=new Blob([JSON.stringify(data,null,2)+\"\\n\"],{type:\"application/json\"});\n const url=URL.createObjectURL(blob),a=el(\"a\");a.href=url;a.download=\"annotation-worksheet-labeled.json\";a.click();URL.revokeObjectURL(url);\n document.getElementById(\"status\").textContent=\"已导出；请将文件交给 corpus-convert\";\n});\ndocument.getElementById(\"clear\").addEventListener(\"click\",()=>{\n if(!confirm(\"清除全部人工标签？\"))return;\n for(const q of data.queries)for(const c of q.candidates)delete c.label;\n render();document.getElementById(\"status\").textContent=\"标签已清除\";\n});\nrender();\n</script>\n</body>\n</html>"
