// Package web 提供网页搜索和抓取（原样迁移 agentflow internal/web 的核心安全逻辑）。
// 抓取有 SSRF 防护：只允许 http/https，拒绝回环、内网、链路本地、云厂商元数据等地址，
// 并且在真正建立连接时再检查一次（防 DNS rebinding：先解析域名拿到 IP，再在连接阶段校验，
// 而不是只信任请求阶段看到的 Host 字符串）。这段安全逻辑是直接搬过来的，没有做任何削弱。
package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

var ErrBlockedAddr = errors.New("不允许访问内网或本机地址")

type Page struct {
	URL         string    `json:"url"`
	FinalURL    string    `json:"final_url"`
	Status      int       `json:"status"`
	ContentType string    `json:"content_type"`
	Title       string    `json:"title,omitempty"`
	Text        string    `json:"text"`
	Truncated   bool      `json:"truncated,omitempty"`
	FetchedAt   time.Time `json:"fetched_at"`
}

type Fetcher struct {
	Client    *http.Client
	MaxBytes  int64 // 下载上限，默认 2MB
	MaxChars  int   // 返回给模型的正文字数上限，默认 20000
	UserAgent string
	// AllowPrivate 仅用于测试，生产环境不要打开
	AllowPrivate bool
}

func NewFetcher() *Fetcher {
	f := &Fetcher{MaxBytes: 2 << 20, MaxChars: 20000, UserAgent: "loom/0.1 (+research bot)"}
	dialer := &net.Dialer{Timeout: 10 * time.Second, Control: f.control}
	f.Client = &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			Proxy:                 nil, // 不走代理：代理会绕过地址检查
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 15 * time.Second,
			MaxIdleConns:          20,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("重定向次数太多")
			}
			return checkURL(req.URL)
		},
	}
	return f
}

// control 在建立 TCP 连接前检查真实 IP（DNS 解析之后），防止解析到内网
// （这一步堵住 DNS rebinding：攻击者让域名第一次解析到合法 IP 通过 checkURL 检查，
// 实际连接时却解析到内网地址，这里会在真正连接前再查一次）。
func (f *Fetcher) control(_, address string, _ syscall.RawConn) error {
	if f.AllowPrivate {
		return nil
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return ErrBlockedAddr
	}
	if blocked(ip) {
		return fmt.Errorf("%w：%s", ErrBlockedAddr, ip)
	}
	return nil
}

func checkURL(u *url.URL) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("只支持 http / https，不支持 %q", u.Scheme)
	}
	if u.User != nil {
		return errors.New("URL 里不能带用户名和密码")
	}
	h := strings.ToLower(u.Hostname())
	if h == "" || h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") ||
		strings.HasSuffix(h, ".internal") || h == "metadata.google.internal" {
		return ErrBlockedAddr
	}
	if ip, err := netip.ParseAddr(h); err == nil && blocked(ip) {
		return ErrBlockedAddr
	}
	return nil
}

func blocked(ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

var blockedPrefixes = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{"100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15",
		"198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "64:ff9b::/96", "2001:db8::/32"} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

func (f *Fetcher) Fetch(ctx context.Context, raw string) (Page, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return Page{}, fmt.Errorf("URL 不合法：%w", err)
	}
	if !f.AllowPrivate {
		if err := checkURL(u); err != nil {
			return Page{}, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Page{}, err
	}
	req.Header.Set("User-Agent", f.UserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain,application/json;q=0.9,*/*;q=0.5")
	resp, err := f.Client.Do(req)
	if err != nil {
		return Page{}, err
	}
	defer resp.Body.Close()
	ct, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	p := Page{URL: raw, FinalURL: resp.Request.URL.String(), Status: resp.StatusCode, ContentType: ct, FetchedAt: time.Now()}
	if !textual(ct) {
		return p, fmt.Errorf("不支持的内容类型 %q（只抓取网页和文本）", ct)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, f.MaxBytes+1))
	if err != nil {
		return p, err
	}
	if int64(len(body)) > f.MaxBytes {
		body, p.Truncated = body[:f.MaxBytes], true
	}
	s := string(body)
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "�")
	}
	if strings.Contains(ct, "html") {
		p.Title, s = ExtractText(s)
	}
	if r := []rune(s); len(r) > f.MaxChars {
		s, p.Truncated = string(r[:f.MaxChars]), true
	}
	p.Text = s
	if resp.StatusCode >= 400 {
		return p, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return p, nil
}

func textual(ct string) bool {
	return ct == "" || strings.HasPrefix(ct, "text/") || strings.Contains(ct, "html") ||
		strings.Contains(ct, "json") || strings.Contains(ct, "xml")
}

var (
	reDrop    = dropTags("script", "style", "noscript", "svg", "template", "iframe", "head")
	reComment = regexp.MustCompile(`(?s)<!--.*?-->`)
	reTitle   = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	reBlock   = regexp.MustCompile(`(?i)</?(p|div|br|li|tr|h[1-6]|section|article|header|footer|table|ul|ol)\b[^>]*>`)
	reTag     = regexp.MustCompile(`(?s)<[^>]+>`)
	reSpaces  = regexp.MustCompile(`[ \t\f\r]+`)
	reLines   = regexp.MustCompile(`\n\s*\n+`)
)

// ExtractText 粗略地把 HTML 转成可读文本（不执行脚本）。
func ExtractText(h string) (title, text string) {
	if m := reTitle.FindStringSubmatch(h); m != nil {
		title = strings.TrimSpace(unescape(reTag.ReplaceAllString(m[1], "")))
	}
	h = reComment.ReplaceAllString(h, "")
	for _, re := range reDrop {
		h = re.ReplaceAllString(h, " ")
	}
	h = reBlock.ReplaceAllString(h, "\n")
	h = reTag.ReplaceAllString(h, " ")
	h = unescape(h)
	h = reSpaces.ReplaceAllString(h, " ")
	var lines []string
	for _, l := range strings.Split(h, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	return title, reLines.ReplaceAllString(strings.Join(lines, "\n"), "\n")
}

func dropTags(tags ...string) []*regexp.Regexp {
	out := make([]*regexp.Regexp, 0, len(tags))
	for _, t := range tags {
		out = append(out, regexp.MustCompile(`(?is)<`+t+`\b[^>]*>.*?</\s*`+t+`\s*>`))
	}
	return out
}

var entities = strings.NewReplacer("&nbsp;", " ", "&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`,
	"&#39;", "'", "&apos;", "'", "&mdash;", "—", "&ndash;", "–", "&hellip;", "…", "&euro;", "€", "&yen;", "¥")

func unescape(s string) string { return entities.Replace(s) }
