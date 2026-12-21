package ai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"

	"github.com/OrionG-hub/laowangbot/internal/httpx"
)

const (
	aiMaxWebURLs     = 2
	aiMaxWebBytes    = 2 << 20
	aiMaxWebRunes    = 15000
	aiWebFetchTimout = 8 * time.Second
)

var (
	aiURLPattern = regexp.MustCompile(`https?://[^\s<>\]）】"'` + "`" + `]+`)
	skipWebExts  = map[string]bool{
		".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".svg": true,
		".mp4": true, ".webm": true, ".mov": true, ".mp3": true, ".ogg": true, ".wav": true,
		".zip": true, ".tar": true, ".gz": true, ".rar": true, ".7z": true, ".exe": true,
		".apk": true, ".dmg": true, ".pdf": true, ".iso": true,
	}
	cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")
	errSSRF     = errors.New("blocked non-public address")
)

func isBlockedIP(addr netip.Addr) bool {
	if addr.Is4In6() {
		addr = addr.Unmap()
	}
	return !addr.IsValid() ||
		addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() ||
		cgnatPrefix.Contains(addr)
}

func safeDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return nil, errors.New("dns resolution failed")
	}
	for _, ip := range ips {
		if isBlockedIP(ip) {
			return nil, errSSRF
		}
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
}

var webClient = &http.Client{
	Timeout: aiWebFetchTimout,
	Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           safeDialContext,
		TLSHandshakeTimeout:   5 * time.Second,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       15 * time.Second,
		ResponseHeaderTimeout: 6 * time.Second,
	},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return errors.New("too many redirects")
		}
		if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
			return errors.New("unsupported scheme")
		}
		if ip, err := netip.ParseAddr(req.URL.Hostname()); err == nil && isBlockedIP(ip) {
			return errSSRF
		}
		return nil
	},
}

func extractFetchableURLs(texts ...string) []string {
	var out []string
	seen := map[string]bool{}
	for _, text := range texts {
		for _, raw := range aiURLPattern.FindAllString(text, -1) {
			raw = strings.TrimRight(raw, ".,;:!?)]}。，；：！？")
			parsed, err := url.Parse(raw)
			if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
				continue
			}
			host := strings.ToLower(parsed.Hostname())
			if host == "t.me" || host == "telegram.me" || host == "telegram.dog" {
				continue
			}
			if ip, err := netip.ParseAddr(host); err == nil && isBlockedIP(ip) {
				continue
			}
			if skipWebExts[strings.ToLower(filepath.Ext(parsed.Path))] {
				continue
			}
			clean := parsed.String()
			if seen[clean] {
				continue
			}
			seen[clean] = true
			out = append(out, clean)
			if len(out) >= aiMaxWebURLs {
				return out
			}
		}
	}
	return out
}

// fetchURLContexts 从文本中提取最多 2 个公开网页链接并抓取正文摘要（带 SSRF 防护）。
func fetchURLContexts(ctx context.Context, texts ...string) string {
	urls := extractFetchableURLs(texts...)
	if len(urls) == 0 {
		return ""
	}
	var blocks []string
	for _, link := range urls {
		title, content, err := fetchWebPage(ctx, webClient, link)
		if err != nil || strings.TrimSpace(content) == "" {
			continue
		}
		header := "[网页: " + link + "]"
		if title != "" {
			header = "[网页: " + title + " (" + link + ")]"
		}
		blocks = append(blocks, header+"\n"+content)
	}
	return strings.Join(blocks, "\n\n")
}

func fetchWebPage(ctx context.Context, client *http.Client, target string) (title, text string, err error) {
	reqCtx, cancel := context.WithTimeout(ctx, aiWebFetchTimout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", httpx.UserAgent)
	req.Header.Set("Accept", "text/html,text/plain,text/markdown,application/json;q=0.9,*/*;q=0.1")
	resp, err := client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, aiMaxWebBytes+1))
	if err != nil || len(body) > aiMaxWebBytes {
		return "", "", errors.New("body too large or unreadable")
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	switch {
	case strings.Contains(ct, "text/html") || strings.Contains(ct, "application/xhtml"):
		title, text = extractHTMLText(body)
	case strings.Contains(ct, "text/plain"), strings.Contains(ct, "text/markdown"), strings.Contains(ct, "application/json"):
		if utf8.Valid(body) {
			text = strings.TrimSpace(string(body))
		}
	default:
		return "", "", errors.New("unsupported content type")
	}
	if runes := []rune(text); len(runes) > aiMaxWebRunes {
		text = string(runes[:aiMaxWebRunes]) + "\n...(网页内容已截断)"
	}
	return title, text, nil
}

func extractHTMLText(raw []byte) (title, text string) {
	doc, err := html.Parse(strings.NewReader(string(raw)))
	if err != nil {
		return "", ""
	}
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch strings.ToLower(n.Data) {
			case "script", "style", "noscript", "svg", "nav", "footer", "aside":
				return
			case "title":
				if n.FirstChild != nil && title == "" {
					title = strings.TrimSpace(n.FirstChild.Data)
				}
				return
			case "p", "div", "br", "li", "h1", "h2", "h3", "h4", "h5", "h6", "tr", "blockquote", "pre":
				if b.Len() > 0 {
					b.WriteByte('\n')
				}
			}
		}
		if n.Type == html.TextNode {
			s := strings.Join(strings.Fields(n.Data), " ")
			if s != "" {
				if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
					b.WriteByte(' ')
				}
				b.WriteString(s)
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
	var lines []string
	for _, line := range strings.Split(b.String(), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			lines = append(lines, line)
		}
	}
	return title, strings.Join(lines, "\n")
}
