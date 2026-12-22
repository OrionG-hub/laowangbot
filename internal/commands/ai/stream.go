package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gotd/td/tg"

	"github.com/OrionG-hub/laowangbot/internal/bot"
	"github.com/OrionG-hub/laowangbot/internal/command"
	"github.com/OrionG-hub/laowangbot/internal/commands/kit"
	"github.com/OrionG-hub/laowangbot/internal/httpx"
)

var streamClient = &http.Client{
	Transport: http.DefaultTransport.(*http.Transport).Clone(),
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return errors.New("too many redirects")
		}
		first := via[0].URL
		if !strings.EqualFold(req.URL.Host, first.Host) || (first.Scheme == "https" && req.URL.Scheme != "https") {
			return errCheckRedirect
		}
		return nil
	},
}

func isRetriableAIError(err error) bool {
	if err == nil {
		return false
	}
	if status := statusOf(err); status > 0 {
		return status == 408 || status == 429 || status >= 500
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	// 非 HTTP 状态错误中，仅传输/超时类错误重试；参数错误/策略错误不重试
	if _, isUser := kit.IsUserError(err); isUser {
		msg := err.Error()
		return strings.Contains(msg, "AI 请求失败") ||
			strings.Contains(msg, "请求过于频繁") ||
			strings.Contains(msg, "超时") ||
			strings.Contains(msg, "网络请求失败")
	}
	return true
}

func (c aiConfig) fallbackCandidates(primaryTag string) []string {
	seen := map[string]bool{primaryTag: true}
	var out []string
	var source []string
	if len(c.Fallbacks) > 0 {
		source = c.Fallbacks
	} else if c.AutoFallback {
		source = c.sortedTags()
	}
	for _, tag := range source {
		if seen[tag] {
			continue
		}
		prov, ok := c.Configs[tag]
		if !ok || prov.Models["chat"] == "" {
			continue
		}
		seen[tag] = true
		out = append(out, tag)
	}
	return out
}

func aiCallStream(ctx context.Context, request *aiRequest, onDelta func(string)) (string, []aiSource, error) {
	target := request.URL
	switch request.Format {
	case formatGemini:
		target = strings.Replace(target, ":generateContent", ":streamGenerateContent", 1)
		if parsed, err := url.Parse(target); err == nil {
			q := parsed.Query()
			q.Set("alt", "sse")
			parsed.RawQuery = q.Encode()
			target = parsed.String()
		}
	case formatAnthropic:
		request.Body["stream"] = true
	}

	encoded, err := json.Marshal(request.Body)
	if err != nil {
		return "", nil, err
	}
	timeout := request.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, target, bytes.NewReader(encoded))
	if err != nil {
		return "", nil, kit.Fail("AI 请求失败：" + httpx.Reason(err))
	}
	for k, v := range request.Headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Accept", "text/event-stream, application/json")

	resp, err := streamClient.Do(req)
	if err != nil {
		return "", nil, kit.Fail("AI 请求失败：" + httpx.Reason(err))
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return "", nil, &httpStatusError{Status: resp.StatusCode, err: kit.Fail(HTTPFailure(resp.StatusCode, body, request.Provider.Key))}
	}

	// 若服务端实际返回了普通 JSON（未按 SSE 推送），回退到整包解析。
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if !strings.Contains(ct, "text/event-stream") && strings.Contains(ct, "application/json") {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, aiResponseLimit+1))
		if err != nil || int64(len(raw)) > aiResponseLimit {
			return "", nil, kit.Fail("AI 响应过大或读取失败")
		}
		text, err := parseChatText(raw, request.Format, request.Provider.Key)
		if err != nil {
			return "", nil, err
		}
		payloads, _ := Payloads(raw)
		return text, extractSourcesFromPayloads(payloads, request.Format), nil
	}

	reader := bufio.NewReaderSize(io.LimitReader(resp.Body, aiResponseLimit), 64<<10)
	var textBuf strings.Builder
	var nonSSE bytes.Buffer
	var payloads []map[string]any
	sawSSE := false

	for {
		line, readErr := reader.ReadString('\n')
		if len(line) > 0 {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "data:") {
				sawSSE = true
				data := strings.TrimSpace(trimmed[5:])
				if data != "" && data != "[DONE]" {
					var payload map[string]any
					if json.Unmarshal([]byte(data), &payload) == nil {
						if aiProviderFailed(payload) {
							return "", nil, providerFailure(payload, request.Provider.Key)
						}
						payloads = append(payloads, payload)
						if delta := extractStreamDelta(payload, request.Format); delta != "" {
							textBuf.WriteString(delta)
							if onDelta != nil {
								onDelta(textBuf.String())
							}
						}
					}
				}
			} else if !sawSSE {
				nonSSE.WriteString(line)
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return "", nil, kit.Fail("AI 流式读取失败：" + httpx.Reason(readErr))
		}
	}

	if !sawSSE && nonSSE.Len() > 0 {
		raw := nonSSE.Bytes()
		text, err := parseChatText(raw, request.Format, request.Provider.Key)
		if err != nil {
			return "", nil, err
		}
		ps, _ := Payloads(raw)
		return text, extractSourcesFromPayloads(ps, request.Format), nil
	}

	finalText := strings.TrimSpace(textBuf.String())
	if finalText == "" && len(payloads) > 0 {
		// 兼容流式事件未带 delta、仅在完成事件中给出全文的情况
		var lines []string
		for _, p := range payloads {
			b, _ := json.Marshal(p)
			lines = append(lines, "data: "+string(b))
		}
		parsed, err := parseChatText([]byte(strings.Join(lines, "\n")), request.Format, request.Provider.Key)
		if err != nil {
			return "", nil, err
		}
		finalText = parsed
	}
	if finalText == "" {
		return "", nil, kit.Fail("AI 返回内容为空")
	}
	if kit.UTF16Len(finalText) > aiOutputLimit {
		return "", nil, kit.Fail("AI 输出超出长度限制")
	}
	return finalText, extractSourcesFromPayloads(payloads, request.Format), nil
}

