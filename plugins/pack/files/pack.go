// Package files 迁移 agentflow internal/packs/files：通用的文件读写/列目录工具，
// 所有场景都可以用（不像 code 包那样绑定一个专门的 coder agent，这里只注册工具本身）。
// 和 code 包共用同一个 Executor 的 Root 概念，但这里不需要执行命令的能力，
// 所以直接拿 Root 路径做文件 I/O，不依赖 Executor。
package files

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/pack/internal/pathguard"
)

type Pack struct {
	Root string
}

func (Pack) Manifest() api.Manifest {
	return api.Manifest{Name: "pack.files", Version: "0.1.0", API: ">=1.0 <2.0", Kind: "inprocess"}
}

// Tools builds fresh tool instances bound to this Pack's Root.
// Call it for each Job instead of sharing tools registered by Setup globally.
func (p *Pack) Tools() []*api.Tool {
	return []*api.Tool{p.listDirTool(), p.statTool()}
}

func (p *Pack) Setup(ctx api.Context) error {
	for _, t := range p.Tools() {
		if err := ctx.Provide(api.SlotTool, t.Name, t); err != nil {
			return err
		}
	}
	return nil // 不注册专门的 agent：这些工具给需要的场景包（code、research）引用
}

func (p *Pack) Teardown() error { return nil }

func (p *Pack) listDirTool() *api.Tool {
	return &api.Tool{
		Name:          "list_dir",
		Description:   "列出工作目录下某个目录的内容（相对路径，空字符串表示根目录）。只读。",
		Schema:        `{"type":"object","properties":{"path":{"type":"string"}}}`,
		Idempotent:    true,
		DefaultAction: api.Allow,
		Declared:      true,
		ReadOnly:      true,
		Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
			var a struct{ Path string }
			if err := json.Unmarshal(args, &a); err != nil {
				return "", err
			}
			rel, err := pathguard.CleanRelative(a.Path)
			if err != nil {
				return "", err
			}
			root, err := pathguard.OpenVerifiedRoot(p.Root)
			if err != nil {
				return "", fmt.Errorf("open verified workspace root: %w", err)
			}
			defer root.Close()
			dir, err := root.Open(rel)
			if err != nil {
				return "", err
			}
			defer dir.Close()
			entries, err := dir.ReadDir(-1)
			if err != nil {
				return "", err
			}
			names := make([]string, 0, len(entries))
			for _, e := range entries {
				if e.IsDir() {
					names = append(names, e.Name()+"/")
				} else {
					names = append(names, e.Name())
				}
			}
			sort.Strings(names)
			b, _ := json.MarshalIndent(names, "", "  ")
			return string(b), nil
		},
	}
}

func (p *Pack) statTool() *api.Tool {
	return &api.Tool{
		Name:          "stat_path",
		Description:   "查看工作目录下某个文件/目录是否存在、大小和类型。只读。",
		Schema:        `{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`,
		Idempotent:    true,
		DefaultAction: api.Allow,
		Declared:      true,
		ReadOnly:      true,
		Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
			var a struct{ Path string }
			if err := json.Unmarshal(args, &a); err != nil {
				return "", err
			}
			rel, err := pathguard.CleanRelative(a.Path)
			if err != nil {
				return "", err
			}
			root, err := pathguard.OpenVerifiedRoot(p.Root)
			if err != nil {
				return "", fmt.Errorf("open verified workspace root: %w", err)
			}
			defer root.Close()
			info, err := root.Stat(rel)
			if err != nil {
				return fmt.Sprintf("不存在: %v", err), nil
			}
			return fmt.Sprintf(`{"exists":true,"is_dir":%v,"size":%d}`, info.IsDir(), info.Size()), nil
		},
	}
}
