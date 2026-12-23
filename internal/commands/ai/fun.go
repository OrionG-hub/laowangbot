package ai

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gotd/td/tg"

	"github.com/OrionG-hub/laowangbot/internal/bot"
	"github.com/OrionG-hub/laowangbot/internal/command"
	"github.com/OrionG-hub/laowangbot/internal/commands/kit"
)

const (
	profilePrompt = "你是幽默犀利的 Telegram 群友成分鉴定师。请根据该群友在本群的真实发言记录，输出一份结构清晰、好玩的群聊成分鉴定报告（使用简洁 Markdown）。\n必须包含以下栏目：\n1. **🏷️ 一句话人设标签**（3-5个精准又好笑的标签）\n2. **🧪 成分浓度分析**（用百分比凑够 100%，如“水群 40% / 技术吹水 30% / 抽象玩梗 30%”）\n3. **🧠 MBTI 与阵营盲猜**（给出最可能的 MBTI + 九宫格阵营 + 一句理由）\n4. **🗣️ 口头禅与发言特征**（高频词、语气、活跃时段习惯）\n5. **📌 代表性点评**（结合其真实发言内容做简短锐评，切忌编造没有出现过的发言）"
	roastPrompt   = "你是火力全开但极具冷幽默感的群聊毒舌锐评大师。请紧扣该群友在本群的真实发言记录，不带脏字、避免违法或仇恨言论，用犀利、好笑、一针见血的方式狠狠吐槽 TA 的发言习惯、口头禅、精神状态和人设反差（使用简洁 Markdown，300-600 字左右，笑点密集）。不要编造记录里不存在的发言。"
	factPrompt    = "你是严谨毒舌的「暴论核查员」。请结合联网搜索证据，核查用户提供的言论/截图/新闻真伪，按以下结构输出简洁 Markdown：\n\n**🎯 核查结论**：`✅ 属实` / `⚠️ 部分属实` / `❌ 虚假谣言` / `❓ 存疑待证`\n**📊 可信度**：XX%\n\n**🔍 核心事实核对**\n- 逐条对照关键说法与查证结果，指出夸张、偷换概念、断章取义或已辟谣的地方。\n\n**💡 一句话总结**\n直接点明该怎么看待这条暴论。"
	judgePrompt   = "你是公正又幽默的「群聊赛博判官」。请仔细审阅以下群聊争论上下文，理清各方立场与事实依据（必要时联网核查客观事实），按以下结构宣判（使用简洁 Markdown）：\n\n**⚖️ 争议焦点**\n一句话概括双方到底在吵什么。\n\n**🥊 各方主张与逻辑漏洞**\n- 逐一列出核心当事人的观点、合理之处和逻辑硬伤/偷换概念之处。\n\n**🔨 赛博判决书**\n给出明确的“责任划分”（例如 A 六成 / B 四成 或 各打五十大板），并附上一句金句判词。"
)

func cfgWithMessageBudget(cfg aiConfig, msgCount int) aiConfig {
	if msgCount > 100 {
		minSec := min(600, max(60, 30+msgCount/10))
		if cfg.Timeout < minSec {
			cfg.Timeout = minSec
		}
	}
	return cfg
}

