package ai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/OrionG-hub/laowangbot/internal/bot"
	"github.com/OrionG-hub/laowangbot/internal/command"
	"github.com/OrionG-hub/laowangbot/internal/commands/kit"
	"github.com/OrionG-hub/laowangbot/internal/httpx"
	"github.com/OrionG-hub/laowangbot/internal/imaging"
)

var (
	dataImagePattern     = regexp.MustCompile(`data:(image/[a-zA-Z0-9.+-]+);base64,([A-Za-z0-9+/=\r\n]+)`)
	markdownImagePattern = regexp.MustCompile(`!\[[^\]]*\]\((https?://[^)\s]+)\)`)
)

func (c aiConfig) resolveImageSelection(mod aiModifiers) (aiSelection, error) {
	tag, model := c.CurrentImageTag, c.CurrentImageModel
	if mod.Tag != "" {
		resolved, ok := c.resolveTagOrIndex(mod.Tag)
		if !ok {
			return aiSelection{}, kit.Fail("API 配置不存在：" + mod.Tag)
		}
		tag = resolved
		if mod.Model != "" {
			model = resolveImageModelAlias(mod.Model)
		} else if m := c.Configs[tag].Models["image"]; m != "" {
			model = resolveImageModelAlias(m)
		} else if c.CurrentImageModel != "" {
			model = resolveImageModelAlias(c.CurrentImageModel)
		} else {
			model = defaultGeminiImageModel
		}
	} else if tag == "" || model == "" {
		if c.CurrentChatTag != "" {
			if m := c.Configs[c.CurrentChatTag].Models["image"]; m != "" {
				tag, model = c.CurrentChatTag, resolveImageModelAlias(m)
			} else if lower := strings.ToLower(c.CurrentChatModel); strings.Contains(lower, "image") || strings.Contains(lower, "imagen") || strings.Contains(lower, "banana") {
				tag, model = c.CurrentChatTag, resolveImageModelAlias(c.CurrentChatModel)
			}
		}
	}
	if model != "" {
		model = resolveImageModelAlias(model)
	}
	if tag == "" || model == "" {
		return aiSelection{}, kit.Fail("请先用 ai model image tag model 设置生图模型")
	}
	if _, ok := c.Configs[tag]; !ok {
		return aiSelection{}, kit.Fail("生图 API 配置不存在：" + tag)
	}
	if err := AssertAllowedModel(model); err != nil {
		return aiSelection{}, err
	}
	return aiSelection{Tag: tag, Model: model}, nil
}

func optimizeImagePrompt(ctx context.Context, cfg aiConfig, mod aiModifiers, rawIntent string, hasRefs bool) string {
	chatSel := cfg.selection("chat")
	if mod.Tag != "" {
		if resolved, ok := cfg.resolveTagOrIndex(mod.Tag); ok {
			if m := cfg.Configs[resolved].Models["chat"]; m != "" {
				chatSel.Tag, chatSel.Model = resolved, m
			}
		}
	}
	if chatSel.Tag == "" || chatSel.Model == "" {
		return rawIntent
	}
	if _, ok := cfg.Configs[chatSel.Tag]; !ok {
		return rawIntent
	}
	if chatSel.Reasoning == "high" || chatSel.Reasoning == "xhigh" {
		chatSel.Reasoning = "low"
	}
	optCfg := cfg
	optCfg.Timeout = min(max(cfg.Timeout, 20), 30)
	sysPrompt := "你是专业的 AI 绘画提示词优化师（适配 Gemini Nano Banana 等多模态生图模型）。请将用户的描述或聊天内容转化为一段画面感极强、细节丰富、构图与光影明确的生图提示词。严格忠实于用户原本的主体、风格倾向及需要出现在画面中的文字内容（画面文字须保留原语言与原字面）；只输出优化后的提示词正文，禁止输出任何解释、标题、引号或 Markdown 代码块。"
	if hasRefs {
		sysPrompt = "你是专业的 AI 改图与参考图创作提示词优化师（适配 Gemini Nano Banana 等多模态图像编辑模型）。用户附带了参考图片（或人物头像），请将用户的修改/二创指令结合参考上下文，优化为一段清晰、具体、可执行的图像编辑提示词，明确指出基于参考图保留的核心特征以及需要变换的风格、服饰、场景、光影与细节；只输出优化后的提示词正文，禁止输出任何解释、标题、引号或 Markdown 代码块。"
	}
	optCtx, cancel := context.WithTimeout(ctx, time.Duration(optCfg.Timeout)*time.Second)
	defer cancel()
	optimized, err := chatText(optCtx, optCfg, chatSel, rawIntent, sysPrompt, chatOptions{maxOutputTokens: 600})
	if err != nil {
		return rawIntent
	}
	optimized = strings.TrimSpace(sumThinkPattern.ReplaceAllString(optimized, ""))
	optimized = strings.Trim(optimized, "`\"“”‘’")
	optimized = strings.TrimSpace(optimized)
	if optimized == "" {
		return rawIntent
	}
	return optimized
}

