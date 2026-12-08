// Package selfheal 实现 docs/SELFHEAL.md 设计的异常检测规则引擎。这个文件只含
// Rule 接口和三个规则实现（设计文档落地顺序第②步）：规则本身是纯函数——输入一个
// 会话的事件列表，输出命中的异常信号（或者 nil 表示没命中），不碰 Hook 总线、
// 不碰会话/Agent，这是故意的：先把"检测逻辑对不对"这件事和"怎么触发检测""检测到了
// 要怎么办"两个问题分开，纯函数最容易独立写测试、也最不依赖这次环境里验证不了的
// 运行期装配（Hook 总线从未被真正使用过，见 docs/SELFHEAL.md 第0节）。
//
// 三个规则对应设计文档第2节核实后确认"有真实数据支撑"的三类信号——不是原方案的
// 全部四种：这个包不包含"偏离目标"（需要额外调模型）和"状态不一致"（需要工作区
// 快照，现在不存在）两类检测，docs/SELFHEAL.md 第4节记录了为什么排除。
package selfheal

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/thkx/loom/kernel/api"
)

// Rule 是一条检测规则：输入某个会话目前的全部事件（按 Seq 升序，和
// kernel/eventlog.Logger.LoadEvents 的返回顺序一致），命中就返回非 nil 的
// *api.AnomalySignal，没命中返回 (nil, nil)。err 只用于"规则本身跑不下去"
// 的情况（比如事件 Payload 解析失败）——这不等同于"命中了异常"，调用方
// （plugins/selfheal 的 Hook 订阅者，落地顺序第③步，这次不实现）要分开处理
// 两种返回：命中异常是正常业务结果，规则执行出错是需要留意的运行时问题。
type Rule interface {
	Check(events []api.SessionEvent) (*api.AnomalySignal, error)
}

// modelCallPayload/toolCallPayload 和 kernel/eventlog.Logger.LogModelCall/
// LogToolCall 写入时用的匿名结构体字段形状必须一致——这两个类型不是导出给外部用的
// 公共契约，只是这个包内部解析 SessionEvent.Payload 用的镜像，字段名和 json tag
// 都从 kernel/eventlog/logger.go 原样抄过来（而不是去改 logger.go 导出一个类型
// 共用，那样会让 eventlog 包多一个只为了这里解析方便而存在的导出类型，不值得）。
type modelCallPayload struct {
	Response api.Response `json:"response"`
}

type toolCallPayload struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Result   string `json:"result"`
	Executed *bool  `json:"executed"`
	Action   string `json:"action"`
	Approved *bool  `json:"approved"`
}

// ConsecutiveToolFailure 检测"同一个工具连续失败 N 次"（docs/SELFHEAL.md 第2节
// 第一行）。"失败"的定义是 tool_call 事件的 Action 不是 "allow"，或者 Result
// 为空——这和 kernel/eventlog.Logger.LogToolCall 注释里"没有 result 说明这次
// 调用没有真正执行完"的语义一致：被拒绝、被挡、或者执行出错（execTool 记
// action="allow" 但 result 是 "error: ..." 的情况——这种"工具真的跑了但返回
// 了错误"也要算一次失败，不能只看 action）。
//
// "相似参数"（设计文档原话）这次简化成"同一个工具名"，不比较参数内容——参数
// 相似度判断本身需要一个相似度算法（编辑距离、还是简单的字符串包含），引入这类
// 判断没有真实需求驱动（比如"同一个工具但参数完全不同的两次失败该不该算连续"
// 这个问题现在没有具体场景逼着回答），按"不提前设计不确定的部分"的项目原则，
// 先用更简单、更容易验证对错的"同工具名"规则。
type ConsecutiveToolFailure struct {
	// Threshold 是触发阈值：连续失败次数达到这个值才命中。零值当 3 处理。
	Threshold int
}

func (r ConsecutiveToolFailure) Check(events []api.SessionEvent) (*api.AnomalySignal, error) {
	threshold := r.Threshold
	if threshold <= 0 {
		threshold = 3
	}

	var lastTool string
	var streak int
	for _, ev := range events {
		if ev.Kind != api.EventToolCall {
			continue
		}
		var p toolCallPayload
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			return nil, err
		}
		failed := false
		if p.Executed != nil && p.Approved != nil {
			failed = !*p.Executed || !*p.Approved
		} else {
			// 兼容缺少 Executed/Approved 字段的旧事件。旧格式无法精确区分
			// 空结果成功与未执行，因此只识别明确拒绝和工具错误，宁可少报也不误报。
			result := strings.TrimSpace(strings.ToLower(p.Result))
			failed = p.Action == "deny" || strings.HasPrefix(result, "error:") ||
				strings.HasPrefix(result, "denied")
		}
		if !failed {
			lastTool, streak = "", 0
			continue
		}
		if p.Name == lastTool {
			streak++
		} else {
			lastTool, streak = p.Name, 1
		}
		if streak >= threshold {
			return &api.AnomalySignal{
				Kind:        api.AnomalyConsecutiveToolFailure,
				SessionID:   ev.SessionID,
				Description: "工具 " + p.Name + " 连续失败",
				Evidence:    map[string]any{"tool": p.Name, "streak": streak},
			}, nil
		}
	}
	return nil, nil
}

