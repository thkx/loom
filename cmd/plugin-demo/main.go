// cmd/plugin-demo 是 process 级插件隔离（docs/PLUGIN_ISOLATION.md）的一个最小可运行
// 示例：一个独立的 Go 二进制，跑在自己的子进程里，通过 plugins/pluginproc/sdk 实现的
// 协议和 loom 主进程通信。
//
// 用法：
//
//	go build -o bin/plugin-demo ./cmd/plugin-demo
//	loom run -task "数一下 \"hello world\" 这句话有多少个字符" -plugin demo=./bin/plugin-demo
//
// 这个示例故意选了一个完全不依赖任何外部资源（文件系统、网络、子进程）的工具——
// 字符串处理——这样示例本身不需要额外配置就能跑，读者关注的重点在"这是不是真的在
// 另一个进程里跑"，不是"这个工具本身干了什么"。真正有用的 process 级插件应该用来
// 封装那些不方便/不适合编译进 loom 主二进制的能力（比如依赖特定语言运行时的工具、
// 需要隔离到崩溃不影响主进程的不稳定第三方库）。
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"unicode/utf8"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/pluginproc/sdk"
)

func main() {
	sdk.Serve(sdk.Plugin{
		Manifest: api.Manifest{Name: "plugin-demo", Version: "0.1.0", Kind: "process"},
		Tools: []*api.Tool{
			countCharsTool(),
			reverseTool(),
		},
	})
}

type countCharsArgs struct {
	Text string `json:"text"`
}

// countCharsTool 数一段文本的字符数（按 Unicode 码点，不是字节数——"你好"是 2
// 不是 6）。只读工具，声明 ReadOnly（docs/PLAN_MODE.md 的既有判断依据：这个工具
// 完全没有副作用），DefaultAction 声明 Allow（不需要用户确认）。
func countCharsTool() *api.Tool {
	return &api.Tool{
		Name:          "count_chars",
		Description:   "统计一段文本的字符数（Unicode 码点数）",
		Schema:        `{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`,
		DefaultAction: api.Allow,
		Declared:      true,
		ReadOnly:      true,
		Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
			var a countCharsArgs
			if err := json.Unmarshal(args, &a); err != nil {
				return "", fmt.Errorf("参数格式不对：%w", err)
			}
			return fmt.Sprintf("%d", utf8.RuneCountInString(a.Text)), nil
		},
	}
}

type reverseArgs struct {
	Text string `json:"text"`
}

// reverseTool 把一段文本反过来——同样是纯函数、无副作用的只读工具，和
// count_chars 放在同一个示例插件里，演示一个子进程可以同时提供多个工具。
func reverseTool() *api.Tool {
	return &api.Tool{
		Name:          "reverse_text",
		Description:   "把一段文本反过来（按 Unicode 码点反转，不是按字节）",
		Schema:        `{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`,
		DefaultAction: api.Allow,
		Declared:      true,
		ReadOnly:      true,
		Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
			var a reverseArgs
			if err := json.Unmarshal(args, &a); err != nil {
				return "", fmt.Errorf("参数格式不对：%w", err)
			}
			runes := []rune(a.Text)
			for i, j := 0, len(runes)-1; i < j; i, j = i+1, j-1 {
				runes[i], runes[j] = runes[j], runes[i]
			}
			return string(runes), nil
		},
	}
}