func (s *Service) handleImage(ctx context.Context, inv *command.Invocation) error {
	if strings.EqualFold(inv.Arg(1), "preview") {
		if inv.Arg(2) == "" {
			return s.showStatus(ctx, inv, func(cfg aiConfig) string {
				return "🖼️ <b>生图预览模式:</b> " + onText(cfg.ImagePreview)
			})
		}
		enabled, err := kit.OnOff(inv.Arg(2))
		if err != nil {
			return err
		}
		if err := s.update(func(cfg *aiConfig) error { cfg.ImagePreview = enabled; return nil }); err != nil {
			return err
		}
		return inv.Edit(ctx, kit.Feedback("success", "生图预览已"+kit.OnOffText(enabled), ""))
	}

	cfg, err := s.read()
	if err != nil {
		return err
	}
	mod := parseModifiers(cfg, questionText(inv, 1))
	own := strings.TrimSpace(mod.Text)
	sel, err := cfg.resolveImageSelection(mod)
	if err != nil {
		return err
	}

	var reply *bot.Message
	if isDirectReply(inv.Message) {
		if r, rerr := inv.Client.GetReply(ctx, inv.Message); rerr == nil && r != nil {
			reply = r
		}
	}
	fromReply, _ := collectImages(ctx, inv.Client, reply)
	fromOwn, _ := collectImages(ctx, inv.Client, inv.Message)
	images := mergeImages(fromReply, fromOwn)
	atts := collectAttachments(ctx, inv.Client, inv.Message, reply)

	replyText := ""
	if reply != nil {
		txt := reply.Text
		if q := strings.TrimSpace(inv.Message.QuoteText); q != "" {
			txt = q
		}
		replyText = cleanAIContextText(txt)
	}
	if own == "" && replyText == "" && len(atts.audios) == 0 && atts.textBlock == "" && len(images.images) == 0 && (reply == nil || reply.Sender == nil) {
		return kit.Fail("用法：ai img 描述（或直接回复文字/语音/图片/群友消息生图）")
	}

	if err := inv.EditText(ctx, aiWorkingText); err != nil {
		return err
	}

	if len(atts.audios) > 0 {
		if tr, trErr := transcribeAudio(ctx, cfg, cfg.selection("chat"), atts.audios[0]); trErr == nil && strings.TrimSpace(tr) != "" {
			if replyText != "" {
				replyText += "\n" + strings.TrimSpace(tr)
			} else {
				replyText = strings.TrimSpace(tr)
			}
		} else if own == "" && replyText == "" && len(images.images) == 0 && trErr != nil {
			return trErr
		}
	}
	if atts.textBlock != "" && replyText == "" {
		replyText = kit.TruncateRunes(atts.textBlock, 1500)
	}

	// 仅在“带修改指令回复他人”或“无文字无语音回复他人”时抓取对方头像作为参考图；
	// 直接回复一段文字/语音描述时按文生图处理。
	if reply != nil && len(images.images) == 0 && reply.Sender != nil && (own != "" || replyText == "") {
		if senderPeer, perr := inv.Client.InputPeer(reply.Sender); perr == nil {
			if avatar, aerr := inv.Client.DownloadProfilePhoto(ctx, senderPeer, true, aiMaxImageBytes); aerr == nil && len(avatar) > 0 {
				images.images = append(images.images, aiImage{Data: avatar, MimeType: "image/jpeg"})
			}
		}
	}

	var displayPrompt, rawIntent string
	switch {
	case own != "" && replyText != "":
		displayPrompt = own
		rawIntent = "用户指令：" + own + "\n参考上下文：" + replyText
	case own != "":
		displayPrompt = own
		rawIntent = own
	case replyText != "":
		displayPrompt = replyText
		rawIntent = replyText
	case len(images.images) > 0:
		displayPrompt = "图片艺术二创"
		rawIntent = "基于参考图片/头像进行高质量艺术二创插画，保留核心人物特征并提升画面质感"
	default:
		return kit.Fail("用法：ai img 描述（或直接回复文字/语音/图片/群友消息生图）")
	}

	finalPrompt := optimizeImagePrompt(ctx, cfg, mod, rawIntent, len(images.images) > 0)
	img, note, usedModel, err := generateOrEditImage(ctx, cfg, sel, finalPrompt, images.images)
	if err != nil {
		return err
	}
	peer, err := inv.Client.InputPeer(inv.Message.Peer)
	if err != nil {
		return err
	}
	caption := "🎨 " + command.Escape(kit.TruncateRunes(displayPrompt, 120))
	if note != "" {
		caption += "\n" + command.Escape(kit.TruncateRunes(note, 200))
	}
	caption += "\n<i>🍀Powered by " + command.Escape(usedModel) + "</i>"
	anchor := replyAnchor(inv.Message, reply)

	if cfg.ImagePreview {
		data, ext := img.Data, ".png"
		switch img.MimeType {
		case "image/jpeg":
			ext = ".jpg"
		case "image/png":
			ext = ".png"
		default:
			if decoded, derr := imaging.Decode(img.Data); derr == nil {
				if png, perr := imaging.EncodePNG(decoded); perr == nil {
					data = png
					ext = ".png"
				}
			}
		}
		if err := inv.Client.SendPhoto(ctx, peer, "ai-image"+ext, data, caption, anchor); err != nil {
			return err
		}
	} else {
		ext := ".png"
		if img.MimeType == "image/jpeg" {
			ext = ".jpg"
		}
		if err := inv.Client.SendDocument(ctx, peer, "ai-image"+ext, img.MimeType, img.Data, caption, anchor); err != nil {
			return err
		}
	}
	return inv.Client.DeleteMessage(ctx, inv.Message)
}

