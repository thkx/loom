package refine

import (
	"context"
	"fmt"

	"github.com/thkx/loom/kernel/session"
)

// Runner 把一个 refine.Loop 包装成 dag.AgentRunner（只要 Run(ctx, sess, input) 签名），
// 这样一个"code_review"这样的步骤在 DAG 里和普通的单 agent 步骤用法完全一样，
// 调用方（orchestrate/loop.App）不需要为 refine 步骤写任何特殊代码路径
// （文档第 5.2 节"双轨执行引擎用同一套结构"的另一个应用：生成-校验步骤和普通步骤共用 Executor）。
type Runner struct {
	Loop *Loop
}

func (r *Runner) Run(ctx context.Context, sess *session.Session, input string) (string, error) {
	if r.Loop == nil {
		return "", fmt.Errorf("refine.Runner 没有配置 Loop")
	}
	r.Loop.Sess = sess
	out, rounds, err := r.Loop.Run(ctx, input)
	if err != nil {
		return out, fmt.Errorf("refine 循环（共 %d 轮）未通过校验: %w", len(rounds), err)
	}
	return out, nil
}
