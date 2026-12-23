package ai

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gotd/td/tg"

	"github.com/OrionG-hub/laowangbot/internal/bot"
	"github.com/OrionG-hub/laowangbot/internal/command"
	"github.com/OrionG-hub/laowangbot/internal/commands/kit"
)

type pkTarget struct {
	Tag   string
	Model string
}

type pkResult struct {
	Tag     string
	Model   string
	Answer  string
	Elapsed time.Duration
	Err     error
}

func resolvePKTargets(cfg aiConfig, rawSpec string) (targets []pkTarget, consumed bool, err error) {
	if strings.Contains(rawSpec, ",") {
		parts := strings.Split(rawSpec, ",")
		seen := map[string]bool{}
		allValid := true
		for _, part := range parts {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			tag, ok := cfg.resolveTagOrIndex(part)
			if !ok {
				allValid = false
				break
			}
			if seen[tag] {
				continue
			}
			model := cfg.Configs[tag].Models["chat"]
			if tag == cfg.CurrentChatTag && cfg.CurrentChatModel != "" {
				model = cfg.CurrentChatModel
			}
			if model == "" {
				return nil, true, kit.Fail("配置 " + tag + " 未设置聊天模型")
			}
			seen[tag] = true
			targets = append(targets, pkTarget{Tag: tag, Model: model})
		}
		if allValid && len(targets) >= 2 {
			if len(targets) > 4 {
				targets = targets[:4]
			}
			return targets, true, nil
		}
	}

	// 未指定时自动挑选最多 3 个已配置聊天模型的服务商（当前节点排第一）
	seen := map[string]bool{}
	add := func(tag, model string) {
		if tag == "" || model == "" || seen[tag] || len(targets) >= 3 {
			return
		}
		if _, ok := cfg.Configs[tag]; !ok {
			return
		}
		seen[tag] = true
		targets = append(targets, pkTarget{Tag: tag, Model: model})
	}
	add(cfg.CurrentChatTag, cfg.CurrentChatModel)
	for _, tag := range cfg.sortedTags() {
		add(tag, cfg.Configs[tag].Models["chat"])
	}
	if len(targets) < 2 {
		return nil, false, kit.Fail("多模型 PK 至少需要 2 个已配置聊天模型的 API 节点")
	}
	return targets, false, nil
}