func generateOrEditImage(ctx context.Context, cfg aiConfig, sel aiSelection, prompt string, refs []aiImage) (aiImage, string, string, error) {
	prov := cfg.Configs[sel.Tag]
	kind := resolveProviderType(prov)
	if kind == "local-cliproxy" && (strings.Contains(strings.ToLower(sel.Model), "gemini") || strings.Contains(strings.ToLower(sel.Model), "imagen") || strings.Contains(strings.ToLower(sel.Model), "banana")) {
		if parsed, err := url.Parse(prov.URL); err == nil {
			if !strings.HasPrefix(parsed.Path, "/v1beta") {
				parsed.Path = "/v1beta"
			}
			parsed.RawQuery, parsed.Fragment = "", ""
			prov.URL, prov.Type = parsed.String(), "gemini"
			kind = "gemini"
		}
	}
	timeout := time.Duration(max(cfg.Timeout, 180)) * time.Second
	run := func(model string) (aiImage, string, error) {
		if kind == "gemini" {
			return generateImageGemini(ctx, prov, model, prompt, refs, timeout)
		}
		return generateImageOpenAI(ctx, prov, model, prompt, refs, timeout)
	}
	img, note, err := run(sel.Model)
	if err == nil || sel.Model != defaultGeminiImageModel {
		return img, note, sel.Model, err
	}
	if st := statusOf(err); st == 400 || st == 404 {
		img2, note2, err2 := run(fallbackGeminiImageModel)
		if err2 == nil {
			return img2, note2, fallbackGeminiImageModel, nil
		}
		if statusOf(err2) == 404 {
			if img3, note3, err3 := run(fallbackGeminiImageModel2); err3 == nil {
				return img3, note3, fallbackGeminiImageModel2, nil
			}
		}
	}
	return img, note, sel.Model, err
}

