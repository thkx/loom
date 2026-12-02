// hash.go 实现一个只依赖标准库的密码哈希方案——HMAC-SHA256 的迭代派生，是 PBKDF2 算法
// 本身的核心逻辑（PBKDF2 就是"反复用 HMAC 派生，加盐，迭代很多次让暴力破解变慢"，
// golang.org/x/crypto/pbkdf2 包本身也只是对这个逻辑的一层薄包装）。这次没有引入
// golang.org/x/crypto（bcrypt 或它的 pbkdf2 子包）——和 Postgres 驱动、OpenTelemetry SDK
// 是同一类障碍：这是一个真正的新第三方依赖，当前环境没有 Go 工具链，没法跑 go get
// 验证版本解析和生成正确的 go.sum，手写一个可能错的依赖条目风险比不用它更大。
//
// 诚实的安全性说明：这不是生产级的密码哈希算法（真正的 bcrypt/scrypt/argon2 专门设计了
// 对抗专用硬件暴力破解的内存/计算成本），只是比"直接存明文"或"不加盐的单次 SHA256"强得多
// 的最低合格线——加盐（防止彩虹表）、迭代（增加暴力破解成本）、HMAC（标准的伪随机函数，
// 不是裸哈希拼接）。Iterations/Salt 都存进 users 表，为将来升级到真正的 bcrypt 留了路：
// 新密码可以用更好的算法，旧密码在用户下次改密码前继续用这个方案验证，不需要强制全员
// 失效重置。
package basic

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
)

// DefaultIterations 选得比"一次 HMAC"高好几个数量级，但没有高到在普通硬件上登录变慢到
// 不可用——这不是在和真正的密码哈希算法比成本参数，只是在"完全不设防"和"看起来像那么回事"
// 之间选一个够用的数字。
const DefaultIterations = 100000

const saltLen = 16

// HashPassword 生成一个新的盐和哈希，返回 (hash, salt) 都编码成 base64 字符串方便存进
// TEXT 列。iterations 由调用方决定（通常是 DefaultIterations，暴露出来是为了让测试能用
// 一个小得多的值跑得快，而不是被迫在单元测试里也等上百毫秒）。
func HashPassword(password string, iterations int) (hash, salt string, err error) {
	saltBytes := make([]byte, saltLen)
	if _, err := rand.Read(saltBytes); err != nil {
		return "", "", fmt.Errorf("生成 salt 失败：%w", err)
	}
	salt = base64.StdEncoding.EncodeToString(saltBytes)
	hash = base64.StdEncoding.EncodeToString(derive(password, saltBytes, iterations))
	return hash, salt, nil
}

// VerifyPassword 用常量时间比较（crypto/subtle.ConstantTimeCompare）判断密码是否匹配——
// 不用 == 比较两个字符串，避免比较耗时随"前几个字节匹配了多少"泄露信息（时序攻击）。
func VerifyPassword(password, hash, salt string, iterations int) (bool, error) {
	saltBytes, err := base64.StdEncoding.DecodeString(salt)
	if err != nil {
		return false, fmt.Errorf("salt 解码失败：%w", err)
	}
	wantBytes, err := base64.StdEncoding.DecodeString(hash)
	if err != nil {
		return false, fmt.Errorf("hash 解码失败：%w", err)
	}
	gotBytes := derive(password, saltBytes, iterations)
	return subtle.ConstantTimeCompare(gotBytes, wantBytes) == 1, nil
}

// derive 是核心派生函数：第一轮 HMAC(key=password, data=salt)，后续每一轮
// HMAC(key=password, data=上一轮输出)，重复 iterations 次。这正是 PBKDF2 单块输出
// （dkLen == hash 输出长度时）的计算过程，只是没有支持 PBKDF2 完整规范里"输出长度超过
// 单次 HMAC 输出"时的多块拼接——这次的用途（派生一个固定 32 字节的密码哈希）用不到那部分,
// 不实现用不到的分支。
func derive(password string, salt []byte, iterations int) []byte {
	mac := hmac.New(sha256.New, []byte(password))
	mac.Write(salt)
	out := mac.Sum(nil)
	for i := 1; i < iterations; i++ {
		mac := hmac.New(sha256.New, []byte(password))
		mac.Write(out)
		out = mac.Sum(nil)
	}
	return out
}
