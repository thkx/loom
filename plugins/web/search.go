package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Result struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

// Searcher 是可替换的搜索后端（原 agentflow internal/web.Searcher）。
type Searcher interface {
	Name() string
	Search(ctx context.Context, query string, n int) ([]Result, error)
}

// SearchConfig 配置搜索后端。本次补上了 Brave/Tavily 两个商用 API（原样迁移 agentflow
// internal/web/search.go），SearXNG（自建、免费、不需要 key）保留为默认推荐——Searcher
// 接口本身早就是可替换的，这里只是把之前"留给后续阶段"的两个实现填进去。
type SearchConfig struct {
	Provider string // searxng | brave | tavily | none
	BaseURL  string // searxng 的地址
	APIKey   string // brave / tavily 的 key
}

func NewSearcher(c SearchConfig) (Searcher, error) {
	hc := &http.Client{Timeout: 20 * time.Second}
	switch c.Provider {
	case "", "none":
		return nil, nil
	case "searxng":
		if c.BaseURL == "" {
			return nil, fmt.Errorf("searxng 需要 base_url")
		}
		return searxng{base: strings.TrimRight(c.BaseURL, "/"), hc: hc}, nil
	case "brave":
		if c.APIKey == "" {
			return nil, fmt.Errorf("brave 需要 API key")
		}
		return brave{key: c.APIKey, hc: hc}, nil
	case "tavily":
		if c.APIKey == "" {
			return nil, fmt.Errorf("tavily 需要 API key")
		}
		return tavily{key: c.APIKey, hc: hc}, nil
	}
	return nil, fmt.Errorf("未知的搜索服务 %q（可选 searxng / brave / tavily / none）", c.Provider)
}

func getJSON(ctx context.Context, hc *http.Client, req *http.Request, out any) error {
	resp, err := hc.Do(req.WithContext(ctx))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != 200 {
		n := len(b)
		if n > 300 {
			n = 300
		}
		return fmt.Errorf("搜索服务返回 HTTP %d：%s", resp.StatusCode, strings.TrimSpace(string(b[:n])))
	}
	return json.Unmarshal(b, out)
}

func clampN(n int) int {
	if n <= 0 {
		return 8
	}
	if n > 20 {
		return 20
	}
	return n
}

// ---- SearXNG（可自建，免费）：GET {base}/search?q=...&format=json ----
type searxng struct {
	base string
	hc   *http.Client
}

func (searxng) Name() string { return "searxng" }

func (s searxng) Search(ctx context.Context, q string, n int) ([]Result, error) {
	req, err := http.NewRequest("GET", s.base+"/search?format=json&q="+url.QueryEscape(q), nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		Results []struct{ Title, URL, Content string } `json:"results"`
	}
	if err := getJSON(ctx, s.hc, req, &out); err != nil {
		return nil, err
	}
	var rs []Result
	for _, r := range out.Results {
		if len(rs) >= clampN(n) {
			break
		}
		rs = append(rs, Result{Title: r.Title, URL: r.URL, Snippet: r.Content})
	}
	return rs, nil
}

// ---- Brave Search API：https://api.search.brave.com ----
// 原样迁移 agentflow internal/web/search.go 的实现：GET 请求带 X-Subscription-Token 头。
type brave struct {
	key string
	hc  *http.Client
}

func (brave) Name() string { return "brave" }

func (b brave) Search(ctx context.Context, q string, n int) ([]Result, error) {
	req, err := http.NewRequest("GET", fmt.Sprintf("https://api.search.brave.com/res/v1/web/search?q=%s&count=%d",
		url.QueryEscape(q), clampN(n)), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Subscription-Token", b.key)
	var out struct {
		Web struct {
			Results []struct {
				Title, URL, Description string
			} `json:"results"`
		} `json:"web"`
	}
	if err := getJSON(ctx, b.hc, req, &out); err != nil {
		return nil, err
	}
	var rs []Result
	for _, r := range out.Web.Results {
		rs = append(rs, Result{Title: r.Title, URL: r.URL, Snippet: r.Description})
	}
	return rs, nil
}

// ---- Tavily：https://api.tavily.com ----
// 原样迁移 agentflow internal/web/search.go 的实现：POST JSON body，Bearer token 鉴权。
type tavily struct {
	key string
	hc  *http.Client
}

func (tavily) Name() string { return "tavily" }

func (t tavily) Search(ctx context.Context, q string, n int) ([]Result, error) {
	body, err := json.Marshal(map[string]any{"query": q, "max_results": clampN(n)})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest("POST", "https://api.tavily.com/search", strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+t.key)
	var out struct {
		Results []struct{ Title, URL, Content string } `json:"results"`
	}
	if err := getJSON(ctx, t.hc, req, &out); err != nil {
		return nil, err
	}
	var rs []Result
	for _, r := range out.Results {
		rs = append(rs, Result{Title: r.Title, URL: r.URL, Snippet: r.Content})
	}
	return rs, nil
}