func generateImageGemini(ctx context.Context, prov aiProvider, model, prompt string, refs []aiImage, timeout time.Duration) (aiImage, string, error) {
	base := providerURL(prov)
	isImagen := strings.HasPrefix(strings.ToLower(model), "imagen")
	var target string
	var body map[string]any
	if isImagen {
		target = aiEndpoint(base, "models/"+url.PathEscape(model)+":predict")
		body = map[string]any{
			"instances":  []any{map[string]any{"prompt": prompt}},
			"parameters": map[string]any{"sampleCount": 1},
		}
	} else {
		target = aiEndpoint(base, "models/"+url.PathEscape(model)+":generateContent")
		parts := []any{map[string]any{"text": prompt}}
		for _, ref := range refs {
			parts = append(parts, map[string]any{
				"inlineData": map[string]any{
					"mimeType": ref.MimeType,
					"data":     base64.StdEncoding.EncodeToString(ref.Data),
				},
			})
		}
		body = map[string]any{
			"contents":         []any{map[string]any{"role": "user", "parts": parts}},
			"generationConfig": map[string]any{"responseModalities": []string{"TEXT", "IMAGE"}},
		}
	}
	if parsed, err := url.Parse(target); err == nil {
		q := parsed.Query()
		if !q.Has("key") {
			q.Set("key", prov.Key)
		}
		parsed.RawQuery = q.Encode()
		target = parsed.String()
	}
	resp, err := httpx.PostJSON(ctx, target, nil, body, timeout, 32<<20)
	if err != nil {
		return aiImage{}, "", kit.Fail("生图请求失败：" + httpx.Reason(err))
	}
	if !resp.OK() {
		return aiImage{}, "", &httpStatusError{Status: resp.Status, err: kit.Fail(HTTPFailure(resp.Status, resp.Body, prov.Key))}
	}
	var payload map[string]any
	if err := json.Unmarshal(resp.Body, &payload); err != nil {
		return aiImage{}, "", kit.Fail("生图接口返回无效 JSON")
	}
	if isImagen {
		preds := ListOf(payload["predictions"])
		if len(preds) > 0 {
			item := ObjectOf(preds[0])
			if b64 := StringOf(item["bytesBase64Encoded"]); b64 != "" {
				data, derr := base64.StdEncoding.DecodeString(b64)
				if derr == nil && len(data) > 0 {
					mime := StringOf(item["mimeType"])
					if mime == "" {
						mime = "image/png"
					}
					return aiImage{Data: data, MimeType: mime}, "", nil
				}
			}
		}
		return aiImage{}, "", kit.Fail("Imagen 未返回图片数据")
	}
	var notes []string
	for _, cand := range ListOf(geminiRoot(payload)["candidates"]) {
		content := ObjectOf(ObjectOf(cand)["content"])
		for _, p := range ListOf(content["parts"]) {
			part := ObjectOf(p)
			if t := strings.TrimSpace(StringOf(part["text"])); t != "" {
				notes = append(notes, t)
			}
			inline := ObjectOf(part["inlineData"])
			if len(inline) == 0 {
				inline = ObjectOf(part["inline_data"])
			}
			if b64 := StringOf(inline["data"]); b64 != "" {
				data, derr := base64.StdEncoding.DecodeString(b64)
				if derr == nil && len(data) > 0 {
					mime := StringOf(inline["mimeType"])
					if mime == "" {
						mime = StringOf(inline["mime_type"])
					}
					if mime == "" {
						mime = "image/png"
					}
					return aiImage{Data: data, MimeType: mime}, strings.Join(notes, " "), nil
				}
			}
		}
	}
	if len(notes) > 0 {
		return aiImage{}, "", kit.Fail("模型未返回图片：" + kit.TruncateRunes(strings.Join(notes, " "), 120))
	}
	return aiImage{}, "", kit.Fail("生图接口未返回图片数据")
}

