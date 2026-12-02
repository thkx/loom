// identity.go 实现 docs/TEAM_PROFILE.md 第3.2节的 personal 身份实现。
package perm

import (
	"context"

	"github.com/thkx/loom/kernel/api"
)

// ImplicitIdentity 是 api.IdentityProvider 的 personal 实现：永远返回同一个固定用户，
// 不校验凭据，CanApprove 永远放行——这是现有行为（"能连上这个进程本身就是信任边界"）
// 的显式化，不是新行为。credential 参数完全不读，HTTP 层（plugins/frontend/ctl）
// 不会因为接了这个 Provider 而真的要求请求带凭据：调用方（main.go）只在 team profile
// 下才换成真正校验的实现，personal 下这里返回什么都不影响现有行为。
type ImplicitIdentity struct{}

var implicitUser = api.User{ID: "local", Name: "local", Role: "admin"}

func (ImplicitIdentity) Authenticate(ctx context.Context, credential string) (api.User, error) {
	return implicitUser, nil
}

func (ImplicitIdentity) CanApprove(ctx context.Context, user api.User, tool string) (bool, error) {
	return true, nil
}
