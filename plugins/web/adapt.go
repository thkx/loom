package web

import (
	"context"

	"github.com/thkx/loom/kernel/api"
)

// FetcherAdapter 把 *Fetcher 包成 api.Fetcher，供场景包通过 api.Env 使用，
// 不让场景包直接 import 这个具体实现（文档第 3 节"核心通过 Env 下发能力"的思路）。
type FetcherAdapter struct{ F *Fetcher }

func (a FetcherAdapter) Fetch(ctx context.Context, u string) (api.Page, error) {
	p, err := a.F.Fetch(ctx, u)
	return api.Page{URL: p.URL, FinalURL: p.FinalURL, Title: p.Title, Text: p.Text,
		Status: p.Status, Truncated: p.Truncated}, err
}

// SearcherAdapter 把 Searcher 包成 api.Searcher。
type SearcherAdapter struct{ S Searcher }

func (a SearcherAdapter) Search(ctx context.Context, q string, n int) ([]api.SearchResult, error) {
	rs, err := a.S.Search(ctx, q, n)
	if err != nil {
		return nil, err
	}
	out := make([]api.SearchResult, 0, len(rs))
	for _, r := range rs {
		out = append(out, api.SearchResult{Title: r.Title, URL: r.URL, Snippet: r.Snippet})
	}
	return out, nil
}