func generateImageOpenAI(ctx context.Context, prov aiProvider, model, prompt string, refs []aiImage, timeout time.Duration) (aiImage, string, error) {
	base := normalizeOpenAIBaseURL(providerURL(prov))
	authHeaders := map[string]string{
		"Authorization": "Bearer " + prov.Key,
		"User-Agent":    ClientUserAgent,
	}

	if len(refs) > 0 {
		img, note, err := editImageOpenAIMultipart(ctx, base, authHeaders, prov.Key, model, prompt, refs[0], timeout)
		if err == nil {
			return img, note, nil
		}
		if st := statusOf(err); st == 400 || st == 404 || st == 405 || st == 415 {
			return generateImageViaChatCompletions(ctx, base, authHeaders, prov.Key, model, prompt, refs, timeout)
		}
		return aiImage{}, "", err
	}

	target := aiEndpoint(base, "images/generations")
	body := map[string]any{"model": model, "prompt": prompt, "n": 1}
	resp, err := httpx.PostJSON(ctx, target, authHeaders, body, timeout, 32<<20)
	if err != nil {
		return aiImage{}, "", kit.Fail("生图请求失败：" + httpx.Reason(err))
	}
	if !resp.OK() {
		if resp.Status == 400 || resp.Status == 404 || resp.Status == 405 || resp.Status == 501 {
			return generateImageViaChatCompletions(ctx, base, authHeaders, prov.Key, model, prompt, nil, timeout)
		}
		return aiImage{}, "", &httpStatusError{Status: resp.Status, err: kit.Fail(HTTPFailure(resp.Status, resp.Body, prov.Key))}
	}
	return parseOpenAIImageResponse(ctx, resp.Body)
}

func editImageOpenAIMultipart(ctx context.Context, base string, headers map[string]string, secret, model, prompt string, ref aiImage, timeout time.Duration) (aiImage, string, error) {
	target := aiEndpoint(base, "images/edits")
	imgData := ref.Data
	filename := "image.png"
	if ref.MimeType != "image/png" {
		if decoded, err := imaging.Decode(ref.Data); err == nil {
			if png, perr := imaging.EncodePNG(decoded); perr == nil {
				imgData = png
			}
		}
	}
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	_ = writer.WriteField("model", model)
	_ = writer.WriteField("prompt", prompt)
	part, err := writer.CreateFormFile("image", filename)
	if err != nil {
		return aiImage{}, "", err
	}
	if _, err := part.Write(imgData); err != nil {
		return aiImage{}, "", err
	}
	if err := writer.Close(); err != nil {
		return aiImage{}, "", err
	}
	merged := map[string]string{"Content-Type": writer.FormDataContentType()}
	for k, v := range headers {
		merged[k] = v
	}
	resp, err := httpx.Do(ctx, httpx.Request{
		Method:   http.MethodPost,
		URL:      target,
		Headers:  merged,
		Body:     buf.Bytes(),
		Timeout:  timeout,
		MaxBytes: 32 << 20,
	})
	if err != nil {
		return aiImage{}, "", kit.Fail("改图请求失败：" + httpx.Reason(err))
	}
	if !resp.OK() {
		return aiImage{}, "", &httpStatusError{Status: resp.Status, err: kit.Fail(HTTPFailure(resp.Status, resp.Body, secret))}
	}
	return parseOpenAIImageResponse(ctx, resp.Body)
}

