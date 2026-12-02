// Package facts 把 sqlite.Store 的简单 Put/Get/ListFacts 适配成 api.FactStore，
// 供场景包通过 api.Env.Facts 使用（文档第 13.3 节：这是未来"会话日志之上的索引视图"的
// 临时实现，先保证接口稳定，内部存储方式以后可以换）。
package facts

import (
	"context"
	"encoding/json"

	"github.com/thkx/loom/kernel/api"
)

// Row 和 sqlite.FactRow 字段一一对应，用来避免这个包反向 import sqlite 包。
type Row struct {
	Key     string
	Value   json.RawMessage
	Source  string
	Agent   string
	Version int
}

// Backend 是本包依赖的最小存储能力，sqlite.Store 满足这个接口
// （方法名不同：ListFacts 而不是 List，是为了不跟 api.FactStore.List 的签名冲突）。
type Backend interface {
	Put(job, key string, value json.RawMessage, source, agent string) (int, error)
	Get(job, key string) (json.RawMessage, int, bool, error)
	ListFacts(job, prefix string) ([]Row, error)
}

// Adapter 实现 api.FactStore，内部转发给 Backend。
type Adapter struct{ Backend Backend }

func (a Adapter) Put(ctx context.Context, job string, f api.Fact) (int, error) {
	return a.Backend.Put(job, f.Key, f.Value, f.Source, f.Agent)
}

func (a Adapter) Get(ctx context.Context, job, key string) (api.Fact, bool, error) {
	v, ver, ok, err := a.Backend.Get(job, key)
	if err != nil || !ok {
		return api.Fact{}, ok, err
	}
	return api.Fact{Key: key, Value: v, Version: ver}, true, nil
}

func (a Adapter) List(ctx context.Context, job, prefix string) ([]api.Fact, error) {
	rows, err := a.Backend.ListFacts(job, prefix)
	if err != nil {
		return nil, err
	}
	out := make([]api.Fact, 0, len(rows))
	for _, r := range rows {
		out = append(out, api.Fact{Key: r.Key, Value: r.Value, Source: r.Source, Agent: r.Agent, Version: r.Version})
	}
	return out, nil
}