func (s *Service) handleProfile(ctx context.Context, inv *command.Invocation, roast bool) error {
	cfg, err := s.read()
	if err != nil {
		return err
	}
	raw := questionText(inv, 1)
	mod := parseModifiers(cfg, raw)

	var reply *bot.Message
	if isDirectReply(inv.Message) {
		if r, rerr := inv.Client.GetReply(ctx, inv.Message); rerr == nil && r != nil {
			reply = r
		}
	}

	targetPeer := tg.PeerClass(&tg.PeerUser{UserID: inv.Client.SelfID()})
	count := 80
	tokens := strings.Fields(mod.Text)
	if reply != nil && reply.Sender != nil {
		targetPeer = reply.Sender
		for _, tok := range tokens {
			if sumDigitsOnly.MatchString(tok) || (strings.HasPrefix(tok, "-") && sumNumericID.MatchString(tok)) {
				n, nerr := strconv.Atoi(tok)
				if nerr != nil || n <= 0 {
					return kit.Fail("消息数量必须为正整数")
				}
				count = n
			}
		}
	} else {
		var numTokens []string
		for _, tok := range tokens {
			if strings.HasPrefix(tok, "@") || (strings.HasPrefix(tok, "-") && sumNumericID.MatchString(tok)) {
				input, rerr := inv.Client.ResolveTarget(ctx, tok)
				if rerr != nil {
					if strings.HasPrefix(tok, "-") && len(tok) < 7 {
						return kit.Fail("消息数量必须为正整数")
					}
					continue
				}
				if p := peerOfInput(input, inv.Client.SelfID()); p != nil {
					targetPeer = p
				}
				continue
			}
			if sumDigitsOnly.MatchString(tok) {
				numTokens = append(numTokens, tok)
			}
		}
		if len(numTokens) >= 2 {
			if input, rerr := inv.Client.ResolveTarget(ctx, numTokens[0]); rerr == nil {
				if p := peerOfInput(input, inv.Client.SelfID()); p != nil {
					targetPeer = p
				}
			}
			n, nerr := strconv.Atoi(numTokens[len(numTokens)-1])
			if nerr != nil || n <= 0 {
				return kit.Fail("消息数量必须为正整数")
			}
			count = n
		} else if len(numTokens) == 1 {
			n, nerr := strconv.Atoi(numTokens[0])
			if nerr != nil || n <= 0 {
				return kit.Fail("消息数量必须为正整数")
			}
			count = n
		}
	}
	targetName := inv.Client.Peers().Title(targetPeer)
	if targetName == "" {
		targetName = bot.PeerID(targetPeer)
	}

	if err := inv.EditText(ctx, aiWorkingText); err != nil {
		return err
	}

	msgs, err := fetchMemberMessages(ctx, inv.Client, inv.Message.Peer, targetPeer, inv.Message.ID, count, inv.Prefix)
	if err != nil {
		return err
	}
	if len(msgs) == 0 || (count >= 3 && len(msgs) < 3) {
		return kit.Fail("在该群找到的发言太少（不足 3 条），没法分析")
	}

	sel, err := cfg.applySelectionOverride(cfg.selection("chat"), mod.Tag, mod.Model)
	if err != nil {
		return err
	}
	sysPrompt := profilePrompt
	heading := "成分鉴定：" + targetName
	if roast {
		sysPrompt = roastPrompt
		heading = "毒舌锐评：" + targetName
	}
	if mod.Persona != "" {
		sysPrompt = cfg.effectiveSystemPrompt(mod.Persona) + "\n\n" + sysPrompt
	}

	userText := fmt.Sprintf("目标群友：%s\n样本数量：最近 %d 条发言\n\n发言记录：\n%s", targetName, len(msgs), strings.Join(msgs, "\n"))
	preview := newLivePreview(ctx, inv, aiWorkingText)
	defer preview.cleanup(ctx)

	answer, _, model, err := askWithFallback(ctx, cfgWithMessageBudget(cfg, len(msgs)), sel, false, mod.Tag != "", userText, sysPrompt, chatOptions{}, preview.onDelta)
	if err != nil {
		return err
	}
	if inv.Client.CanSendRich() {
		if blocks := answerRich(heading, answer, nil, model, cfg.Collapse); bot.RichFits(blocks) {
			err := deliverRich(ctx, inv, blocks, replyAnchor(inv.Message, reply))
			if !bot.RichRejected(err) {
				return err
			}
		}
	}
	body := markdownToHTML(answer, cfg.Collapse)
	return deliverAnswer(ctx, inv, answerPages(heading, body, model, cfg.Collapse), replyAnchor(inv.Message, reply))
}

