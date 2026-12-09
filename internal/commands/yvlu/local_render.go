package yvlu

import (
	"context"
	"encoding/base64"
	"errors"
	"image"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gotd/td/tg"
	"golang.org/x/image/font/sfnt"

	"github.com/OrionG-hub/laowangbot/internal/command"
	"github.com/OrionG-hub/laowangbot/internal/fonts"
	"github.com/OrionG-hub/laowangbot/internal/httpx"
	"github.com/OrionG-hub/laowangbot/internal/imaging"
	"github.com/OrionG-hub/laowangbot/internal/media"
	"github.com/OrionG-hub/laowangbot/internal/quote/render"
)

// errLocalUnsupported 表示这条 payload 超出本地渲染 v1 的范围，
// 调用方应回退远程服务，而不是把消息画残。
var errLocalUnsupported = errors.New("local render does not support this payload")

// renderLocal 用本地渲染器画语录：image/stories 出 PNG，quote 出 PNG
// 后再转 WebP 贴纸。含媒体（照片、语音、文件、音频）的消息 v1 不画，
// 直接回退远程，避免照片被丢掉。
func (s *yvluService) renderLocal(ctx context.Context, inv *command.Invocation, payload *quotePayload) ([]byte, string, error) {
	for _, item := range payload.Messages {
		entities := append([]quoteEntity(nil), item.Entities...)
		if item.ReplyMessage != nil {
			entities = append(entities, item.ReplyMessage.Entities...)
		}
		for _, e := range entities {
			if e.Type == "spoiler" || e.Type == "blockquote" {
				return nil, "", errLocalUnsupported
			}
		}
		if item.Media != nil || item.Voice != nil || item.Document != nil || item.Audio != nil {
			return nil, "", errLocalUnsupported
		}
	}
	images, err := s.customEmojiImages(ctx, inv, payload)
	if err != nil {
		return nil, "", err
	}
	messages := make([]render.Message, 0, len(payload.Messages))
	for _, item := range payload.Messages {
		messages = append(messages, toRenderMessage(item, images))
	}
	nameEmojis := s.nameEmojiImages(ctx, messages)
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	png, err := render.Render(messages, render.Options{Format: payload.Type, BubbleColor: payload.BackgroundColor, NameEmojis: nameEmojis})
	if err != nil {
		return nil, "", err
	}
	if payload.Type == "quote" {
		dir, err := os.MkdirTemp("", "laowangbot-yvlu-local-")
		if err != nil {
			return nil, "", err
		}
		defer os.RemoveAll(dir)
		webp, err := media.StickerWebP(ctx, dir, png)
		if err != nil {
			return nil, "", err
		}
		return webp, "webp", nil
	}
	return png, "png", nil
}

// nameEmojiImages 给名字类文本（作者名、标签、转发 label、回复名）里的
// Unicode 表情配图：字体画不出的 emoji 段去 Twemoji 拉图（CC-BY 4.0），
// 渲染时画成图；下载失败的段没有图，退回按字画（与之前一致）。
// 成功下载的图保存在有界内存缓存中，同一表情只拉一次。
const maxTwemojiCache = 128

var twemojiCache struct {
	mu    sync.RWMutex
	items map[string]image.Image
}

func loadTwemojiCache(segment string) (image.Image, bool) {
	twemojiCache.mu.RLock()
	img, ok := twemojiCache.items[segment]
	twemojiCache.mu.RUnlock()
	return img, ok
}

func storeTwemojiCache(segment string, img image.Image) {
	twemojiCache.mu.Lock()
	if twemojiCache.items == nil {
		twemojiCache.items = make(map[string]image.Image, 32)
	}
	if len(twemojiCache.items) >= maxTwemojiCache {
		clear(twemojiCache.items)
	}
	twemojiCache.items[segment] = img
	twemojiCache.mu.Unlock()
}

func (s *yvluService) nameEmojiImages(ctx context.Context, messages []render.Message) map[string]image.Image {
	seen := map[string]bool{}
	var segments []string
	collect := func(text string) {
		for _, seg := range render.EmojiSegments(text) {
			if seen[seg] {
				continue
			}
			seen[seg] = true
			// 苹果 logo 由渲染器内嵌 mask 画，不走 Twemoji（图库没有它）。
			if seg == render.AppleLogo {
				continue
			}
			if !emojiNeedsImage(seg) {
				continue
			}
			segments = append(segments, seg)
		}
	}
	for _, msg := range messages {
		collect(msg.From.Name)
		collect(msg.Text)
		collect(msg.Tag)
		collect(msg.Forward)
		if msg.Reply != nil {
			collect(msg.Reply.Name)
			collect(msg.Reply.Text)
		}
	}
	return parallelImages(ctx, segments, s.twemojiImage)
}