func parseOpenAIImageResponse(ctx context.Context, body []byte) (aiImage, string, error) {
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return aiImage{}, "", kit.Fail("生图接口返回无效 JSON")
	}
	items := ListOf(payload["data"])
	if len(items) == 0 {
		return aiImage{}, "", kit.Fail("生图接口未返回图片数据")
	}
	first := ObjectOf(items[0])
	note := strings.TrimSpace(StringOf(first["revised_prompt"]))
	if b64 := StringOf(first["b64_json"]); b64 != "" {
		data, err := base64.StdEncoding.DecodeString(b64)
		if err != nil || len(data) == 0 {
			return aiImage{}, "", kit.Fail("生图返回的 base64 数据无效")
		}
		return aiImage{Data: data, MimeType: detectImageMime(data)}, note, nil
	}
	if link := strings.TrimSpace(StringOf(first["url"])); link != "" {
		data, mime, err := downloadImageURL(ctx, link)
		if err != nil {
			return aiImage{}, "", err
		}
		return aiImage{Data: data, MimeType: mime}, note, nil
	}
	return aiImage{}, "", kit.Fail("生图接口未返回可用图片")
}

func generateImageViaChatCompletions(ctx context.Context, base string, headers map[string]string, secret, model, prompt string, refs []aiImage, timeout time.Duration) (aiImage, string, error) {
	target := aiEndpoint(base, "chat/completions")
	var content any = prompt
	if len(refs) > 0 {
		parts := []any{map[string]any{"type": "text", "text": prompt}}
		for _, ref := range refs {
			parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]any{"url": dataURL(ref)}})
		}
		content = parts
	}
	body := map[string]any{
		"model":    model,
		"messages": []any{map[string]any{"role": "user", "content": content}},
	}
	resp, err := httpx.PostJSON(ctx, target, headers, body, timeout, 32<<20)
	if err != nil {
		return aiImage{}, "", kit.Fail("生图请求失败：" + httpx.Reason(err))
	}
	if !resp.OK() {
		return aiImage{}, "", &httpStatusError{Status: resp.Status, err: kit.Fail(HTTPFailure(resp.Status, resp.Body, secret))}
	}
	text, err := parseChatText(resp.Body, formatOpenAI, secret)
	if err != nil {
		return aiImage{}, "", err
	}
	if match := dataImagePattern.FindStringSubmatch(text); match != nil {
		cleaned := strings.ReplaceAll(strings.ReplaceAll(match[2], "\n", ""), "\r", "")
		if data, derr := base64.StdEncoding.DecodeString(cleaned); derr == nil && len(data) > 0 {
			return aiImage{Data: data, MimeType: match[1]}, "", nil
		}
	}
	if match := markdownImagePattern.FindStringSubmatch(text); match != nil {
		data, mime, derr := downloadImageURL(ctx, match[1])
		if derr == nil {
			return aiImage{Data: data, MimeType: mime}, "", nil
		}
	}
	return aiImage{}, "", kit.Fail("模型未返回图片：" + kit.TruncateRunes(text, 120))
}

func downloadImageURL(ctx context.Context, link string) ([]byte, string, error) {
	resp, err := httpx.Do(ctx, httpx.Request{URL: link, Timeout: 30 * time.Second, MaxBytes: 20 << 20})
	if err != nil || !resp.OK() || len(resp.Body) == 0 {
		return nil, "", kit.Fail("下载生成图片失败")
	}
	return resp.Body, detectImageMime(resp.Body), nil
}

func detectImageMime(data []byte) string {
	mime := http.DetectContentType(data)
	switch mime {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		return mime
	}
	return "image/png"
}