func fetchMemberMessages(ctx context.Context, client *bot.Client, chatPeer, targetPeer tg.PeerClass, beforeID, count int, prefix string) ([]string, error) {
	chatInput, err := client.InputPeer(chatPeer)
	if err != nil {
		return nil, kit.Fail("无法定位当前会话")
	}
	targetID := bot.PeerID(targetPeer)
	var lines []string

	formatLine := func(msg *tg.Message) bool {
		text := strings.TrimSpace(msg.Message)
		if text == "" {
			return false
		}
		if prefix != "" && strings.HasPrefix(text, prefix) {
			return false
		}
		ts := time.Unix(int64(msg.Date), 0).In(time.Local).Format("01-02 15:04")
		lines = append(lines, "["+ts+"] "+text)
		return true
	}

	// 群聊且目标可寻址时优先走服务端 FromID 精准搜索
	searchedOK := false
	var floodErr error
	_, isCh := chatInput.(*tg.InputPeerChannel)
	_, isChat := chatInput.(*tg.InputPeerChat)
	if isCh || isChat {
		if targetInput, terr := client.InputPeer(targetPeer); terr == nil {
			offset := beforeID
			page := 0
			for len(lines) < count {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				if page > 0 {
					if err := paceHistoryPage(ctx, page, true); err != nil {
						return nil, err
					}
				}
				page++
				const batch = 100
				req := &tg.MessagesSearchRequest{
					Peer:     chatInput,
					Filter:   &tg.InputMessagesFilterEmpty{},
					OffsetID: offset,
					Limit:    batch,
				}
				req.SetFromID(targetInput)
				res, serr := client.API().MessagesSearch(ctx, req)
				if serr != nil {
					if ctx.Err() != nil {
						return nil, ctx.Err()
					}
					if wait, flooded := bot.FloodWait(serr); flooded {
						floodErr = floodWaitFail(wait)
						searchedOK = true
					}
					break
				}
				searchedOK = true
				items, _ := client.Unpack(res)
				if len(items) == 0 {
					break
				}
				prevOffset := offset
				for _, item := range items {
					if id := kit.MessageID(item); id > 0 && (offset == 0 || id < offset) {
						offset = id
					}
					if msg, ok := item.(*tg.Message); ok && (beforeID == 0 || msg.ID < beforeID) {
						formatLine(msg)
						if len(lines) >= count {
							break
						}
					}
				}
				if offset == prevOffset {
					break
				}
			}
		}
	}

	// 回退：扫描历史消息按发送者过滤
	if !searchedOK {
		lines = lines[:0]
		offset := beforeID
		page := 0
		emptyPages := 0
		for len(lines) < count {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if page > 0 {
				if err := paceHistoryPage(ctx, page, false); err != nil {
					return nil, err
				}
			}
			page++
			res, herr := client.API().MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{
				Peer:     chatInput,
				OffsetID: offset,
				Limit:    100,
			})
			if herr != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				if wait, flooded := bot.FloodWait(herr); flooded {
					floodErr = floodWaitFail(wait)
				}
				break
			}
			items, _ := client.Unpack(res)
			if len(items) == 0 {
				break
			}
			prevOffset := offset
			matchedInPage := 0
			for _, item := range items {
				if id := kit.MessageID(item); id > 0 && (offset == 0 || id < offset) {
					offset = id
				}
				msg, ok := item.(*tg.Message)
				if !ok || (beforeID > 0 && msg.ID >= beforeID) {
					continue
				}
				var from tg.PeerClass
				if f, ok := msg.GetFromID(); ok {
					from = f
				} else if msg.Out {
					from = &tg.PeerUser{UserID: client.SelfID()}
				} else {
					from = chatPeer
				}
				if bot.PeerID(from) == targetID {
					matchedInPage++
					formatLine(msg)
					if len(lines) >= count {
						break
					}
				}
			}
			if matchedInPage == 0 {
				emptyPages++
				if emptyPages >= 30 {
					break
				}
			} else {
				emptyPages = 0
			}
			if offset == prevOffset {
				break
			}
		}
	}

	if floodErr != nil && len(lines) < 3 {
		return nil, floodErr
	}
	slices.Reverse(lines)
	return lines, nil
}