func extractStreamDelta(payload map[string]any, format string) string {
	switch format {
	case formatGemini:
		candidate := ObjectOf(FirstOf(ListOf(geminiRoot(payload)["candidates"])))
		var parts []string
		for _, part := range ListOf(ObjectOf(candidate["content"])["parts"]) {
			if t := StringOf(ObjectOf(part)["text"]); t != "" {
				parts = append(parts, t)
			}
		}
		return strings.Join(parts, "")
	case formatAnthropic:
		if payload["type"] == "content_block_delta" {
			return StringOf(ObjectOf(payload["delta"])["text"])
		}
		return ""
	default:
		if payload["type"] == "response.output_text.delta" {
			return StringOf(payload["delta"])
		}
		choice := ObjectOf(FirstOf(ListOf(payload["choices"])))
		return aiContentText(ObjectOf(choice["delta"])["content"])
	}
}

func chatTextStream(ctx context.Context, cfg aiConfig, sel aiSelection, text, systemPrompt string, options chatOptions, onDelta func(string)) (string, error) {
	request, err := buildChatRequest(cfg, sel, text, systemPrompt, options)
	if err != nil {
		return "", err
	}
	if onDelta != nil && request.Provider.Stream {
		out, _, err := aiCallStream(ctx, request, onDelta)
		return out, err
	}
	raw, err := aiCall(ctx, request)
	if err != nil {
		return "", err
	}
	return parseChatText(raw, request.Format, request.Provider.Key)
}

