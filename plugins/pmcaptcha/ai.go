package pmcaptcha

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	api "github.com/OrionG-hub/laowangbot/pkg/pluginapi"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// AI 广告识别：验证通过后前 N 条文本消息过 AI（与 tg-bot 同款逻辑）；
// 明显广告删除该条消息并把计数清零，下条消息重新开始算前 N 条，
// 屡发广告的一直处在检测期内；置信度不足放行；AI 出错放行且不计入次数。
// 白名单用户在 event 入口已跳过，不进这里。
func (p *Plugin) aiCheck(ctx context.Context, id int64, ev api.Event) error {
	c := p.config
	if !c.AIEnabled || c.AIEndpoint == "" || c.AIKey == "" || c.AIModel == "" {
		return nil
	}
	text := strings.TrimSpace(ev.Text)
	if text == "" {
		return nil
	}
	key := idText(id)
	if p.data.AICounts[key] >= c.AICount {
		return nil
	}
	ad, conf, _, e := aiVerdict(ctx, c, text)
	if e != nil {
		return nil // fail open，不计入次数
	}
	d := cloneData(p.data)
	if d.AICounts == nil {
		d.AICounts = map[string]int{}
	}
	if !ad || conf < c.AIThreshold {
		d.AICounts[key]++
		return p.saveData(d)
	}
	// 拦截到广告：计数清零，删除消息；action=fail 时再按失败动作处理（不通知对方）
	d.AICounts[key] = 0
	d.AIBlocked++
	if c.AIAction == "fail" {
		r := Record{ID: id, Name: idText(id), Time: time.Now().UTC().Format(time.RFC3339), Reason: "ai_ad"}
		if u, e := p.info(ctx, id); e == nil {
			r.Name = u.Entity.Name
			r.Username = u.Entity.Username
		}
		d.Failed = upsert(d.Failed, r)
		d.Verified = remove(d.Verified, id)
	}
	if e := p.saveData(d); e != nil {
		return e
	}
	errs := []error{}
	if ev.MessageID > 0 {
		_, e := p.call(ctx, api.Call{Method: "delete", Target: key, IDs: []int{ev.MessageID}})
		errs = append(errs, e)
	}
	if c.AIAction == "fail" {
		errs = append(errs, p.restrict(ctx, id))
		if p.config.Folder > 1 {
			errs = append(errs, p.normalize(ctx), p.action(ctx, id, "folder_remove"))
		}
		for _, a := range p.config.Fail {
			switch a {
			case "block", "report":
				errs = append(errs, p.action(ctx, id, a))
			case "delete":
				errs = append(errs, p.action(ctx, id, "delete_history"))
			}
		}
	}
	return errors.Join(errs...)
}

const aiSystemPrompt = "你是 Telegram 私聊的广告识别器。判断陌生人发来的消息是否为广告/推广/引流内容（如卖号、群发器、代发、引流、赚钱兼职、色情招嫖、博彩、假冒客服等）。正常求助、闲聊、咨询不是广告。只输出 JSON：{\"ad\": true/false, \"confidence\": 0-1, \"reason\": \"简短理由\"}，不要输出其他内容。"

func aiVerdict(ctx context.Context, c Config, text string) (bool, float64, string, error) {
	endpoint := strings.TrimRight(c.AIEndpoint, "/")
	if !strings.HasSuffix(endpoint, "/chat/completions") {
		// Bare host (no path) gets the conventional /v1 prefix.
		if u, e := url.Parse(endpoint); e == nil && (u.Path == "" || u.Path == "/") {
			endpoint += "/v1"
		}
		endpoint += "/chat/completions"
	}
	body, _ := json.Marshal(map[string]any{
		"model": c.AIModel,
		"messages": []map[string]string{
			{"role": "system", "content": aiSystemPrompt},
			{"role": "user", "content": text},
		},
		"temperature": 0,
		"max_tokens":  200,
	})
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if e != nil {
		return false, 0, "", e
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.AIKey)
	resp, e := http.DefaultClient.Do(req)
	if e != nil {
		return false, 0, "", e
	}
	defer resp.Body.Close()
	raw, e := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if e != nil {
		return false, 0, "", e
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false, 0, "", fmt.Errorf("AI 接口 HTTP %d", resp.StatusCode)
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if e := json.Unmarshal(raw, &out); e != nil || len(out.Choices) == 0 {
		return false, 0, "", errors.New("AI 接口返回无法解析")
	}
	content := out.Choices[0].Message.Content
	start, end := strings.Index(content, "{"), strings.LastIndex(content, "}")
	if start < 0 || end <= start {
		return false, 0, "", errors.New("AI 未返回 JSON 判定")
	}
	var v struct {
		Ad         bool    `json:"ad"`
		Confidence float64 `json:"confidence"`
		Reason     string  `json:"reason"`
	}
	if e := json.Unmarshal([]byte(content[start:end+1]), &v); e != nil {
		return false, 0, "", e
	}
	return v.Ad, v.Confidence, v.Reason, nil
}
