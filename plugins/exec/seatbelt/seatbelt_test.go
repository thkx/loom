package seatbelt

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveSubRejectsAbsolutePath(t *testing.T) {
	if _, err := resolveSub(t.TempDir(), "/etc"); err == nil {
		t.Fatal("expected absolute path to be rejected")
	}
}

func TestResolveSubRejectsEscapingRoot(t *testing.T) {
	root := t.TempDir()
	if _, err := resolveSub(root, "../../etc"); err == nil {
		t.Fatal("expected path escaping root to be rejected")
	}
}

func TestResolveSubEmptyReturnsRootItself(t *testing.T) {
	root := t.TempDir()
	sub, err := resolveSub(root, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if sub != "" {
		t.Errorf("expected empty subpath for root itself, got %q", sub)
	}
}

func TestResolveSubNonexistentDirErrors(t *testing.T) {
	root := t.TempDir()
	if _, err := resolveSub(root, "does-not-exist"); err == nil {
		t.Fatal("expected error for nonexistent directory")
	}
}

func TestProfileDeniesNetworkByDefault(t *testing.T) {
	workDir, tmpDir := t.TempDir(), t.TempDir()
	e := &Executor{}
	profile := e.Profile(workDir, tmpDir)
	mustContain(t, profile, "(deny network*)")
}

func TestProfileAllowsNetworkWhenEnabled(t *testing.T) {
	workDir, tmpDir := t.TempDir(), t.TempDir()
	e := &Executor{Network: true}
	profile := e.Profile(workDir, tmpDir)
	if strings.Contains(profile, "(deny network*)") {
		t.Error("expected no network deny rule when Network is true")
	}
}

func TestProfileDeniesHomeDirectoryRead(t *testing.T) {
	workDir, tmpDir := t.TempDir(), t.TempDir()
	home := t.TempDir()
	e := &Executor{home: home}
	profile := e.Profile(workDir, tmpDir)
	mustContain(t, profile, "(deny file-read*")
	// the home directory path (possibly symlink-resolved) must appear in a deny rule
	resolved := realPath(home)
	mustContain(t, profile, resolved)
}

func TestProfileAllowsWorkDirReadAndWrite(t *testing.T) {
	workDir, tmpDir := t.TempDir(), t.TempDir()
	e := &Executor{}
	profile := e.Profile(workDir, tmpDir)
	resolvedWork := realPath(workDir)
	mustContain(t, profile, "(allow file-read*")
	mustContain(t, profile, resolvedWork)
	mustContain(t, profile, "(allow file-write*")
}

func TestProfileDeniesGitWrite(t *testing.T) {
	workDir, tmpDir := t.TempDir(), t.TempDir()
	e := &Executor{}
	profile := e.Profile(workDir, tmpDir)
	// 真实的 go test 失败在这里：这次顺序错了，不是 Profile 的问题。Profile 内部是
	// 先 realPath(workDir) 再拼 ".git"（这才是对的——.git 在生成策略这一刻往往根本
	// 不存在于磁盘上，不需要也没法对它本身再解析符号链接）。这里原来是反过来，先拼
	// ".git" 再整体 realPath：拼出来的路径在磁盘上不存在，filepath.EvalSymlinks 对
	// 不存在的路径会报错，realPath 的兜底分支这时回退成"仅 Abs，不解析"的路径，和
	// Profile 真正写进策略的"先解析 workDir 再拼 .git"不是同一个值——两条路径在
	// workDir 本身含符号链接的系统上（比如 macOS 的 /var -> /private/var）就会对不上。
	// 改成和 Profile 完全一样的计算顺序。
	resolvedGit := filepath.Join(realPath(workDir), ".git")
	mustContain(t, profile, "(deny file-write* (subpath \""+resolvedGit)
}

func TestProfileDeniesDataRootRead(t *testing.T) {
	workDir, tmpDir := t.TempDir(), t.TempDir()
	dataRoot := t.TempDir()
	e := &Executor{DataRoot: dataRoot}
	profile := e.Profile(workDir, tmpDir)
	resolved := realPath(dataRoot)
	mustContain(t, profile, resolved)
}

func TestIsolatedReturnsTrue(t *testing.T) {
	e := New("/work")
	if !e.Isolated() {
		t.Error("expected seatbelt executor to report Isolated() == true")
	}
}

func TestRealPathHandlesEmptyString(t *testing.T) {
	if got := realPath(""); got != "" {
		t.Errorf("expected realPath(\"\") to return empty string, got %q", got)
	}
}

func TestSbStrEscapesQuotesAndBackslashes(t *testing.T) {
	// 真实的 go test 失败在这里：这个断言本身写错了，不是 sbStr 的转义逻辑有
	// 问题。sbStr("a\"b\\c") 的正确输出是 `"a\"b\\c"`（转义后的引号是两个字符
	// `\"`），但 strings.Contains(body, `"`) 对这个正确结果也会返回 true——
	// 转义后的引号前面多了一个反斜杠，但它本身仍然包含一个裸的 `"` 字符，朴素的
	// 子串检查分不清"转义过的引号"和"没转义的引号"。改成检查"每个裸引号前面是否
	// 都有一个反斜杠"，这才是真正要验证的性质。
	//
	// 用真正的转义状态扫描（逐字符看前一个反斜杠本身是不是已经被消费掉），不是
	// 简单的"前一个字符是不是反斜杠"——否则 "\\\"" 这种"转义的反斜杠紧跟着一个
	// 没转义的引号"会被误判成引号被转义了。这次的测试输入碰不到这个边界情况，
	// 但写扫描逻辑时就该写对，不要留一个只是巧合跑得过的版本。
	got := sbStr(`a"b\c`)
	if !strings.HasPrefix(got, `"`) || !strings.HasSuffix(got, `"`) {
		t.Errorf("expected sbStr to wrap the value in quotes, got %q", got)
	}
	body := got[1 : len(got)-1]
	escaped := false
	for i := 0; i < len(body); i++ {
		if !escaped && body[i] == '"' {
			t.Errorf("found an unescaped quote at index %d in %q", i, got)
		}
		if body[i] == '\\' && !escaped {
			escaped = true
		} else {
			escaped = false
		}
	}
}

func mustContain(t *testing.T, haystack, needle string) {
	t.Helper()
	if !strings.Contains(haystack, needle) {
		t.Errorf("expected to find %q in profile:\n%s", needle, haystack)
	}
}