func (s *Service) handlePK(ctx context.Context, inv *command.Invocation) error {
	cfg, err := s.read()
	if err != nil {
		return err
	}
	targets, consumed, err := resolvePKTargets(cfg, inv.Arg(1))
	if err != nil {
		return err
	}
	skip := 1
	if consumed {
		skip = 2
	}
	mod := parseModifiers(cfg, questionText(inv, skip))
	own := mod.Text

	var reply *bot.Message
	if isDirectReply(inv.Message) {
		var rerr error
		reply, rerr = inv.Client.GetReply(ctx, inv.Message)
		if rerr != nil {
			if own == "" {
				return rerr
			}
			reply = nil
		}
	}
	var chainMsgs []*bot.Message
	var chainTexts []string
	var ancestorTexts []string
	directText := ""
	if reply != nil {
		chainMsgs = append(chainMsgs, reply)
		directText = reply.Text
		if q := strings.TrimSpace(inv.Message.QuoteText); q != "" {
			directText = q
		}
		chainTexts = append(chainTexts, directText)
		seen := map[int]struct{}{inv.Message.ID: {}, reply.ID: {}}
		cur := reply
		for hop := 1; hop < maxReplyContextHops && cur.ReplyToID != 0; hop++ {
			if cur.ReplyToPeer != nil && bot.PeerID(cur.ReplyToPeer) != cur.ChatID {
				break
			}
			if _, dup := seen[cur.ReplyToID]; dup {
				break
			}
			prev, prevErr := inv.Client.GetReply(ctx, cur)
			if prevErr != nil || prev == nil {
				break
			}
			seen[prev.ID] = struct{}{}
			chainMsgs = append(chainMsgs, prev)
			chainTexts = append(chainTexts, prev.Text)
			ancestorTexts = append(ancestorTexts, prev.Text)
			cur = prev
		}
		slices.Reverse(chainTexts)
		slices.Reverse(ancestorTexts)
	}
	var question, userText string
	if own == "" {
		if ownLabel, ownPrompt := directMediaPrompt(inv.Message); ownLabel != "" {
			question = ownLabel
			_, userText = composeQuestion(ownPrompt, chainTexts)
		} else if reply != nil && cleanAIContextText(directText) == "" {
			if replyLabel, replyPrompt := directMediaPrompt(reply); replyLabel != "" {
				question = replyLabel
				_, userText = composeQuestion(replyPrompt, ancestorTexts)
			}
		}
	}
	if question == "" && userText == "" {
		question, userText = composeQuestion(own, chainTexts)
	}
	fromReply, _ := collectImages(ctx, inv.Client, reply)
	fromOwn, _ := collectImages(ctx, inv.Client, inv.Message)
	images := mergeImages(fromReply, fromOwn)
	attachMsgs := append([]*bot.Message{inv.Message}, chainMsgs...)
	atts := collectAttachments(ctx, inv.Client, attachMsgs...)
	if atts.textBlock != "" {
		userText = strings.TrimSpace(userText + "\n\n" + atts.textBlock)
	}
	if question == "" && len(images.images) == 0 && len(atts.pdfs) == 0 && len(atts.audios) == 0 {
		return kit.Fail("用法：ai pk [tag1,tag2[,tag3]] 问题")
	}

	if err := inv.EditText(ctx, aiWorkingText); err != nil {
		return err
	}

	audioTranscriptBlock := ""
	if len(atts.audios) > 0 {
		needTranscript := false
		for _, t := range targets {
			if prov, ok := cfg.Configs[t.Tag]; !ok || resolveProviderType(prov) != "gemini" {
				needTranscript = true
				break
			}
		}
		if needTranscript {
			var transcripts []string
			for _, audio := range atts.audios {
				tr, trErr := transcribeAudio(ctx, cfg, cfg.selection("chat"), audio)
				if trErr != nil {
					return trErr
				}
				if strings.TrimSpace(tr) != "" {
					transcripts = append(transcripts, strings.TrimSpace(tr))
				}
			}
			if len(transcripts) > 0 {
				audioTranscriptBlock = "[语音内容]:\n" + strings.Join(transcripts, "\n")
			}
		}
	}

	systemPrompt := cfg.qaSystemPrompt(mod.Persona)
	results := make([]pkResult, len(targets))
	var wg sync.WaitGroup
	for i, target := range targets {
		wg.Add(1)
		go func(idx int, t pkTarget) {
			defer wg.Done()
			started := time.Now()
			sel := aiSelection{
				Tag:       t.Tag,
				Model:     t.Model,
				Reasoning: cfg.CurrentChatReasoningEffort,
				Tier:      cfg.CurrentChatServiceTier,
			}
			opts := chatOptions{images: images.images, pdfs: atts.pdfs}
			targetText := userText
			if len(atts.audios) > 0 {
				if prov, ok := cfg.Configs[t.Tag]; ok && resolveProviderType(prov) == "gemini" {
					opts.audios = atts.audios
				} else if audioTranscriptBlock != "" {
					targetText = strings.TrimSpace(targetText + "\n\n" + audioTranscriptBlock)
				}
			}
			ans, callErr := chatText(ctx, cfg, sel, targetText, systemPrompt, opts)
			results[idx] = pkResult{
				Tag:     t.Tag,
				Model:   t.Model,
				Answer:  ans,
				Elapsed: time.Since(started),
				Err:     callErr,
			}
		}(i, target)
	}
	wg.Wait()

	if inv.Client.CanSendRich() {
		blocks := pkRich(question, results, cfg.Collapse)
		if bot.RichFits(blocks) {
			err := deliverRich(ctx, inv, blocks, replyAnchor(inv.Message, reply))
			if !bot.RichRejected(err) {
				return err
			}
		}
	}

	htmlBody := pkHTML(question, results)
	return deliverAnswer(ctx, inv, command.HTMLPages(htmlBody, answerPageLimit), replyAnchor(inv.Message, reply))
}

func pkRich(question string, results []pkResult, collapse bool) []tg.PageBlockClass {
	blocks := []tg.PageBlockClass{
		&tg.PageBlockHeading2{Text: bot.RichPlain("⚔️ AI 多模型 PK")},
	}
	if question != "" {
		blocks = append(blocks, &tg.PageBlockBlockquote{Collapsed: collapse, Text: bot.RichPlain("Q: " + question), Caption: &tg.TextEmpty{}})
	}
	for i, r := range results {
		title := fmt.Sprintf("🤖 %s / %s · %.1fs", r.Tag, r.Model, r.Elapsed.Seconds())
		var inner []tg.PageBlockClass
		if r.Err != nil {
			inner = []tg.PageBlockClass{&tg.PageBlockParagraph{Text: bot.RichPlain("❌ " + pkErrText(r.Err))}}
		} else {
			inner = MarkdownRich(r.Answer)
		}
		blocks = append(blocks, &tg.PageBlockDetails{Title: bot.RichPlain(title), Blocks: inner, Open: i == 0 && !collapse})
	}
	return blocks
}

func pkHTML(question string, results []pkResult) string {
	var b strings.Builder
	b.WriteString("⚔️ <b>AI 多模型 PK</b>\n")
	if question != "" {
		b.WriteString("\n<b>Q:</b> " + command.Escape(kit.TruncateRunes(question, 200)) + "\n")
	}
	for _, r := range results {
		header := fmt.Sprintf("🤖 <b>%s / %s</b> (<code>%.1fs</code>)", command.Escape(r.Tag), command.Escape(r.Model), r.Elapsed.Seconds())
		if r.Err != nil {
			b.WriteString("\n" + header + "\n❌ " + command.Escape(pkErrText(r.Err)) + "\n")
			continue
		}
		b.WriteString("\n" + header + "\n<blockquote expandable>" + markdownToHTML(r.Answer, false) + "</blockquote>\n")
	}
	return b.String()
}

func pkErrText(err error) string {
	if msg, ok := kit.IsUserError(err); ok {
		return msg
	}
	return command.Brief(err)
}