// askWithFallback 执行一次问答（默认联网搜索，必要时回退普通对话），
// 未强制指定 -m tag 且遇到可重试错误（429/5xx/超时）时按 fallback 队列切换节点。
func askWithFallback(ctx context.Context, cfg aiConfig, primary aiSelection, forceSearch, explicitTag bool, userText, systemPrompt string, options chatOptions, onDelta func(string)) (string, []aiSource, string, error) {
	runOne := func(sel aiSelection) (string, []aiSource, string, error) {
		provider, ok := cfg.Configs[sel.Tag]
		kind := ""
		if ok {
			kind = resolveProviderType(provider)
		}
		if forceSearch {
			return searchTextWithPrompt(ctx, cfg, sel, "请先用 ai model search 选择搜索模型", userText, systemPrompt, options, onDelta)
		}
		if ok && kind != "doubao" && kind != "moonshot" && kind != "anthropic" {
			answer, sources, model, err := searchTextWithPrompt(ctx, cfg, sel, "请先用 ai model chat 选择对话模型", userText, systemPrompt, options, onDelta)
			if err != nil && kind != "gemini" && (statusOf(err) == 400 || statusOf(err) == 422) {
				answer, err = chatTextStream(ctx, cfg, sel, userText, systemPrompt, options, onDelta)
				return answer, nil, sel.Model, err
			}
			return answer, sources, model, err
		}
		answer, err := chatTextStream(ctx, cfg, sel, userText, systemPrompt, options, onDelta)
		return answer, nil, sel.Model, err
	}

	answer, sources, model, err := runOne(primary)
	if err == nil || explicitTag || !isRetriableAIError(err) {
		return answer, sources, model, err
	}

	candidates := cfg.fallbackCandidates(primary.Tag)
	lastErr := err
	for _, tag := range candidates {
		if ctx.Err() != nil {
			return "", nil, "", ctx.Err()
		}
		prov := cfg.Configs[tag]
		fbSel := aiSelection{
			Tag:       tag,
			Model:     prov.Models["chat"],
			Reasoning: primary.Reasoning,
			Tier:      primary.Tier,
		}
		if forceSearch && prov.Models["search"] != "" {
			fbSel.Model = prov.Models["search"]
		}
		if fbSel.Model == "" {
			continue
		}
		ans, srcs, m, fbErr := runOne(fbSel)
		if fbErr == nil {
			return ans, srcs, m + " (fallback: " + tag + ")", nil
		}
		lastErr = fbErr
		if !isRetriableAIError(fbErr) {
			break
		}
	}
	return "", nil, "", lastErr
}

// livePreview 对流式增量做节流编辑，避免触发 Telegram 限流。
type livePreview struct {
	mu        sync.Mutex
	inv       *command.Invocation
	title     string
	hasMedia  bool
	tempMsgID int
	lastEdit  time.Time
	lastLen   int
	disabled  bool
}

func newLivePreview(_ context.Context, inv *command.Invocation, title string) *livePreview {
	hasMedia := false
	if inv != nil && inv.Message != nil && inv.Message.Raw != nil {
		_, hasMedia = inv.Message.Raw.GetMedia()
	}
	return &livePreview{
		inv:      inv,
		title:    title,
		hasMedia: hasMedia,
	}
}

func (p *livePreview) onDelta(partial string) {
	if p == nil || p.inv == nil || p.inv.Client == nil {
		return
	}
	p.mu.Lock()
	if p.disabled {
		p.mu.Unlock()
		return
	}
	now := time.Now()
	curLen := utf8.RuneCountInString(partial)
	if curLen-p.lastLen < 20 && !p.lastEdit.IsZero() {
		p.mu.Unlock()
		return
	}
	if !p.lastEdit.IsZero() && now.Sub(p.lastEdit) < 1800*time.Millisecond {
		p.mu.Unlock()
		return
	}
	p.lastEdit = now
	p.lastLen = curLen
	p.mu.Unlock()

	display := strings.TrimSpace(partial)
	if runes := []rune(display); len(runes) > 3500 {
		display = string(runes[:3500]) + "…"
	}
	if display == "" {
		return
	}
	header := p.title
	if header == "" {
		header = aiWorkingText
	}
	text := header + "\n\n" + display + "▍"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var err error
	if p.hasMedia {
		peer, perr := p.inv.Client.InputPeer(p.inv.Message.Peer)
		if perr != nil {
			return
		}
		p.mu.Lock()
		tempID := p.tempMsgID
		p.mu.Unlock()
		if tempID == 0 {
			id, serr := p.inv.Client.SendText(ctx, peer, text, bot.SendOptions{ReplyTo: p.inv.Message.ID})
			if serr == nil {
				p.mu.Lock()
				p.tempMsgID = id
				p.mu.Unlock()
			}
			err = serr
		} else {
			req := &tg.MessagesEditMessageRequest{Peer: peer, ID: tempID, NoWebpage: true}
			req.SetMessage(text)
			_, err = p.inv.Client.API().MessagesEditMessage(ctx, req)
		}
	} else {
		err = p.inv.EditText(ctx, text)
	}
	if err != nil {
		if _, isFlood := bot.FloodWait(err); isFlood {
			p.mu.Lock()
			p.disabled = true
			p.mu.Unlock()
		}
	}
}

