// Package perm 实现文档第 3.4 节的权限网关，以及第 12.1.1 节的身份/权限 profile 分层。
// 工具所属包先判定，其他包只能收紧（不能放宽）——保留 agentflow domain.Set.Policy 的合并逻辑。
package perm

import (
	"encoding/json"
	"sync"

	"github.com/thkx/loom/kernel/api"
)

// Mode 对应文档第 13.3 节吸收的 Plan Mode：会话级只读开关，优先级高于插件清单里的单项策略。
type Mode int

const (
	ModeNormal Mode = iota
	ModePlan        // 全阻断：禁止任何写入/执行类工具，只能读和规划
)

// IdentityScope 对应第 12.1.1 节：personal profile 下永远是同一个隐式身份。
type IdentityScope struct {
	AuthMode       string // "none" | "oauth" | "password"
	ApprovalScope  string // "self" | "rbac"
}

func PersonalIdentity() IdentityScope {
	return IdentityScope{AuthMode: "none", ApprovalScope: "self"}
}

type ownerFunc func(tool string) (api.PolicyFunc, bool)

// Gate 是内核侧的权限网关：合并各插件声明的策略，并应用会话级 Mode。
type Gate struct {
	mu       sync.RWMutex
	owners   map[string]api.PolicyFunc // tool -> 所属插件的策略（先判定）
	tighten  []api.PolicyFunc          // 其他插件：只能收紧
	readOnly map[string]bool          // tool -> 是否声明了 api.Tool.ReadOnly（见该字段注释）
	mode     Mode
	identity IdentityScope
}

func NewGate(identity IdentityScope) *Gate {
	return &Gate{owners: map[string]api.PolicyFunc{}, readOnly: map[string]bool{}, identity: identity}
}

func (g *Gate) SetMode(m Mode) {
	g.mu.Lock()
	g.mode = m
	g.mu.Unlock()
}

func (g *Gate) Mode() Mode {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.mode
}

func (g *Gate) Identity() IdentityScope {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.identity
}

// RegisterOwner 某工具的"所属插件"策略：Allow 可以被其他插件收紧，不能被放宽。
func (g *Gate) RegisterOwner(tool string, fn api.PolicyFunc) {
	g.mu.Lock()
	g.owners[tool] = fn
	g.mu.Unlock()
}

// RegisterReadOnly 记录一个工具是否真的没有副作用（api.Tool.ReadOnly），供 Plan Mode
// 用（见 Decide）。和 RegisterOwner 分开登记，不是因为需要不同的"谁先判定"合并逻辑
// （ReadOnly 是工具自己声明的事实，不是可协商的策略，没有"其他插件收紧/放宽"的问题），
// 只是为了让这份记录和 owners/tighten 两种"判定逻辑"的数据结构区分开，读起来更清楚
// 这是一个单纯的事实表，不是策略表。
func (g *Gate) RegisterReadOnly(tool string, readOnly bool) {
	g.mu.Lock()
	g.readOnly[tool] = readOnly
	g.mu.Unlock()
}

// RegisterTighten 挂一个"只能收紧"的策略，所有工具都会过一遍。
func (g *Gate) RegisterTighten(fn api.PolicyFunc) {
	g.mu.Lock()
	g.tighten = append(g.tighten, fn)
	g.mu.Unlock()
}

// Decide 判定一次工具调用：Plan Mode 下，已声明 ReadOnly 的工具仍然按正常策略判定
// （通常是 Allow），其余工具一律 Deny；没有登记所属插件的工具默认需要确认；
// irreversible 工具（见 api.Tool）由调用方在构造 PolicyFunc 时自行强制 Confirm。
func (g *Gate) Decide(tool string, args json.RawMessage) (api.Action, string) {
	g.mu.RLock()
	mode := g.mode
	owner := g.owners[tool]
	tighten := append([]api.PolicyFunc(nil), g.tighten...)
	readOnly := g.readOnly[tool]
	g.mu.RUnlock()

	// Plan Mode 按工具能力分类判定，不是对所有工具一刀切（这是用户指出的设计问题：
	// 原来不管工具是什么都直接 Deny，连 read_file/web_search 这类真正只读的工具也
	// 被挡住，Plan Mode 变成"什么都不能做"而不是"只能读和规划"）。只有声明了
	// ReadOnly 的工具才会跳过这条分支、继续往下走正常判定逻辑；没有声明
	// （包括没有登记 owner 的工具——未知能力的工具默认当作有副作用，和
	// DefaultAction 的"不声明就从严"是同一个保守原则）的工具一律 Deny。
	//
	// 故意不用 DefaultAction == Allow 代替 ReadOnly 检查：plugins/pack/research
	// 的 put_fact 工具声明 DefaultAction: Allow 但确实会写入共享状态，如果复用
	// DefaultAction 判断，Plan Mode 下 put_fact 会被允许执行，违背 Plan Mode
	// "绝对不产生任何副作用"的设计意图（见 api.Tool.ReadOnly 字段的注释）。
	if mode == ModePlan && !readOnly {
		return api.Deny, "当前会话处于 Plan Mode（只读），禁止任何写入/执行类工具"
	}

	act, reason := api.Confirm, "未登记所属插件的工具"
	if owner != nil {
		act, reason = owner(tool, args)
	}
	// identity 真正参与判断（docs/TEAM_PROFILE.md 第3.1节）：team profile 下
	// （ApprovalScope == "rbac"），未声明策略的工具不再是笼统的"未登记所属插件的工具"，
	// 原因里要点名"需要审批角色"，和 personal 下"随便一个人确认一下就行"区分开。
	// 这里只改 reason 字符串，不改 api.Approver 的方法签名——approval.Approver 目前
	// 完全不认识"角色"这个概念（personal profile 下 AuthMode 就是 "none"，没有用户表，
	// 见 IdentityScope 注释），真正的角色校验要等 docs/TEAM_PROFILE.md 第3.2/3.3节的
	// IdentityProvider 落地才有意义；这一步先让这个信号变得真实可见、可测试，不是
	// 提前伪造一套未经检验就在执行的权限矩阵。
	if owner == nil && g.identity.ApprovalScope == "rbac" {
		reason = "未登记所属插件的工具，且当前为 team profile：需要具备审批角色的用户确认"
	}
	for _, t := range tighten {
		if a2, r2 := t(tool, args); a2 > act {
			act, reason = a2, r2
		}
	}
	return act, reason
}