// TokenSpike 检测"token 消耗突增"（docs/SELFHEAL.md 第2节第二行）：和会话内此前
// 几次模型调用的滑动平均比，这一次的 token 用量超过平均值的 Multiplier 倍就命中。
// 至少要有 MinSamples 次之前的调用才开始比较——样本太少时"平均值"本身没有意义
// （比如只有一次历史调用，这次比它高 N 倍只是正常的任务复杂度差异，不是异常）。
type TokenSpike struct {
	Multiplier float64 // 零值当 3.0 处理
	MinSamples int     // 零值当 3 处理
}

func (r TokenSpike) Check(events []api.SessionEvent) (*api.AnomalySignal, error) {
	multiplier := r.Multiplier
	if multiplier <= 0 {
		multiplier = 3.0
	}
	minSamples := r.MinSamples
	if minSamples <= 0 {
		minSamples = 3
	}

	var totals []int
	var sessionID string
	for _, ev := range events {
		if ev.Kind != api.EventModelCall {
			continue
		}
		var p modelCallPayload
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			return nil, err
		}
		sessionID = ev.SessionID
		total := p.Response.Usage.Prompt + p.Response.Usage.Completion
		if len(totals) >= minSamples {
			avg := average(totals)
			if avg > 0 && float64(total) > avg*multiplier {
				return &api.AnomalySignal{
					Kind:        api.AnomalyTokenSpike,
					SessionID:   sessionID,
					Description: "本次模型调用的 token 用量远超此前平均水平",
					Evidence:    map[string]any{"tokens": total, "average": avg, "multiplier": multiplier},
				}, nil
			}
		}
		totals = append(totals, total)
	}
	return nil, nil
}

// SlowStep 检测"单步耗时异常"（docs/SELFHEAL.md 第2节第二行，和 TokenSpike 共用
// 同一条设计文档表格行，但分成两个规则实现——token 和耗时是两个独立的维度，一次
// 调用可能 token 不多但耗时很长（比如网络慢），合并成一个规则会让 Evidence 的语义
// 变得含糊）。"单步耗时"用相邻两条事件的 Time 差值近似——SessionEvent 本身没有
// "这次模型调用花了多久"这个字段，只有事件被记录的时间点，用"这条 model_call 事件
// 的时间减上一条事件的时间"做近似，足够检测"明显变慢"这个粗粒度信号，不需要更精确
// 的计时（真的要精确计时是 kernel/trace 的 span duration，这次不引入对 trace 包
// 的依赖，selfheal 的事件来源只认 eventlog，职责边界更清楚）。
type SlowStep struct {
	Multiplier float64 // 零值当 3.0 处理
	MinSamples int     // 零值当 3 处理
}

func (r SlowStep) Check(events []api.SessionEvent) (*api.AnomalySignal, error) {
	multiplier := r.Multiplier
	if multiplier <= 0 {
		multiplier = 3.0
	}
	minSamples := r.MinSamples
	if minSamples <= 0 {
		minSamples = 3
	}

	var durations []float64
	var prevTime time.Time
	for _, ev := range events {
		if ev.Kind != api.EventModelCall {
			prevTime = ev.Time
			continue
		}
		if prevTime.IsZero() {
			prevTime = ev.Time
			continue
		}
		d := ev.Time.Sub(prevTime).Seconds()
		prevTime = ev.Time
		if d < 0 {
			// 时钟回拨或者事件顺序不对：忽略这个样本，不让一个负数污染滑动平均。
			continue
		}
		if len(durations) >= minSamples {
			avg := averageF(durations)
			if avg > 0 && d > avg*multiplier {
				return &api.AnomalySignal{
					Kind:        api.AnomalySlowStep,
					SessionID:   ev.SessionID,
					Description: "这一步模型调用耗时远超此前平均水平",
					Evidence:    map[string]any{"seconds": d, "average_seconds": avg, "multiplier": multiplier},
				}, nil
			}
		}
		durations = append(durations, d)
	}
	return nil, nil
}

func average(xs []int) float64 {
	if len(xs) == 0 {
		return 0
	}
	sum := 0
	for _, x := range xs {
		sum += x
	}
	return float64(sum) / float64(len(xs))
}

func averageF(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	sum := 0.0
	for _, x := range xs {
		sum += x
	}
	return sum / float64(len(xs))
}
