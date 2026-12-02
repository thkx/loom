# Plan Mode：按工具能力分类判定，不是全阻断

> 这是对已实现功能的一次修正，不是从零设计。用户指出的问题：Plan Mode 原来对所有工具
> 一刀切地拒绝，而应该基于工具自己的能力/副作用分类来判定。

## 原来的实现（问题所在）

设计文档第 13.3 节对 Plan Mode 的描述是"会话级只读开关……整个会话期间禁止任何写入或
执行类工具，只能读和规划"。这句话本身没错，但 `kernel/perm.Gate.Decide` 的实现方式
把它读成了"Plan Mode 下，不管是什么工具，直接 Deny"：

```go
// 原来的代码
if mode == ModePlan {
    return api.Deny, "当前会话处于 Plan Mode（只读），禁止任何写入/执行类工具"
}
```

这条分支在任何其他判定逻辑之前就直接返回，意味着 `read_file`、`web_search`、
`get_fact` 这些真正只读、没有任何副作用的工具，在 Plan Mode 下也会被拒绝执行。
"只能读和规划"变成了"什么都不能做"——这正是用户指出的问题：Plan Mode 应该基于
**工具能力/副作用分类**，而不是无视工具本身是什么就统一拒绝。

## 盘点：现有的能力元数据够不够用

`api.Tool` 已经有 `DefaultAction`（Allow/Confirm/Deny）、`Irreversible`、
`Idempotent` 三个和"这个工具有多危险"相关的字段。第一个直觉是复用
`DefaultAction == Allow` 当作"只读"的判断依据——但核对了所有工具的真实声明后
发现这个复用是错的：

`plugins/pack/research.putFactTool`（`put_fact`）声明 `DefaultAction: api.Allow`
（正常模式下写自己任务的 FactStore 不需要用户确认），但它**确实会写入共享状态**，
不是只读工具。如果 Plan Mode 复用 `DefaultAction == Allow` 判断"能不能在 Plan Mode
下执行"，`put_fact` 会被允许执行，直接违背 Plan Mode "整个会话期间禁止任何写入"的
设计意图——`DefaultAction` 回答的是"正常模式下需要确认吗"，不是"有没有副作用"，
两个问题答案不一样的工具（`put_fact` 正是这样一个真实存在的例子）就会被错误处理。

## 修复

新增 `api.Tool.ReadOnly bool` 字段，和 `DefaultAction` 完全独立，只回答"这个工具
本身有没有任何副作用"这一个问题：

- `kernel/perm.Gate` 新增 `readOnly map[string]bool` + `RegisterReadOnly(tool, bool)`
  方法——和 `RegisterOwner` 分开登记（`ReadOnly` 是工具自己声明的事实，不是可协商的
  策略，没有"其他插件收紧/放宽"的问题，不需要 owners/tighten 那套合并逻辑）。
- `Decide` 改成：`mode == ModePlan && !readOnly` 才 Deny——声明了 `ReadOnly` 的工具
  跳过这条分支，继续走正常的 owner/tighten 判定（通常得到 Allow，因为只读工具一般
  也声明 `DefaultAction: Allow`，但两者是独立的判断，不是同一回事）。
- `loop.App.registerToolOwner`（原来只注册 owner policy 的地方）现在同时调
  `Gate.RegisterReadOnly(t.Name, t.ReadOnly)`。
- 没有声明 `ReadOnly`（包括没有登记 owner 的未知工具）的默认值是 `false`——和
  `DefaultAction` 的"不声明就从严"是同一个保守原则：未知能力的工具默认当作有
  副作用，Plan Mode 下拒绝。

## 逐个核对每个工具该不该声明 ReadOnly

核对了全部声明 `DefaultAction: Allow` 的工具（`DefaultAction: Confirm` 的工具——
`write_file`/`run_command`——本身就需要人工确认，不需要讨论要不要在 Plan Mode 下
放行）：

| 工具 | 包 | 是否声明 ReadOnly | 理由 |
|---|---|---|---|
| `ask_user` | general | ✅ | 只是提问等待回答，没有副作用 |
| `read_file` | code | ✅ | 只读文件内容 |
| `list_dir` | files | ✅ | 只读目录列表 |
| `stat_path` | files | ✅ | 只读文件元信息 |
| `web_search` | research | ✅ | 只读查询 |
| `fetch_url` | research | ✅ | 只读抓取网页 |
| `get_fact` | research | ✅ | 只读 FactStore |
| `list_facts` | research | ✅ | 只读 FactStore |
| `put_fact` | research | ❌（保持默认 false） | **真实会写入 FactStore**，这正是本次修复要防止被错误放行的那个工具 |

`mcptools`（MCP 第三方工具）没有任何工具声明 `ReadOnly`——第三方工具的实际行为
不可控，即使协议层面标注成"只读工具"也不代表真的没有副作用（协议标注是工具作者
自己填的，不是可信来源），维持保守默认，Plan Mode 下一律拒绝。

## 没有改的地方（明确排除）

- **没有引入更细粒度的分类**（比如"读文件安全，读网络不安全"这种更细的二级分类）：
  用户提出的问题是"二元的只读/有副作用"分类够不够用，目前所有工具的真实情况用
  一个布尔值就能表达清楚（唯一的边界情况 `put_fact` 也不需要更细的分类，直接归为
  "有副作用"就是对的），没有发现需要更细分类的真实场景，不提前设计。
- **没有改 `Irreversible`/`Idempotent` 两个字段的用法**：它们服务于不同的问题
  （自愈/重试链路能不能安全重跑），和"Plan Mode 下能不能执行"是两件独立的事，
  一个工具完全可能是"只读"（ReadOnly: true）同时"不是幂等"的（虽然目前代码库里
  没有这样的工具，但两个字段的语义本来就不是互相推导的关系）。