// emojiNeedsImage 报告某 emoji 段是否需要配图：段里任一字在内嵌字体中
// 没有字形时需要；纯符号段（如 ★ 本身有字形）走字体路径，不用配图。
func emojiNeedsImage(segment string) bool {
	buf := &sfnt.Buffer{}
	cjk, _ := fonts.CJK()
	sym, _ := fonts.Symbols()
	math, _ := fonts.Math()
	for _, r := range segment {
		has := false
		for _, f := range []*sfnt.Font{cjk, sym, math} {
			if f == nil {
				continue
			}
			if glyph, _ := f.GlyphIndex(buf, r); glyph != 0 {
				has = true
				break
			}
		}
		if !has {
			return true
		}
	}
	return false
}

func (s *yvluService) twemojiImage(ctx context.Context, segment string) image.Image {
	if img, ok := loadTwemojiCache(segment); ok {
		return img
	}
	url := "https://cdn.jsdelivr.net/gh/twitter/twemoji@14.0.2/assets/72x72/" + render.TwemojiFileName(segment) + ".png"
	response, err := httpx.Do(ctx, httpx.Request{Method: "GET", URL: url, Timeout: 15 * time.Second, MaxBytes: 1 << 20})
	if err != nil || !response.OK() {
		return nil
	}
	img, err := imaging.Decode(response.Body)
	if err != nil {
		return nil
	}
	storeTwemojiCache(segment, img)
	return img
}

// toRenderMessage 把远程 payload 的消息换成本地渲染器的输入：
// 头像 data URL 解回图片，表情状态与行内表情换成已下载好的图。
func toRenderMessage(item quoteMessage, images map[string]image.Image) render.Message {
	msg := render.Message{
		From: render.Author{
			ID:          item.From.ID,
			Name:        item.From.Name,
			EmojiStatus: images[item.From.EmojiStatus],
		},
		Text:       item.Text,
		Entities:   convertRenderEntities(item.Entities, images),
		ShowAvatar: item.Avatar,
		Tag:        item.SenderTag,
		TagRole:    item.SenderTagRole,
	}
	if item.From.Photo != nil {
		if item.From.Photo.img != nil {
			msg.From.Avatar = item.From.Photo.img
		} else {
			msg.From.Avatar = decodeDataURL(item.From.Photo.URL)
		}
	}
	if item.Forward != nil {
		msg.Forward = item.Forward.Label
	}
	if item.ReplyMessage != nil {
		msg.Reply = &render.Reply{
			Name:     item.ReplyMessage.Name,
			Text:     item.ReplyMessage.Text,
			Entities: convertRenderEntities(item.ReplyMessage.Entities, images),
		}
	}
	return msg
}

// convertRenderEntities 把远程 entity 换成本地格式；行内表情换成图，
// 没下载到的退回按原字符画（渲染器里 CustomEmoji 为 nil 时走这条路）。
func convertRenderEntities(entities []quoteEntity, images map[string]image.Image) []render.Entity {
	out := make([]render.Entity, 0, len(entities))
	for _, e := range entities {
		re := render.Entity{Offset: e.Offset, Length: e.Length, Type: e.Type, URL: e.URL}
		if e.Type == "custom_emoji" && e.CustomEmojiID != "" {
			re.CustomEmoji = images[e.CustomEmojiID]
		}
		out = append(out, re)
	}
	return out
}

// decodeDataURL 把 avatar() 生成的 data URL 解回图片，解不开返回 nil
// （渲染器此时画渐变首字头像，不影响生成）。
func decodeDataURL(url string) image.Image {
	index := strings.Index(url, ",")
	if index < 0 {
		return nil
	}
	raw, err := base64.StdEncoding.DecodeString(url[index+1:])
	if err != nil {
		return nil
	}
	img, err := imaging.Decode(raw)
	if err != nil {
		return nil
	}
	return img
}

