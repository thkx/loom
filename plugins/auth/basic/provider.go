// Package basic 实现 docs/TEAM_PROFILE.md 第3.2节设计的 team 身份认证——用户名+密码，
// 密码哈希存在 *sqlite.Store 的 users 表里（plugins/store/sqlite 新增的 CreateUser/
// UserByName 两个方法）。
//
// 这次没有像设计原方案说的"复用 Postgres 存储"——那部分还没有代码（需要新的数据库驱动
// 依赖，当前环境无法验证），但身份认证的核心逻辑（凭据校验、角色判断）本身不需要
// Postgres 才能工作：先接到已经存在的 *sqlite.Store 上验证这条链路是不是通的，
// Postgres 落地之后只需要给这个包换一个满足 Store 接口的实现，不需要重写
// Provider 本身。
package basic

import (
	"context"
	"fmt"
	"strings"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/store/sqlite"
)

// Store 是这个包依赖的最小存储能力——只覆盖 Provider 真正用到的两个方法，延续这个
// 代码库"消费者按需定义小接口"的既有模式（dag.StepSaver/facts.Backend/
// loop.JobStore 都是这个模式）。*sqlite.Store 隐式满足它。
type Store interface {
	CreateUser(u sqlite.UserRow) error
	UserByName(name string) (sqlite.UserRow, error)
}

// Provider 实现 api.IdentityProvider。Iterations 为零值时用
// basic.DefaultIterations——这个字段存在是为了让测试能用一个小得多的迭代次数跑得快，
// 生产场景不应该显式设置成比 DefaultIterations 更小的值（会削弱密码哈希的强度）。
type Provider struct {
	Store      Store
	Iterations int
}

func (p *Provider) iterations() int {
	if p.Iterations <= 0 {
		return DefaultIterations
	}
	return p.Iterations
}

// 编译期断言：*Provider 必须满足 api.IdentityProvider，签名漂移时这里直接报错，
// 不用等到真的接到 ctl.Server.Identity 字段赋值那一刻才发现。
var _ api.IdentityProvider = (*Provider)(nil)

// Authenticate 的 credential 参数和 plugins/frontend/ctl.Server.authenticate 传进来的
// 格式一致："用户名:密码"（HTTP Basic 解码后的原始形式）——这个包不关心它是不是真的
// 经过了 HTTP Basic 编解码，只关心格式，所以单元测试可以不起真实 HTTP 服务器直接构造
// 这个字符串验证。
func (p *Provider) Authenticate(ctx context.Context, credential string) (api.User, error) {
	name, password, ok := strings.Cut(credential, ":")
	if !ok {
		return api.User{}, fmt.Errorf("凭据格式不对，应为 用户名:密码")
	}
	row, err := p.Store.UserByName(name)
	if err != nil {
		// 故意不区分"用户不存在"和"密码错误"两种错误消息——两者都应该让调用方表现成
		// "认证失败"，区分开反而会泄露"这个用户名存在不存在"这个信息给没通过认证的人
		// （经典的用户名枚举漏洞），这是认证系统的既有常识，不是这次新发明的规则。
		return api.User{}, fmt.Errorf("用户名或密码不正确")
	}
	ok2, err := VerifyPassword(password, row.PasswordHash, row.Salt, row.Iterations)
	if err != nil {
		return api.User{}, fmt.Errorf("用户名或密码不正确")
	}
	if !ok2 {
		return api.User{}, fmt.Errorf("用户名或密码不正确")
	}
	return api.User{ID: row.ID, Name: row.Name, Role: row.Role}, nil
}

// CanApprove 这次只做最粗粒度的角色判断："admin"/"approver" 两个角色可以批准任何
// 工具，"member" 不能批准任何工具——tool 参数这次没有用来做更细的判断（比如"能批
// write_file 但不能批 run_command"这类按工具区分权限的规则）。docs/TEAM_PROFILE.md
// 第3.3节已经指出，真要做这种细粒度角色过滤，需要先给 api.PolicyFunc/Gate.Decide
// 补一个结构化的角色要求，这触及的范围比这个方法本身大得多，这次不展开，tool
// 参数保留在签名里只是为了匹配 api.IdentityProvider 接口（未来升级到细粒度判断时
// 不需要改调用方）。
func (p *Provider) CanApprove(ctx context.Context, user api.User, tool string) (bool, error) {
	return user.Role == "admin" || user.Role == "approver", nil
}

// CreateUser 是管理操作（不是 api.IdentityProvider 接口要求的方法）：给一个新用户
// 设置密码并存进 Store。调用方（比如将来的一个 `loom user add` 子命令，这次没有实现
// 那层 CLI，只实现这个包自己的逻辑）负责决定 name/role 的输入校验（空名字、
// 重复名字等——CreateUser 会让底层 Store 的 UNIQUE 约束报错，这里不重复校验）。
func (p *Provider) CreateUser(id, name, role, password string) error {
	hash, salt, err := HashPassword(password, p.iterations())
	if err != nil {
		return err
	}
	return p.Store.CreateUser(sqlite.UserRow{
		ID: id, Name: name, Role: role,
		PasswordHash: hash, Salt: salt, Iterations: p.iterations(),
	})
}
