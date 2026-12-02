// Package mcp 的 elicitation 支持：MCP 服务器可以反过来向用户提问（表单或一个链接），
// 原样迁移 agentflow internal/mcp/elicit.go 的解析和校验逻辑。由上层（main.go 装配时）
// 实现 Elicitor 接口把问题交给真正的用户（终端 / Web 卡片），这里只管协议层的
// 解析、校验、和"没配置 Elicitor 就按取消处理"。
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
)

// Elicitor 把 MCP 服务器的 elicitation 请求交给用户。由调用方实现；为 nil 时
// 客户端不声明 elicitation 能力，服务器发来的请求会被自动拒绝（见 elicit 方法）。
type Elicitor interface {
	Elicit(ctx context.Context, server string, req ElicitRequest) (ElicitResult, error)
}

// ElicitRequest 是解析后的 elicitation/create 请求。
type ElicitRequest struct {
	Mode    string // form | url
	Message string
	Fields  []ElicitField // form 模式下的字段
	URL     string        // url 模式下要打开的链接
}

type ElicitField struct {
	Name, Title, Description, Type, Format string // Type: string | number | integer | boolean | enum | multi
	Required                               bool
	Enum, EnumTitles                       []string
	Default                                any
	Min, Max                               *float64
	MinLen, MaxLen                         *int
}

// ElicitResult 是用户的回复：Action 是 accept / decline / cancel。
type ElicitResult struct {
	Action  string         `json:"action"`
	Content map[string]any `json:"content,omitempty"`
}

// elicitCaps 客户端声明支持表单和链接两种模式（initialize/Capabilities 用）。
var elicitCaps = map[string]any{"form": map[string]any{}, "url": map[string]any{}}

// parseElicit 解析并校验 elicitation 参数；不合规的请求（嵌套对象、非 http(s) 链接等）
// 直接返回错误，调用方应该把这种情况当作"拒绝"而不是展示给用户。
func parseElicit(raw json.RawMessage) (ElicitRequest, error) {
	var p struct {
		Mode            string          `json:"mode"`
		Message         string          `json:"message"`
		URL             string          `json:"url"`
		RequestedSchema json.RawMessage `json:"requestedSchema"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return ElicitRequest{}, err
	}
	r := ElicitRequest{Mode: p.Mode, Message: strings.TrimSpace(p.Message)}
	if r.Mode == "" {
		r.Mode = "form" // 省略 mode 等同于表单
	}
	switch r.Mode {
	case "url":
		u, err := url.Parse(strings.TrimSpace(p.URL))
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return r, errors.New("链接模式的 url 必须是 http(s) 地址")
		}
		if u.User != nil {
			return r, errors.New("链接里不能带用户名和密码")
		}
		r.URL = u.String()
		return r, nil
	case "form":
		var sch struct {
			Type       string                     `json:"type"`
			Properties map[string]json.RawMessage `json:"properties"`
			Required   []string                   `json:"required"`
		}
		if len(p.RequestedSchema) > 0 {
			if err := json.Unmarshal(p.RequestedSchema, &sch); err != nil {
				return r, fmt.Errorf("requestedSchema 不合法：%w", err)
			}
		}
		if len(sch.Properties) > 50 {
			return r, errors.New("表单字段太多")
		}
		required := map[string]bool{}
		for _, n := range sch.Required {
			required[n] = true
		}
		names := make([]string, 0, len(sch.Properties))
		for n := range sch.Properties {
			names = append(names, n)
		}
		sort.Strings(names) // JSON 对象无序：按名称排，保证每次展示一致
		for _, n := range names {
			f, err := parseElicitField(n, sch.Properties[n])
			if err != nil {
				return r, err
			}
			f.Required = required[n]
			r.Fields = append(r.Fields, f)
		}
		return r, nil
	}
	return r, fmt.Errorf("不支持的 elicitation 模式 %q", r.Mode)
}

func parseElicitField(name string, raw json.RawMessage) (ElicitField, error) {
	var s struct {
		Type        string   `json:"type"`
		Title       string   `json:"title"`
		Description string   `json:"description"`
		Format      string   `json:"format"`
		Enum        []string `json:"enum"`
		OneOf       []struct {
			Const string `json:"const"`
			Title string `json:"title"`
		} `json:"oneOf"`
		Items *struct {
			Enum  []string `json:"enum"`
			AnyOf []struct {
				Const string `json:"const"`
				Title string `json:"title"`
			} `json:"anyOf"`
		} `json:"items"`
		Default   any      `json:"default"`
		Minimum   *float64 `json:"minimum"`
		Maximum   *float64 `json:"maximum"`
		MinLength *int     `json:"minLength"`
		MaxLength *int     `json:"maxLength"`
		MinItems  *int     `json:"minItems"`
		MaxItems  *int     `json:"maxItems"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return ElicitField{}, fmt.Errorf("字段 %s：%w", name, err)
	}
	f := ElicitField{Name: name, Title: s.Title, Description: s.Description, Format: s.Format, Default: s.Default,
		Min: s.Minimum, Max: s.Maximum, MinLen: s.MinLength, MaxLen: s.MaxLength}
	switch s.Type {
	case "string":
		switch {
		case len(s.Enum) > 0:
			f.Type, f.Enum = "enum", s.Enum
		case len(s.OneOf) > 0:
			f.Type = "enum"
			for _, o := range s.OneOf {
				f.Enum, f.EnumTitles = append(f.Enum, o.Const), append(f.EnumTitles, o.Title)
			}
		default:
			f.Type = "string"
		}
	case "number", "integer", "boolean":
		f.Type = s.Type
	case "array":
		if s.Items == nil {
			return f, fmt.Errorf("字段 %s：数组只支持多选枚举", name)
		}
		f.Type, f.MinLen, f.MaxLen = "multi", s.MinItems, s.MaxItems
		if len(s.Items.Enum) > 0 {
			f.Enum = s.Items.Enum
		}
		for _, o := range s.Items.AnyOf {
			f.Enum, f.EnumTitles = append(f.Enum, o.Const), append(f.EnumTitles, o.Title)
		}
		if len(f.Enum) == 0 {
			return f, fmt.Errorf("字段 %s：数组只支持多选枚举", name)
		}
	default:
		return f, fmt.Errorf("字段 %s：不支持的类型 %q（只允许基本类型的扁平表单）", name, s.Type)
	}
	if len(f.EnumTitles) > 0 && len(f.EnumTitles) != len(f.Enum) {
		f.EnumTitles = nil
	}
	return f, nil
}

// elicit 校验并交给用户；没有配置 Elicitor 时按"取消"处理，不合规的请求直接拒绝
// （不展示给用户——这种请求本身就是协议层面的问题，不是用户要做的决定）。
func (c *Client) elicit(ctx context.Context, params json.RawMessage) (ElicitResult, error) {
	if c.elicitor == nil {
		return ElicitResult{Action: "cancel"}, nil
	}
	req, err := parseElicit(params)
	if err != nil {
		return ElicitResult{Action: "decline"}, nil
	}
	res, err := c.elicitor.Elicit(ctx, c.name, req)
	if err != nil {
		if ctx.Err() != nil {
			return ElicitResult{}, ctx.Err()
		}
		return ElicitResult{Action: "cancel"}, nil
	}
	if res.Action != "accept" || req.Mode == "url" {
		res.Content = nil // 链接模式和拒绝/取消都不带内容
	}
	return res, nil
}