// customEmojiImages 一次取回 payload 里全部自定义表情文档并解成图：
// 表情状态与行内表情的 document ID 先去重，一次 RPC 全取回来，
// 缓存命中的文档直接复用，其余最多四路下载。缺图时由调用方退回远程渲染。
func (s *yvluService) customEmojiImages(ctx context.Context, inv *command.Invocation, payload *quotePayload) (map[string]image.Image, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var ids []int64
	collect := func(docID string) {
		if docID == "" || seen[docID] {
			return
		}
		seen[docID] = true
		if id, err := strconv.ParseInt(docID, 10, 64); err == nil && id != 0 {
			ids = append(ids, id)
		}
	}
	for _, item := range payload.Messages {
		collect(item.From.EmojiStatus)
		for _, e := range item.Entities {
			if e.Type == "custom_emoji" {
				collect(e.CustomEmojiID)
			}
		}
		if item.ReplyMessage != nil {
			for _, e := range item.ReplyMessage.Entities {
				if e.Type == "custom_emoji" {
					collect(e.CustomEmojiID)
				}
			}
		}
	}
	images := map[string]image.Image{}
	var missing []int64
	for _, id := range ids {
		if img := s.emojis.get(id); img != nil {
			images[strconv.FormatInt(id, 10)] = img
		} else {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return images, nil
	}
	docs, err := inv.Client.API().MessagesGetCustomEmojiDocuments(ctx, missing)
	if err != nil {
		return nil, err
	}
	documents := make(map[string]*tg.Document)
	var keys []string
	for _, entry := range docs {
		doc, ok := entry.(*tg.Document)
		if !ok {
			continue
		}
		key := strconv.FormatInt(doc.ID, 10)
		if !seen[key] || documents[key] != nil {
			continue
		}
		documents[key] = doc
		keys = append(keys, key)
	}
	loaded := parallelImages(ctx, keys, func(ctx context.Context, key string) image.Image {
		img, cacheable := s.customEmojiDocumentImage(ctx, inv, documents[key])
		if cacheable {
			s.emojis.put(documents[key].ID, img)
		}
		return img
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for key, img := range loaded {
		images[key] = img
	}
	if len(images) < len(ids) {
		return nil, errLocalUnsupported
	}
	return images, nil
}

// customEmojiDocumentImage 把一个自定义表情文档解成静态图：
// 光栅格式（WebP/PNG/JPEG）直接下载解码；TGS 动画 v1 不渲染，
// 但文档自带的静态缩略图能用就用缩略图，实在没有才跳过。
func (s *yvluService) customEmojiDocumentImage(ctx context.Context, inv *command.Invocation, doc *tg.Document) (image.Image, bool) {
	mime := strings.ToLower(strings.TrimSpace(doc.MimeType))
	raster := mime == "image/webp" || mime == "image/png" || mime == "image/jpeg"
	if raster {
		if img := s.downloadDocumentImage(ctx, inv, doc, ""); img != nil {
			return img, true
		}
	}
	// TGS 或光栅下载失败时退回缩略图（与 ai/images.go 的 documentThumb 同一路）。
	if data := s.documentThumb(ctx, inv, doc); len(data) > 0 {
		if img, err := imaging.Decode(data); err == nil {
			// A temporary failure must not permanently replace a raster original
			// with its thumbnail. Animated documents intentionally use thumbnails.
			return img, !raster
		}
	}
	return nil, false
}

// downloadDocumentImage 下载整个文档并解码；thumbSize 为空表示原图。
func (s *yvluService) downloadDocumentImage(ctx context.Context, inv *command.Invocation, doc *tg.Document, thumbSize string) image.Image {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	location := &tg.InputDocumentFileLocation{ID: doc.ID, AccessHash: doc.AccessHash, FileReference: doc.FileReference, ThumbSize: thumbSize}
	data, err := inv.Client.DownloadFile(ctx, location, doc.DCID, 1<<20)
	if err != nil || len(data) == 0 {
		return nil
	}
	img, err := imaging.Decode(data)
	if err != nil {
		return nil
	}
	return img
}

// documentThumb 下载文档最大的缩略图：内联字节直接用，否则按类型下载。
func (s *yvluService) documentThumb(ctx context.Context, inv *command.Invocation, doc *tg.Document) []byte {
	kind, inline := thumbChoice(doc.Thumbs)
	if inline != nil {
		return inline
	}
	if kind == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	location := &tg.InputDocumentFileLocation{ID: doc.ID, AccessHash: doc.AccessHash, FileReference: doc.FileReference, ThumbSize: kind}
	data, err := inv.Client.DownloadFile(ctx, location, doc.DCID, 1<<20)
	if err != nil {
		return nil
	}
	return data
}

// thumbChoice 从缩略图里挑面积最大的一个：内联字节优先于类型。
func thumbChoice(thumbs []tg.PhotoSizeClass) (kind string, inline []byte) {
	area := 0
	for _, entry := range thumbs {
		switch size := entry.(type) {
		case *tg.PhotoSize:
			if size.W*size.H > area {
				kind, inline, area = size.Type, nil, size.W*size.H
			}
		case *tg.PhotoSizeProgressive:
			if size.W*size.H > area {
				kind, inline, area = size.Type, nil, size.W*size.H
			}
		case *tg.PhotoCachedSize:
			if size.W*size.H > area {
				kind, inline, area = "", size.Bytes, size.W*size.H
			}
		}
	}
	return kind, inline
}
