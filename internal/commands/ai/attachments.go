package ai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gotd/td/tg"

	"github.com/OrionG-hub/laowangbot/internal/bot"
	"github.com/OrionG-hub/laowangbot/internal/commands/kit"
	"github.com/OrionG-hub/laowangbot/internal/httpx"
	"github.com/OrionG-hub/laowangbot/internal/media"
)

const (
	aiMaxTextAttachBytes = 2 << 20
	aiMaxBinaryAttach    = 15 << 20
	aiMaxAttachRunesFile = 40000
	aiMaxAttachRunesAll  = 60000
)

type aiBinaryPart struct {
	Name     string
	MimeType string
	Data     []byte
	Meta     string
}

type attachmentSet struct {
	textBlock string
	pdfs      []aiBinaryPart
	audios    []aiBinaryPart
}

var textAttachExts = map[string]bool{
	".txt": true, ".md": true, ".log": true, ".json": true, ".yaml": true, ".yml": true,
	".toml": true, ".ini": true, ".conf": true, ".cfg": true, ".csv": true, ".tsv": true,
	".xml": true, ".html": true, ".htm": true, ".css": true, ".scss": true, ".vue": true,
	".go": true, ".py": true, ".js": true, ".mjs": true, ".ts": true, ".tsx": true, ".jsx": true,
	".java": true, ".kt": true, ".c": true, ".h": true, ".cpp": true, ".hpp": true, ".rs": true,
	".rb": true, ".php": true, ".sh": true, ".bash": true, ".zsh": true, ".sql": true, ".env": true,
}

func docFileName(doc *tg.Document) string {
	for _, attr := range doc.Attributes {
		if f, ok := attr.(*tg.DocumentAttributeFilename); ok && f.FileName != "" {
			return f.FileName
		}
	}
	return ""
}

func audioDocMeta(doc *tg.Document) string {
	for _, attr := range doc.Attributes {
		if a, ok := attr.(*tg.DocumentAttributeAudio); ok {
			title := strings.TrimSpace(a.Title)
			perf := strings.TrimSpace(a.Performer)
			if title == "" && perf == "" {
				continue
			}
			var parts []string
			if title != "" {
				parts = append(parts, title)
			}
			if perf != "" {
				parts = append(parts, perf)
			}
			return "音频信息：" + strings.Join(parts, " - ")
		}
	}
	return ""
}

func isAudioDocument(doc *tg.Document) (bool, string) {
	mime := strings.ToLower(strings.TrimSpace(doc.MimeType))
	if strings.HasPrefix(mime, "audio/") {
		return true, mime
	}
	for _, attr := range doc.Attributes {
		if _, ok := attr.(*tg.DocumentAttributeAudio); ok {
			if mime == "" {
				mime = "audio/ogg"
			}
			return true, mime
		}
		if v, ok := attr.(*tg.DocumentAttributeVideo); ok && v.RoundMessage {
			if mime == "" {
				mime = "video/mp4"
			}
			return true, mime
		}
	}
	return false, ""
}

// directMediaPrompt 识别消息本身是否携带需要 AI 直接回应的媒体/附件（用于无文字回复场景）。
func directMediaPrompt(msg *bot.Message) (label, prompt string) {
	if msg == nil || msg.Raw == nil {
		return "", ""
	}
	mediaClass, ok := msg.Raw.GetMedia()
	if !ok {
		return "", ""
	}
	switch m := mediaClass.(type) {
	case *tg.MessageMediaPhoto:
		return "图片消息", "请查看并回应这张图片"
	case *tg.MessageMediaDocument:
		doc, ok := m.Document.(*tg.Document)
		if !ok || animatedDocument(doc) {
			return "", ""
		}
		mime := strings.ToLower(strings.TrimSpace(doc.MimeType))
		if aiImageMime.MatchString(mime) {
			return "图片消息", "请查看并回应这张图片"
		}
		if isAudio, _ := isAudioDocument(doc); isAudio {
			return "语音消息", "请听取并回应这段语音消息"
		}
		name := docFileName(doc)
		ext := strings.ToLower(filepath.Ext(name))
		if mime == "application/pdf" || ext == ".pdf" {
			if name != "" {
				return "分析 PDF：" + name, "请阅读并分析这份 PDF 文档"
			}
			return "PDF 文档", "请阅读并分析这份 PDF 文档"
		}
		if isTextMime(mime) || textAttachExts[ext] {
			return "分析附件内容", "请阅读并分析这份附件内容"
		}
	}
	return "", ""
}