func (p *livePreview) cleanup(ctx context.Context) {
	if p == nil || p.inv == nil || p.inv.Client == nil {
		return
	}
	p.mu.Lock()
	tempID := p.tempMsgID
	p.tempMsgID = 0
	p.mu.Unlock()
	if tempID == 0 {
		return
	}
	if peer, err := p.inv.Client.InputPeer(p.inv.Message.Peer); err == nil {
		_ = p.inv.Client.Delete(ctx, peer, []int{tempID})
	}
}

func (s *Service) handleFallback(ctx context.Context, inv *command.Invocation) error {
	action := strings.ToLower(inv.Arg(1))
	switch action {
	case "", "status", "list":
		return s.showStatus(ctx, inv, func(cfg aiConfig) string {
			var lines []string
			lines = append(lines, "🛡️ <b>AI 容灾回退设置</b>", "")
			switch {
			case len(cfg.Fallbacks) > 0:
				lines = append(lines, "模式："+command.Code("指定队列"), "队列："+command.Code(strings.Join(cfg.Fallbacks, " → ")))
			case cfg.AutoFallback:
				lines = append(lines, "模式："+command.Code("自动（尝试其余已配聊天模型的节点）"))
			default:
				lines = append(lines, "模式："+command.Code("关闭"))
			}
			p := command.Escape(inv.Prefix)
			lines = append(lines, "", "用法：<code>"+p+"ai fallback auto</code> | <code>"+p+"ai fallback set tag1 tag2</code> | <code>"+p+"ai fallback off</code>")
			return strings.Join(lines, "\n")
		})
	case "auto":
		if err := s.update(func(cfg *aiConfig) error {
			cfg.AutoFallback = true
			cfg.Fallbacks = nil
			return nil
		}); err != nil {
			return err
		}
		return inv.Edit(ctx, kit.Feedback("success", "已开启自动容灾回退", "主节点遇到 429/5xx/超时时自动尝试其他可用节点"))
	case "off", "del", "disable":
		if err := s.update(func(cfg *aiConfig) error {
			cfg.AutoFallback = false
			cfg.Fallbacks = nil
			return nil
		}); err != nil {
			return err
		}
		return inv.Edit(ctx, kit.Feedback("success", "已关闭容灾回退", ""))
	case "set":
		cfg, err := s.read()
		if err != nil {
			return err
		}
		var tags []string
		for _, raw := range inv.Args[2:] {
			for _, part := range strings.Split(raw, ",") {
				part = strings.TrimSpace(part)
				if part == "" {
					continue
				}
				resolved, ok := cfg.resolveTagOrIndex(part)
				if !ok {
					return kit.Fail("API 配置不存在：" + part)
				}
				if !slices.Contains(tags, resolved) {
					tags = append(tags, resolved)
				}
			}
		}
		if len(tags) == 0 {
			return kit.Fail("用法：ai fallback set tag1 [tag2...]")
		}
		if err := s.update(func(c *aiConfig) error {
			c.Fallbacks = tags
			c.AutoFallback = false
			return nil
		}); err != nil {
			return err
		}
		return inv.Edit(ctx, kit.Feedback("success", "容灾队列已设置", strings.Join(tags, " → ")))
	default:
		return kit.Fail("用法：ai fallback [auto|set tag1 tag2|off]")
	}
}
