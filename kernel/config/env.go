// Package config 提供一个极简的 .env 风格配置文件加载器。
// 骨架版本的目标只是"不用每次都手敲 export"，不是完整的配置体系
// （文档第 13 节设计的分层配置——profile、patch、热更新——留给后续阶段）。
package config

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

// LoadEnvFile 读取形如下面的文件，把其中的 KEY=VALUE 写进当前进程的环境变量，
// 但只在该变量还没被设置过时才写入——这样命令行里手动 export 的值始终优先于文件：
//
//	LOOM_API_BASE=https://api.openai.com/v1
//	LOOM_API_KEY=sk-...
//	LOOM_MODEL=gpt-4o-mini
//	LOOM_PLAN_MODEL=gpt-4o   # 支持行内注释；支持用引号包住的值
//
// 文件不存在时直接返回 nil（不是错误）：这样默认路径可以安静地"不存在也没关系"。
func LoadEnvFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := splitKV(line)
		if !ok {
			return fmt.Errorf("%s:%d: 不是合法的 KEY=VALUE 格式: %q", path, lineNo, line)
		}
		if _, exists := os.LookupEnv(key); exists {
			continue // 命令行/外部环境变量优先，不覆盖
		}
		if err := os.Setenv(key, val); err != nil {
			return err
		}
	}
	return sc.Err()
}

func splitKV(line string) (key, val string, ok bool) {
	i := strings.IndexByte(line, '=')
	if i <= 0 {
		return "", "", false
	}
	key = strings.TrimSpace(line[:i])
	rest := strings.TrimSpace(line[i+1:])
	// 去掉行内注释：只在值没有被引号包住时生效，避免切掉值里本来的 #
	if !strings.HasPrefix(rest, `"`) && !strings.HasPrefix(rest, `'`) {
		if j := strings.IndexByte(rest, '#'); j >= 0 {
			rest = strings.TrimSpace(rest[:j])
		}
	}
	rest = strings.Trim(rest, `"'`)
	return key, rest, true
}