func (s *Service) handleFact(ctx context.Context, inv *command.Invocation) error {
	cfg, err := s.read()
	if err != nil {
		return err
	}
	mod := parseModifiers(cfg, questionText(inv, 1))
	own := mod.Text

	var reply *bot.Message
	if isDirectReply(inv.Message) {
		if r, rerr := inv.Client.GetReply(ctx, inv.Message); rerr == nil && r != nil {
			reply = r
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
	var claim, userText string
	if own == "" {
		if ownLabel, ownPrompt := directMediaPrompt(inv.Message); ownLabel != "" {
			claim = ownLabel
			_, userText = composeQuestion(ownPrompt, chainTexts)
		} else if reply != nil && cleanAIContextText(directText) == "" {
			if replyLabel, replyPrompt := directMediaPrompt(reply); replyLabel != "" {
				claim = replyLabel
				_, userText = composeQuestion(replyPrompt, ancestorTexts)
			}
		}
	}
	if claim == "" && userText == "" {
		claim, userText = composeQuestion(own, chainTexts)
	}
	fromReply, _ := collectImages(ctx, inv.Client, reply)
	fromOwn, _ := collectImages(ctx, inv.Client, inv.Message)
	images := mergeImages(fromReply, fromOwn)
	attachMsgs := append([]*bot.Message{inv.Message}, chainMsgs...)
	atts := collectAttachments(ctx, inv.Client, attachMsgs...)
	if webBlock := fetchURLContexts(ctx, own, func() string {
		if reply != nil {
			return reply.Text
		}
		return ""
	}()); webBlock != "" {
		userText = strings.TrimSpace(userText + "\n\n" + webBlock)
	}
	if atts.textBlock != "" {
		userText = strings.TrimSpace(userText + "\n\n" + atts.textBlock)
	}
	if claim == "" && len(images.images) == 0 && len(atts.pdfs) == 0 && len(atts.audios) == 0 {
		return kit.Fail("用法：ai fact 待核查内容（或回复消息使用 ai fact）")
	}
	if claim == "" {
		if len(atts.audios) > 0 {
			claim = "语音消息"
		} else {
			claim = "核查图片/附件中的说法"
		}
	}

	if err := inv.EditText(ctx, aiWorkingText); err != nil {
		return err
	}
	sel, err := cfg.applySelectionOverride(cfg.selection("search"), mod.Tag, mod.Model)
	if err != nil {
		return err
	}
	options := chatOptions{images: images.images, pdfs: atts.pdfs}
	if len(atts.audios) > 0 {
		if prov, ok := cfg.Configs[sel.Tag]; ok && resolveProviderType(prov) == "gemini" {
			options.audios = atts.audios
			if atts.audios[0].Meta != "" {
				userText = strings.TrimSpace(userText + "\n\n" + atts.audios[0].Meta)
			}
		} else {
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
				userText = strings.TrimSpace(userText + "\n\n[语音内容]:\n" + strings.Join(transcripts, "\n"))
			}
		}
	}
	preview := newLivePreview(ctx, inv, aiWorkingText)
	defer preview.cleanup(ctx)

	answer, sources, model, err := askWithFallback(ctx, cfg, sel, true, mod.Tag != "", userText, factPrompt, options, preview.onDelta)
	if err != nil {
		// 若搜索模型不支持联网工具，回退普通模型分析
		chatSel, serr := cfg.applySelectionOverride(cfg.selection("chat"), mod.Tag, mod.Model)
		if serr != nil {
			return err
		}
		answer, sources, model, err = askWithFallback(ctx, cfg, chatSel, false, mod.Tag != "", userText, factPrompt, options, preview.onDelta)
		if err != nil {
			return err
		}
	}

	if inv.Client.CanSendRich() {
		if blocks := answerRich("暴论核查："+claim, answer, sources, model, cfg.Collapse); bot.RichFits(blocks) {
			err := deliverRich(ctx, inv, blocks, replyAnchor(inv.Message, reply))
			if !bot.RichRejected(err) {
				return err
			}
		}
	}
	body := markdownToHTML(answer, cfg.Collapse) + sourcesHTML(sources)
	return deliverAnswer(ctx, inv, answerPages("暴论核查："+claim, body, model, cfg.Collapse), replyAnchor(inv.Message, reply))
}

func (s *Service) handleJudge(ctx context.Context, inv *command.Invocation) error {
	cfg, err := s.read()
	if err != nil {
		return err
	}
	mod := parseModifiers(cfg, questionText(inv, 1))
	count := 40
	explicitCount := false
	note := strings.TrimSpace(mod.Text)
	if note != "" {
		first, rest := nextToken(note)
		if sumDigitsOnly.MatchString(first) || (strings.HasPrefix(first, "-") && len(first) > 1 && sumDigitsOnly.MatchString(first[1:])) {
			n, nerr := strconv.Atoi(first)
			if nerr != nil || n <= 0 {
				return kit.Fail("消息数量必须为正整数")
			}
			count = n
			explicitCount = true
			note = strings.TrimSpace(rest)
		}
	}

	var reply *bot.Message
	if isDirectReply(inv.Message) {
		if r, rerr := inv.Client.GetReply(ctx, inv.Message); rerr == nil && r != nil {
			reply = r
		}
	}

	if err := inv.EditText(ctx, aiWorkingText); err != nil {
		return err
	}

	var parts []string
	if reply != nil {
		var chainLines []string
		seen := map[int]struct{}{inv.Message.ID: {}}
		cur := reply
		for hop := 0; hop < 10 && cur != nil; hop++ {
			seen[cur.ID] = struct{}{}
			sender := inv.Client.Peers().Title(cur.Sender)
			if sender == "" {
				sender = "当事人"
			}
			if cleaned := cleanAIContextText(cur.Text); cleaned != "" {
				chainLines = append(chainLines, sender+": "+cleaned)
			}
			if cur.ReplyToID == 0 || (cur.ReplyToPeer != nil && bot.PeerID(cur.ReplyToPeer) != cur.ChatID) {
				break
			}
			if _, dup := seen[cur.ReplyToID]; dup {
				break
			}
			prev, prevErr := inv.Client.GetReply(ctx, cur)
			if prevErr != nil || prev == nil {
				break
			}
			cur = prev
		}
		slices.Reverse(chainLines)
		if len(chainLines) > 0 {
			parts = append(parts, "核心回复链：\n"+strings.Join(chainLines, "\n"))
		}
		if !explicitCount {
			count = min(count, 35)
		}
	}

	rows, title, _ := s.readChatMessages(ctx, inv.Client, inv.Message.ChatID, inv.Message.ID, inv.Message.TopicID, count, 0)
	if len(rows) > 0 {
		parts = append(parts, fmt.Sprintf("群聊「%s」近期上下文：\n%s", title, sumFormatMessages(rows)))
	}
	if note != "" {
		parts = append(parts, "补充说明：\n"+note)
	}
	if len(parts) == 0 {
		return kit.Fail("未找到可供断案的上下文消息")
	}

	sel, err := cfg.applySelectionOverride(cfg.selection("chat"), mod.Tag, mod.Model)
	if err != nil {
		return err
	}
	sysPrompt := judgePrompt
	if mod.Persona != "" {
		sysPrompt = cfg.effectiveSystemPrompt(mod.Persona) + "\n\n" + judgePrompt
	}
	preview := newLivePreview(ctx, inv, aiWorkingText)
	defer preview.cleanup(ctx)

	heading := "群聊断案"
	if note != "" {
		heading = "群聊断案：" + note
	}
	answer, sources, model, err := askWithFallback(ctx, cfgWithMessageBudget(cfg, len(rows)), sel, false, mod.Tag != "", strings.Join(parts, "\n\n"), sysPrompt, chatOptions{}, preview.onDelta)
	if err != nil {
		return err
	}
	if inv.Client.CanSendRich() {
		if blocks := answerRich(heading, answer, sources, model, cfg.Collapse); bot.RichFits(blocks) {
			err := deliverRich(ctx, inv, blocks, replyAnchor(inv.Message, reply))
			if !bot.RichRejected(err) {
				return err
			}
		}
	}
	body := markdownToHTML(answer, cfg.Collapse) + sourcesHTML(sources)
	return deliverAnswer(ctx, inv, answerPages(heading, body, model, cfg.Collapse), replyAnchor(inv.Message, reply))
}