func isTextMime(mime string) bool {
	mime = strings.ToLower(strings.TrimSpace(mime))
	if strings.HasPrefix(mime, "text/") {
		return true
	}
	switch mime {
	case "application/json", "application/xml", "application/javascript",
		"application/x-yaml", "application/yaml", "application/toml",
		"application/x-sh", "application/sql", "application/x-python-code":
		return true
	}
	return false
}

// collectAttachments 从多条消息中提取文本文档、PDF 和语音/音频附件。
func collectAttachments(ctx context.Context, client *bot.Client, messages ...*bot.Message) attachmentSet {
	var out attachmentSet
	var blocks []string
	totalRunes := 0
	seenDocs := map[int64]bool{}

	for _, msg := range messages {
		if msg == nil || msg.Raw == nil {
			continue
		}
		mediaClass, ok := msg.Raw.GetMedia()
		if !ok {
			continue
		}
		docMedia, ok := mediaClass.(*tg.MessageMediaDocument)
		if !ok {
			continue
		}
		doc, ok := docMedia.Document.(*tg.Document)
		if !ok || seenDocs[doc.ID] || animatedDocument(doc) {
			continue
		}
		mime := strings.ToLower(strings.TrimSpace(doc.MimeType))
		if aiImageMime.MatchString(mime) {
			continue
		}
		seenDocs[doc.ID] = true
		name := docFileName(doc)
		ext := strings.ToLower(filepath.Ext(name))

		// 语音 / 音频 / 圆形视频消息
		if isAudio, audioMime := isAudioDocument(doc); isAudio {
			if len(out.audios) >= 2 || doc.Size > aiMaxBinaryAttach {
				continue
			}
			file, err := client.DownloadMedia(ctx, msg.Raw, aiMaxBinaryAttach)
			if err != nil || file == nil || len(file.Data) == 0 {
				continue
			}
			if name == "" {
				name = "voice.ogg"
			}
			out.audios = append(out.audios, aiBinaryPart{Name: name, MimeType: audioMime, Data: file.Data, Meta: audioDocMeta(doc)})
			continue
		}

		// PDF 文档
		if mime == "application/pdf" || ext == ".pdf" {
			if len(out.pdfs) >= 2 || doc.Size > aiMaxBinaryAttach {
				continue
			}
			file, err := client.DownloadMedia(ctx, msg.Raw, aiMaxBinaryAttach)
			if err != nil || file == nil || len(file.Data) == 0 {
				continue
			}
			if name == "" {
				name = "document.pdf"
			}
			out.pdfs = append(out.pdfs, aiBinaryPart{Name: name, MimeType: "application/pdf", Data: file.Data})
			continue
		}

		// 代码 / 日志 / 纯文本文件
		if totalRunes >= aiMaxAttachRunesAll || doc.Size > aiMaxTextAttachBytes {
			continue
		}
		if !isTextMime(mime) && !textAttachExts[ext] {
			continue
		}
		file, err := client.DownloadMedia(ctx, msg.Raw, aiMaxTextAttachBytes)
		if err != nil || file == nil || len(file.Data) == 0 {
			continue
		}
		if bytes.IndexByte(file.Data, 0) >= 0 || !utf8.Valid(file.Data) {
			continue
		}
		content := strings.TrimSpace(string(file.Data))
		if content == "" {
			continue
		}
		remain := aiMaxAttachRunesAll - totalRunes
		limit := min(aiMaxAttachRunesFile, remain)
		if runes := []rune(content); len(runes) > limit {
			content = string(runes[:limit]) + "\n...(内容过长已截断)"
		}
		totalRunes += utf8.RuneCountInString(content)
		if name == "" {
			name = "attachment.txt"
		}
		blocks = append(blocks, "[附件: "+name+"]\n"+content)
	}
	if len(blocks) > 0 {
		out.textBlock = strings.Join(blocks, "\n\n")
	}
	return out
}

var pdfLiteralPattern = regexp.MustCompile(`\(([^()\\]*(?:\\.[^()\\]*)*)\)\s*(?:Tj|'|")`)

// extractPDFTextFallback 在纯 OpenAI Chat Completions 模式下尽量提取 PDF 内可打印文本片段。
func extractPDFTextFallback(data []byte) string {
	var parts []string
	matches := pdfLiteralPattern.FindAllSubmatch(data, 400)
	for _, m := range matches {
		s := string(m[1])
		s = strings.NewReplacer(`\n`, "\n", `\r`, "\r", `\t`, "\t", `\(`, "(", `\)`, ")", `\\`, `\`).Replace(s)
		s = strings.TrimSpace(s)
		if s != "" && utf8.ValidString(s) {
			parts = append(parts, s)
		}
	}
	text := strings.TrimSpace(strings.Join(parts, " "))
	if runes := []rune(text); len(runes) > 15000 {
		text = string(runes[:15000]) + "\n...(已截断)"
	}
	return text
}

// transcribeAudio 把语音/音频转写成文字，供不支持原生音频输入的模型使用。
func transcribeAudio(ctx context.Context, cfg aiConfig, sel aiSelection, audio aiBinaryPart) (string, error) {
	prov, ok := cfg.Configs[sel.Tag]
	if ok {
		kind := resolveProviderType(prov)
		if kind == "openai" || kind == "openai-compatible" || kind == "local-cliproxy" {
			if text, err := whisperTranscribe(ctx, prov, audio, time.Duration(cfg.Timeout)*time.Second); err == nil && strings.TrimSpace(text) != "" {
				return text, nil
			}
			// 若中转站没有 whisper 接口，尝试通过 ffmpeg 转 mp3 后走 chat/completions input_audio
			if text, err := chatInputAudioTranscribe(ctx, cfg, sel, audio); err == nil && strings.TrimSpace(text) != "" {
				return text, nil
			}
		}
	}
	// 退而求其次：优先用当前节点（若是 Gemini / local-cliproxy）或其他 Gemini 节点进行原生语音转写
	tryGeminiTranscribe := func(tag string) (string, bool) {
		other, exists := cfg.Configs[tag]
		if !exists {
			return "", false
		}
		kind := resolveProviderType(other)
		if kind != "gemini" && !(kind == "local-cliproxy" && (other.Models["chat"] == "" || strings.Contains(strings.ToLower(other.Models["chat"]), "gemini"))) {
			return "", false
		}
		localCfg := cfg
		if kind == "local-cliproxy" {
			parsed, perr := url.Parse(other.URL)
			if perr != nil {
				return "", false
			}
			if !strings.HasPrefix(parsed.Path, "/v1beta") {
				parsed.Path = "/v1beta"
			}
			parsed.RawQuery, parsed.Fragment = "", ""
			other.URL, other.Type = parsed.String(), "gemini"
			configs := make(map[string]aiProvider, len(cfg.Configs))
			for k, v := range cfg.Configs {
				configs[k] = v
			}
			configs[tag] = other
			localCfg.Configs = configs
		}
		gemModel := other.Models["chat"]
		if gemModel == "" {
			gemModel = "gemini-helium"
		}
		gemSel := aiSelection{Tag: tag, Model: gemModel, Reasoning: "none"}
		text, err := chatText(ctx, localCfg, gemSel, "请精准转写这段音频中的语音内容，只输出转写文本，不要添加任何解释。", "", chatOptions{audios: []aiBinaryPart{audio}})
		if err == nil && strings.TrimSpace(text) != "" {
			return text, true
		}
		return "", false
	}
	if sel.Tag != "" {
		if text, ok := tryGeminiTranscribe(sel.Tag); ok {
			return text, nil
		}
	}
	for _, tag := range cfg.sortedTags() {
		if tag == sel.Tag {
			continue
		}
		if text, ok := tryGeminiTranscribe(tag); ok {
			return text, nil
		}
	}
	return "", kit.Fail("当前模型不支持直接识别语音，请切换到 Gemini 或配置支持 Whisper 的 OpenAI 兼容接口")
}

func whisperTranscribe(ctx context.Context, prov aiProvider, audio aiBinaryPart, timeout time.Duration) (string, error) {
	base := normalizeOpenAIBaseURL(providerURL(prov))
	target := aiEndpoint(base, "audio/transcriptions")
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	_ = writer.WriteField("model", "whisper-1")
	name := audio.Name
	if name == "" {
		name = "voice.ogg"
	}
	part, err := writer.CreateFormFile("file", name)
	if err != nil {
		return "", err
	}
	if _, err := part.Write(audio.Data); err != nil {
		return "", err
	}
	if err := writer.Close(); err != nil {
		return "", err
	}
	headers := map[string]string{
		"Content-Type":  writer.FormDataContentType(),
		"Authorization": "Bearer " + prov.Key,
		"User-Agent":    ClientUserAgent,
	}
	if resolveProviderType(prov) == "local-cliproxy" {
		if parsed, err := url.Parse(target); err == nil {
			q := parsed.Query()
			if !q.Has("key") {
				q.Set("key", prov.Key)
			}
			parsed.RawQuery = q.Encode()
			target = parsed.String()
		}
		delete(headers, "Authorization")
	}
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	resp, err := httpx.Do(ctx, httpx.Request{
		Method:   http.MethodPost,
		URL:      target,
		Headers:  headers,
		Body:     buf.Bytes(),
		Timeout:  timeout,
		MaxBytes: 4 << 20,
	})
	if err != nil {
		return "", err
	}
	if !resp.OK() {
		return "", fmt.Errorf("HTTP %d", resp.Status)
	}
	var parsed struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(resp.Body, &parsed); err != nil {
		return "", err
	}
	return strings.TrimSpace(parsed.Text), nil
}

func chatInputAudioTranscribe(ctx context.Context, cfg aiConfig, sel aiSelection, audio aiBinaryPart) (string, error) {
	if _, err := media.FFmpeg(); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "laowangbot-ai-audio-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	mp3, err := media.TaggedMP3(ctx, dir, audio.Data, media.Tags{})
	if err != nil {
		return "", err
	}
	prov := cfg.Configs[sel.Tag]
	base := normalizeOpenAIBaseURL(providerURL(prov))
	target := aiEndpoint(base, "chat/completions")
	headers := map[string]string{
		"Content-Type":  "application/json",
		"Authorization": "Bearer " + prov.Key,
		"User-Agent":    ClientUserAgent,
	}
	body := map[string]any{
		"model": sel.Model,
		"messages": []any{
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{"type": "text", "text": "请精准转写这段语音内容，只输出转写文本。"},
					map[string]any{
						"type": "input_audio",
						"input_audio": map[string]any{
							"data":   base64.StdEncoding.EncodeToString(mp3),
							"format": "mp3",
						},
					},
				},
			},
		},
	}
	resp, err := httpx.PostJSON(ctx, target, headers, body, time.Duration(cfg.Timeout)*time.Second, aiResponseLimit)
	if err != nil || !resp.OK() {
		return "", fmt.Errorf("input_audio failed")
	}
	return parseChatText(resp.Body, formatOpenAI, prov.Key)
}
