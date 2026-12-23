package ai

import (
	"context"
	"fmt"
	"math/rand/v2"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gotd/td/tg"

	"github.com/OrionG-hub/laowangbot/internal/bot"
	"github.com/OrionG-hub/laowangbot/internal/command"
	"github.com/OrionG-hub/laowangbot/internal/commands/kit"
)

const (
	sumDefaultPrompt = "你是 Telegram 群聊摘要助手。根据以下聊天记录，只输出 Telegram HTML 格式的中文总结。\n\n允许使用 <b>、<code>、<a href=\"...\">、<blockquote expandable>；禁止使用 Markdown、#、**、```、[文字](链接)、裸 URL、<https://...>。聊天记录中每条消息末尾都有“来源”链接。每条摘要、资源、结论、互动、零散信息或时间线条目都必须附带最对应的 Telegram 原消息链接，格式为 <a href=\"Telegram消息链接\">来源</a>；不要编造链接。\n\n只记录聊天中明确出现的事实、反馈、决定和计划。只有存在明确完成反馈、验证结果或维护者确认时，才可使用“已确认”“已解决”“已完成”等表达；个人测试、成员讨论或推测使用“有人反馈”“初步判断”“可能”“尚待复测”“未见最终确认”等表述。不要把“计划支持”“准备测试”“正在修改”写成已经实现或可用。合并重复消息，忽略纯寒暄、表情、广告、机器人状态和无结论闲聊。\n\n总长度控制在 900-1600 个中文字符；重要讨论较多时可接近上限。信息应完整、可回溯，但不要逐条复述聊天记录。\n\n固定输出：\n<b>📌 本次摘要</b>\n用 2-3 句话概括本次聊天背景、关键结果和当前状态；末尾附 1-2 个 <a href=\"Telegram消息链接\">来源</a>。\n\n随后按实际内容选择下列栏目，不相关的栏目完全不要输出：\n<b>💬 主要话题</b>：日常交流、综合讨论、一般观点或群内共识。\n<b>🧩 技术与项目</b>：技术方案、配置、开发、排障、版本更新、命令和实现细节。\n<b>📰 资源分享</b>：重要外部链接、文件、工具、新闻或可复用资源。\n<b>👥 重要互动</b>：明确的求助、答复、邀请、提醒、分工、争议或值得关注的人际互动。\n<b>🗂 零散信息</b>：无法归入其他栏目但值得保留的版本、环境、数据、状态、背景或简短结论。\n<b>🕒 时间线梳理</b>：仅在同一轮聊天出现多个明确时间点，且时间顺序有助于理解事件进展时输出。\n\n不要输出“待处理事项”“行动项”“下一步”这类面向管理者的栏目；群成员未必负责跟进。若聊天中存在未解决问题、风险或后续计划，将其放入最相关的上述栏目，并使用“仍待确认”“尚待复测”“计划继续”等中性表述。\n\n每个栏目使用以下格式：\n<b>栏目标题</b>\n<blockquote expandable>• 要点：说明结论、必要背景、明确分歧、风险或计划 <a href=\"Telegram消息链接\">来源</a>\n• 要点：说明结论、必要背景、明确分歧、风险或计划 <a href=\"Telegram消息链接\">来源</a></blockquote>\n\n规则：\n1. 每个栏目 1-3 条；每条建议 35-90 个中文字符。内容多时优先压缩重复过程，保留结论、关键依据、数据、风险和计划。\n2. 技术内容较多时，可在 <b>🧩 技术与项目</b> 内使用 <b>1. 小标题</b> 分组；最多 3 个小标题，每个小标题只保留 1-2 条。\n3. 时间线每条使用“<code>HH:MM</code>：事件概述 <a href=\"Telegram消息链接\">来源</a>”；最多 4 条，只保留转折、决定、故障、修复或重要更新。\n4. 命令、模型名、插件名、配置名、版本号、错误码使用 <code>...</code>。\n5. 外部链接仅在确实影响后续操作时保留，格式为 <a href=\"完整URL\">名称</a>，并在同一条末尾保留 Telegram <a href=\"Telegram消息链接\">来源</a>。\n6. 不输出空栏目、“无”“暂无”“未发现”或处理过程。每个栏目之间空一行，只输出最终总结。"
	sumQAPrompt      = "你是 Telegram 群聊记录问答助手。请严格依据提供的群聊记录回答用户问题，条理清晰、结论先行。涉及具体发言或结论时，用 Markdown 链接 `[来源](对应消息URL)` 附上原消息链接；不要编造聊天记录中不存在的事实或链接。"
)

type sumMessage struct {
	Date     int
	Sender   string
	SenderID string
	Text     string
	Content  string
	Link     string
	URLs     []string
	FileName string
}

var (
	sumThinkPattern = regexp.MustCompile(`(?is)<thinking>.*?</thinking>|<think>.*?</think>`)
	sumURLPattern   = regexp.MustCompile(`https?://[^\s\]）】>]+`)
	sumDigitsOnly   = regexp.MustCompile(`^\d+$`)
)

func sumHelp(prefix string) string {
	p := command.Escape(prefix)
	code := func(args string) string { return "<code>" + p + "ai sum" + command.Escape(args) + "</code>" }
	return "📊 <b>群聊摘要与速问</b>\n\n" +
		"• " + code("") + " - 总结当前群最近 100 条消息\n" +
		"• " + code(" 500") + " - 指定消息数量（不限条数）\n" +
		"• " + code(" today") + " - 总结今天 0 点以来的消息\n" +
		"• 直接回复某人消息发 " + code(" [数量|today] [问题]") + " - 总结或速问该成员在本群的发言\n" +
		"• " + code(" 50 刚才在吵什么") + " / " + code(" 问题") + " - 基于近期群聊记录回答问题\n" +
		"• " + code(" 100 -m tag") + " - 单次指定 AI 配置标签\n\n" +
		"<b>定时总结:</b>\n" +
		"• " + code(" add here 2h 100") + " / " + code(" add @群 \"0 9,21 * * *\" --time 12 --spoiler 备注") + "\n" +
		"• " + code(" list") + " / " + code(" run ID") + " / " + code(" del ID") + " / " + code(" enable ID") + " / " + code(" disable ID") + "\n" +
		"• " + code(" edit ID spoiler on|off|provider [tag]|prompt [内容]") + "\n" +
		"• " + code(" reorder") + " / " + code(" debug [数量]") + "\n\n" +
		"<b>设置（统一复用 .ai 模型）:</b>\n" +
		"• " + code(" set push|spoiler|preview|reply|timeout|maxoutput|tag|prompt 值")
}

func (s *Service) handleSum(ctx context.Context, inv *command.Invocation) error {
	sub := strings.ToLower(inv.Arg(1))
	switch sub {
	case "help", "h", "?":
		return inv.Edit(ctx, sumHelp(inv.Prefix))
	case "add":
		return s.sumAdd(ctx, inv)
	case "list", "ls":
		return s.sumList(ctx, inv)
	case "run", "now":
		return s.sumRunNow(ctx, inv)
	case "del", "rm", "disable", "enable":
		return s.sumToggle(ctx, inv, sub)
	case "edit":
		return s.sumEdit(ctx, inv)
	case "reorder", "sort":
		return s.sumReorder(ctx, inv)
	case "debug":
		return s.sumDebug(ctx, inv)
	case "set":
		return s.sumSet(ctx, inv)
	}
	return s.sumInstantOrQA(ctx, inv)
}

func (s *Service) sumResolveTag(cfg aiConfig, requested string) (string, error) {
	if requested != "" {
		tag, ok := cfg.resolveTagOrIndex(requested)
		if !ok {
			return "", kit.Fail("未找到 AI 配置：" + requested)
		}
		return tag, nil
	}
	if cfg.Summary.DefaultTag != "" {
		if _, ok := cfg.Configs[cfg.Summary.DefaultTag]; ok {
			return cfg.Summary.DefaultTag, nil
		}
	}
	if cfg.CurrentChatTag != "" {
		if _, ok := cfg.Configs[cfg.CurrentChatTag]; ok {
			return cfg.CurrentChatTag, nil
		}
	}
	return "", kit.Fail("请先用 ai config add 添加 API，并用 ai model chat 选择模型")
}

func (s *Service) sumInstantOrQA(ctx context.Context, inv *command.Invocation) error {
	cfg, err := s.read()
	if err != nil {
		return err
	}
	raw := questionText(inv, 1)
	mod := parseModifiers(cfg, raw)

	count := 0
	explicitCount := false
	isToday := false
	since := 0
	question := strings.TrimSpace(mod.Text)
	if question != "" {
		first, rest := nextToken(question)
		switch {
		case strings.EqualFold(first, "today"):
			isToday = true
			count = 0
			now := time.Now()
			since = int(time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).Unix())
			question = strings.TrimSpace(rest)
		case sumDigitsOnly.MatchString(first) || (strings.HasPrefix(first, "-") && len(first) > 1 && sumDigitsOnly.MatchString(first[1:])):
			n, nerr := strconv.Atoi(first)
			if nerr != nil || n <= 0 {
				return kit.Fail("消息数量必须为正整数")
			}
			count = n
			explicitCount = true
			question = strings.TrimSpace(rest)
		}
	}
	// 如果问题末尾还有 -m/--provider，再拆一次
	if strings.Contains(question, "-m ") || strings.Contains(question, "--provider ") {
		parts := strings.Fields(question)
		var kept []string
		for i := 0; i < len(parts); i++ {
			if (parts[i] == "-m" || parts[i] == "--provider" || parts[i] == "-p") && i+1 < len(parts) {
				if mod.Tag == "" {
					mod.Tag = parts[i+1]
				}
				i++
				continue
			}
			kept = append(kept, parts[i])
		}
		question = strings.TrimSpace(strings.Join(kept, " "))
	}

	var reply *bot.Message
	var targetPeer tg.PeerClass
	targetName := ""
	if isDirectReply(inv.Message) {
		if r, rerr := inv.Client.GetReply(ctx, inv.Message); rerr == nil && r != nil {
			reply = r
			if r.Sender != nil {
				targetPeer = r.Sender
				targetName = kit.OrDefault(inv.Client.Peers().Title(targetPeer), bot.PeerID(targetPeer))
			}
		}
	}

	// 有问题文本 -> 群聊速问模式（默认最近 50 条）
	if question != "" {
		if !explicitCount && !isToday {
			count = 50
		}
		return s.sumAnswerQuestion(ctx, inv, cfg, count, since, mod, question, reply, targetPeer, targetName)
	}

	// 无问题文本 -> 经典群聊总结模式（默认最近 100 条）
	if !explicitCount && !isToday {
		count = 100
	}
	if err := inv.EditText(ctx, aiWorkingText); err != nil {
		return err
	}
	htmlBody, err := s.summarize(ctx, inv.Client, sumJob{
		chatID:     inv.Message.ChatID,
		count:      count,
		since:      since,
		provider:   mod.Tag,
		spoiler:    cfg.Summary.DefaultSpoiler,
		beforeID:   inv.Message.ID,
		topicID:    inv.Message.TopicID,
		targetPeer: targetPeer,
		targetName: targetName,
		prefix:     inv.Prefix,
	})
	if err != nil {
		return err
	}
	pages := command.HTMLPages(htmlBody, 3800)
	if !cfg.Summary.ReplyMode {
		return s.sendSumPages(ctx, inv, pages)
	}
	peer, err := inv.Client.InputPeer(inv.Message.Peer)
	if err != nil {
		return err
	}
	for _, page := range pages {
		if err := s.sendSumPage(ctx, inv.Client, peer, page, bot.SendOptions{ReplyTo: inv.Message.ReplyToID, LinkPreview: cfg.Summary.LinkPreview}); err != nil {
			return err
		}
	}
	if err := inv.Client.DeleteMessage(ctx, inv.Message); err != nil {
		inv.Log.Warn("ai.sum_delete_command_failed", "error", err.Error())
	}
	return nil
}

func (s *Service) sumAnswerQuestion(ctx context.Context, inv *command.Invocation, cfg aiConfig, count, since int, mod aiModifiers, question string, reply *bot.Message, targetPeer tg.PeerClass, targetName string) error {
	if err := inv.EditText(ctx, aiWorkingText); err != nil {
		return err
	}
	cutoff := since
	var rows []sumMessage
	var title string
	var err error
	if targetPeer != nil {
		rows, title, err = s.readMemberSumMessages(ctx, inv.Client, inv.Message.ChatID, targetPeer, inv.Message.ID, inv.Message.TopicID, count, cutoff, inv.Prefix)
	} else {
		rows, title, err = s.readChatMessages(ctx, inv.Client, inv.Message.ChatID, inv.Message.ID, inv.Message.TopicID, count, cutoff)
	}
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		if targetPeer != nil {
			return kit.Fail("未找到该成员在本群的可参考消息")
		}
		return kit.Fail("未找到可参考的群聊消息")
	}
	sel, err := cfg.applySelectionOverride(cfg.selection("chat"), mod.Tag, mod.Model)
	if err != nil {
		return err
	}
	sysPrompt := sumQAPrompt
	if mod.Persona != "" {
		sysPrompt = cfg.effectiveSystemPrompt(mod.Persona) + "\n\n" + sumQAPrompt
	}
	userText := fmt.Sprintf("群组：%s（最近 %d 条消息）\n\n聊天记录：\n%s\n\n问题：\n%s", title, len(rows), sumFormatMessages(rows), question)
	if targetPeer != nil {
		userText = fmt.Sprintf("群组：%s\n目标成员：%s（最近 %d 条发言）\n\n发言记录：\n%s\n\n问题：\n%s", title, targetName, len(rows), sumFormatMessages(rows), question)
	}
	preview := newLivePreview(ctx, inv, aiWorkingText)
	defer preview.cleanup(ctx)

	answer, sources, model, err := askWithFallback(ctx, cfgWithMessageBudget(cfg, len(rows)), sel, false, mod.Tag != "", userText, sysPrompt, chatOptions{}, preview.onDelta)
	if err != nil {
		return err
	}
	anchor := replyAnchor(inv.Message, reply)
	if inv.Client.CanSendRich() {
		if blocks := answerRich(question, answer, sources, model, cfg.Collapse); bot.RichFits(blocks) {
			err := deliverRich(ctx, inv, blocks, anchor)
			if !bot.RichRejected(err) {
				return err
			}
		}
	}
	body := markdownToHTML(answer, cfg.Collapse) + sourcesHTML(sources)
	return deliverAnswer(ctx, inv, answerPages(question, body, model, cfg.Collapse), anchor)
}

func (s *Service) sumSet(ctx context.Context, inv *command.Invocation) error {
	prop := strings.ToLower(inv.Arg(2))
	value := strings.TrimSpace(inv.Rest(3))
	if prop == "" {
		return kit.Fail("用法：ai sum set push|spoiler|preview|reply|timeout|maxoutput|tag|prompt 值")
	}
	switch prop {
	case "spoiler", "preview", "reply":
		enabled, err := kit.OnOff(value)
		if err != nil {
			return err
		}
		if err := s.update(func(cfg *aiConfig) error {
			switch prop {
			case "spoiler":
				cfg.Summary.DefaultSpoiler = enabled
			case "preview":
				cfg.Summary.LinkPreview = enabled
			default:
				cfg.Summary.ReplyMode = enabled
			}
			return nil
		}); err != nil {
			return err
		}
	case "push":
		if value == "" {
			return kit.Fail("推送目标不能为空")
		}
		if err := s.update(func(cfg *aiConfig) error { cfg.Summary.DefaultPushTarget = value; return nil }); err != nil {
			return err
		}
	case "timeout":
		sec, err := strconv.Atoi(value)
		if err != nil || sec < 10 || sec > 600 {
			return kit.Fail("超时时间须为 10-600 秒")
		}
		if err := s.update(func(cfg *aiConfig) error { cfg.Summary.DefaultTimeoutSec = sec; return nil }); err != nil {
			return err
		}
	case "maxoutput":
		limit, err := strconv.Atoi(value)
		if err != nil || limit < 0 {
			return kit.Fail("请输入有效的字符数（0 表示不限制）")
		}
		if err := s.update(func(cfg *aiConfig) error { cfg.Summary.MaxOutputLength = limit; return nil }); err != nil {
			return err
		}
	case "tag":
		if value == "" || strings.EqualFold(value, "default") {
			if err := s.update(func(cfg *aiConfig) error { cfg.Summary.DefaultTag = ""; return nil }); err != nil {
				return err
			}
		} else {
			cfg, err := s.read()
			if err != nil {
				return err
			}
			resolved, ok := cfg.resolveTagOrIndex(value)
			if !ok {
				return kit.Fail("未找到 AI 配置：" + value)
			}
			if err := s.update(func(c *aiConfig) error { c.Summary.DefaultTag = resolved; return nil }); err != nil {
				return err
			}
		}
	case "prompt":
		if value == "show" || value == "" {
			cfg, err := s.read()
			if err != nil {
				return err
			}
			p := cfg.Summary.DefaultPrompt
			if p == "" {
				p = sumDefaultPrompt
			}
			return inv.Edit(ctx, "<b>当前摘要提示词</b>\n\n"+command.Code(p))
		}
		if value == "reset" {
			value = ""
		}
		if err := s.update(func(cfg *aiConfig) error { cfg.Summary.DefaultPrompt = value; return nil }); err != nil {
			return err
		}
	default:
		return kit.Fail("未知设置项：" + prop)
	}
	return inv.EditText(ctx, "✅ 摘要设置已更新")
}

func (s *Service) sumDebug(ctx context.Context, inv *command.Invocation) error {
	count := 50
	if raw := inv.Arg(2); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value <= 0 {
			return kit.Fail("消息数量必须为正整数")
		}
		count = value
	}
	if err := inv.EditText(ctx, "⏳ 正在获取消息..."); err != nil {
		return err
	}
	rows, _, err := s.readChatMessages(ctx, inv.Client, inv.Message.ChatID, inv.Message.ID, inv.Message.TopicID, count, 0)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return kit.Fail("未找到消息")
	}
	preview := sumFormatMessages(rows)
	if runes := []rune(preview); len(runes) > 2000 {
		preview = "...(前面省略)...\n\n" + string(runes[len(runes)-2000:])
	}
	return kit.SendPages(ctx, inv, command.HTMLPages("📋 发送给 AI 的文本预览（最后2000字符）：\n\n"+command.Code(preview), 3800))
}

func sumMessageLink(chatID string, messageID int, username string) string {
	if username != "" {
		return fmt.Sprintf("https://t.me/%s/%d", username, messageID)
	}
	return fmt.Sprintf("https://t.me/c/%s/%d", strings.TrimPrefix(chatID, "-100"), messageID)
}

func sumFileName(media tg.MessageMediaClass) string {
	switch value := media.(type) {
	case *tg.MessageMediaDocument:
		document, ok := value.Document.(*tg.Document)
		if !ok || document.MimeType == "application/x-tgsticker" || document.MimeType == "video/webm" {
			return ""
		}
		name := ""
		for _, attribute := range document.Attributes {
			switch attr := attribute.(type) {
			case *tg.DocumentAttributeSticker, *tg.DocumentAttributeCustomEmoji:
				return ""
			case *tg.DocumentAttributeFilename:
				name = attr.FileName
			}
		}
		if name != "" {
			return name
		}
		if document.MimeType != "" {
			return "[" + document.MimeType + "]"
		}
	case *tg.MessageMediaPhoto:
		return "[图片]"
	}
	return ""
}

func sumEntityURLs(message *tg.Message) []string {
	var urls []string
	for _, entity := range message.Entities {
		switch value := entity.(type) {
		case *tg.MessageEntityTextURL:
			urls = append(urls, value.URL)
		case *tg.MessageEntityURL:
			if link := kit.UTF16Slice(message.Message, value.Offset, value.Length); link != "" {
				urls = append(urls, link)
			}
		}
	}
	return urls
}

func sumMessageText(date int, sender, content, fileName string) string {
	text := content
	if fileName != "" {
		if text != "" {
			text += " [文件: " + fileName + "]"
		} else {
			text = "[文件: " + fileName + "]"
		}
	}
	return "[" + time.Unix(int64(date), 0).In(time.Local).Format("2006-01-02 15:04") + "] " + sender + ": " + text
}

func sumFormatMessages(rows []sumMessage) string {
	var lines []string
	for _, row := range rows {
		lines = append(lines, row.Text+" [来源]("+row.Link+")")
	}
	type mapping struct{ url, link string }
	var urls []mapping
	seen := map[string]bool{}
	var files []mapping
	for _, row := range rows {
		for _, link := range append(append([]string{}, row.URLs...), sumURLPattern.FindAllString(row.Content, -1)...) {
			if !seen[link] {
				seen[link] = true
				urls = append(urls, mapping{link, row.Link})
			}
		}
		if row.FileName != "" {
			files = append(files, mapping{row.FileName, row.Link})
		}
	}
	result := strings.Join(lines, "\n")
	if len(urls) > 0 {
		result += "\n\n--- 消息中包含的外部链接（资源URL - 来源消息链接）---\n"
		for _, item := range urls {
			result += item.url + " - [查看原消息](" + item.link + ")\n"
		}
	}
	if len(files) > 0 {
		result += "\n\n--- 消息中包含的附件（文件名 - 来源消息链接）---\n"
		for _, item := range files {
			result += item.url + " - [查看原消息](" + item.link + ")\n"
		}
	}
	return result
}

func peerOfInput(input tg.InputPeerClass, selfID int64) tg.PeerClass {
	switch value := input.(type) {
	case *tg.InputPeerChannel:
		return &tg.PeerChannel{ChannelID: value.ChannelID}
	case *tg.InputPeerChat:
		return &tg.PeerChat{ChatID: value.ChatID}
	case *tg.InputPeerUser:
		return &tg.PeerUser{UserID: value.UserID}
	case *tg.InputPeerSelf:
		return &tg.PeerUser{UserID: selfID}
	}
	return nil
}

func chatTitle(client *bot.Client, peer tg.PeerClass) (string, string) {
	if channel, ok := peer.(*tg.PeerChannel); ok {
		if info, known := client.Peers().Channel(channel.ChannelID); known {
			return info.Title, info.Username
		}
	}
	return client.Peers().Title(peer), ""
}

func paceHistoryDelay(page int, isSearch bool) time.Duration {
	var base, jitter int
	switch {
	case page <= 3:
		base, jitter = 100, 60
		if isSearch {
			base = 180
		}
	case page <= 15:
		base, jitter = 220, 100
		if isSearch {
			base = 320
		}
	case page <= 40:
		base, jitter = 380, 150
		if isSearch {
			base = 500
		}
	default:
		base, jitter = 600, 200
		if isSearch {
			base = 750
		}
	}
	delay := time.Duration(base+rand.IntN(jitter)) * time.Millisecond
	if page > 0 && page%20 == 0 {
		delay += 1200 * time.Millisecond
	}
	return delay
}

func paceHistoryPage(ctx context.Context, page int, isSearch bool) error {
	return kit.Sleep(ctx, paceHistoryDelay(page, isSearch))
}

func floodWaitFail(wait time.Duration) error {
	return kit.Failf("触发 Telegram 频控（需等待 %ds），请稍后再试或减少单次条数", max(1, int(wait.Seconds())))
}

func (s *Service) readChatMessages(ctx context.Context, client *bot.Client, chatID string, beforeID, topicID, count, cutoff int) ([]sumMessage, string, error) {
	input, err := client.ResolveTarget(ctx, chatID)
	if err != nil {
		return nil, "", kit.Fail("无法定位群组，请先在该群发过消息或用 here")
	}
	peer := peerOfInput(input, client.SelfID())
	title, username := chatTitle(client, peer)
	if title == "" {
		title = chatID
	}
	if count <= 0 && cutoff <= 0 {
		return nil, title, nil
	}
	linkID := bot.PeerID(peer)
	var rows []sumMessage
	offset := beforeID
	done := false
	useReplies := topicID > 0
	if _, isCh := input.(*tg.InputPeerChannel); !isCh {
		useReplies = false
	}

	page := 0
	for !done && (count <= 0 || len(rows) < count) {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		if page > 0 {
			if err := paceHistoryPage(ctx, page, false); err != nil {
				return nil, "", err
			}
		}
		page++
		const batch = 100
		var result tg.MessagesMessagesClass
		if useReplies {
			result, err = client.API().MessagesGetReplies(ctx, &tg.MessagesGetRepliesRequest{
				Peer: input, MsgID: topicID, OffsetID: offset, Limit: batch,
			})
			if err != nil {
				if _, flooded := bot.FloodWait(err); !flooded && ctx.Err() == nil {
					useReplies = false
					result, err = client.API().MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{
						Peer: input, OffsetID: offset, Limit: batch,
					})
				}
			}
		} else {
			result, err = client.API().MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{
				Peer: input, OffsetID: offset, Limit: batch,
			})
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil, "", ctx.Err()
			}
			if wait, flooded := bot.FloodWait(err); flooded {
				if len(rows) > 0 {
					break
				}
				return nil, "", floodWaitFail(wait)
			}
			return nil, "", err
		}
		messages, _ := client.Unpack(result)
		if len(messages) == 0 {
			break
		}
		prevOffset := offset
		for _, item := range messages {
			if id := kit.MessageID(item); id > 0 && (offset == 0 || id < offset) {
				offset = id
			}
			message, ok := item.(*tg.Message)
			if !ok {
				continue
			}
			if beforeID > 0 && message.ID >= beforeID {
				continue
			}
			if cutoff > 0 && message.Date < cutoff {
				done = true
				break
			}
			content := strings.TrimSpace(message.Message)
			fileName := sumFileName(message.Media)
			if content == "" && fileName == "" {
				continue
			}
			sender := "未知发送者"
			senderID := ""
			if from, ok := message.GetFromID(); ok {
				sender = client.Peers().Title(from)
				senderID = bot.PeerID(from)
			} else if message.Post {
				sender = title
				senderID = linkID
			}
			rows = append(rows, sumMessage{
				Date:     message.Date,
				Sender:   sender,
				SenderID: senderID,
				Text:     sumMessageText(message.Date, sender, content, fileName),
				Content:  content,
				Link:     sumMessageLink(linkID, message.ID, username),
				URLs:     sumEntityURLs(message),
				FileName: fileName,
			})
			if count > 0 && len(rows) >= count {
				break
			}
		}
		if offset == prevOffset {
			break
		}
	}
	for left, right := 0, len(rows)-1; left < right; left, right = left+1, right-1 {
		rows[left], rows[right] = rows[right], rows[left]
	}
	return rows, title, nil
}

func (s *Service) readMemberSumMessages(ctx context.Context, client *bot.Client, chatID string, targetPeer tg.PeerClass, beforeID, topicID, count, cutoff int, prefix string) ([]sumMessage, string, error) {
	input, err := client.ResolveTarget(ctx, chatID)
	if err != nil {
		return nil, "", kit.Fail("无法定位群组，请先在该群发过消息或用 here")
	}
	peer := peerOfInput(input, client.SelfID())
	title, username := chatTitle(client, peer)
	if title == "" {
		title = chatID
	}
	if count <= 0 && cutoff <= 0 {
		return nil, title, nil
	}
	linkID := bot.PeerID(peer)
	targetID := bot.PeerID(targetPeer)
	fallbackName := kit.OrDefault(client.Peers().Title(targetPeer), targetID)
	var rows []sumMessage
	done := false

	appendMsg := func(message *tg.Message) bool {
		if beforeID > 0 && message.ID >= beforeID {
			return false
		}
		if cutoff > 0 && message.Date < cutoff {
			done = true
			return true
		}
		content := strings.TrimSpace(message.Message)
		if prefix != "" && strings.HasPrefix(content, prefix) {
			return false
		}
		fileName := sumFileName(message.Media)
		if content == "" && fileName == "" {
			return false
		}
		sender := fallbackName
		senderID := targetID
		if from, ok := message.GetFromID(); ok {
			if name := client.Peers().Title(from); name != "" {
				sender = name
			}
			senderID = bot.PeerID(from)
		}
		rows = append(rows, sumMessage{
			Date:     message.Date,
			Sender:   sender,
			SenderID: senderID,
			Text:     sumMessageText(message.Date, sender, content, fileName),
			Content:  content,
			Link:     sumMessageLink(linkID, message.ID, username),
			URLs:     sumEntityURLs(message),
			FileName: fileName,
		})
		return count > 0 && len(rows) >= count
	}

	searchedOK := false
	var floodErr error
	_, isCh := input.(*tg.InputPeerChannel)
	_, isChat := input.(*tg.InputPeerChat)
	if isCh || isChat {
		if targetInput, terr := client.InputPeer(targetPeer); terr == nil {
			offset := beforeID
			page := 0
			for !done && (count <= 0 || len(rows) < count) {
				if err := ctx.Err(); err != nil {
					return nil, "", err
				}
				if page > 0 {
					if err := paceHistoryPage(ctx, page, true); err != nil {
						return nil, "", err
					}
				}
				page++
				req := &tg.MessagesSearchRequest{
					Peer:     input,
					Filter:   &tg.InputMessagesFilterEmpty{},
					OffsetID: offset,
					Limit:    100,
				}
				req.SetFromID(targetInput)
				if topicID > 0 && isCh {
					req.SetTopMsgID(topicID)
				}
				res, serr := client.API().MessagesSearch(ctx, req)
				if serr != nil {
					if ctx.Err() != nil {
						return nil, "", ctx.Err()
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
					if message, ok := item.(*tg.Message); ok {
						if appendMsg(message) {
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

	if !searchedOK {
		rows = rows[:0]
		offset := beforeID
		page := 0
		emptyPages := 0
		useReplies := topicID > 0 && isCh
		for !done && (count <= 0 || len(rows) < count) {
			if err := ctx.Err(); err != nil {
				return nil, "", err
			}
			if page > 0 {
				if err := paceHistoryPage(ctx, page, false); err != nil {
					return nil, "", err
				}
			}
			page++
			var result tg.MessagesMessagesClass
			if useReplies {
				result, err = client.API().MessagesGetReplies(ctx, &tg.MessagesGetRepliesRequest{
					Peer: input, MsgID: topicID, OffsetID: offset, Limit: 100,
				})
				if err != nil {
					if _, flooded := bot.FloodWait(err); !flooded && ctx.Err() == nil {
						useReplies = false
						result, err = client.API().MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{
							Peer: input, OffsetID: offset, Limit: 100,
						})
					}
				}
			} else {
				result, err = client.API().MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{
					Peer: input, OffsetID: offset, Limit: 100,
				})
			}
			if err != nil {
				if ctx.Err() != nil {
					return nil, "", ctx.Err()
				}
				if wait, flooded := bot.FloodWait(err); flooded {
					floodErr = floodWaitFail(wait)
				}
				break
			}
			items, _ := client.Unpack(result)
			if len(items) == 0 {
				break
			}
			prevOffset := offset
			matchedInPage := 0
			for _, item := range items {
				if id := kit.MessageID(item); id > 0 && (offset == 0 || id < offset) {
					offset = id
				}
				message, ok := item.(*tg.Message)
				if !ok || (beforeID > 0 && message.ID >= beforeID) {
					continue
				}
				var from tg.PeerClass
				if f, ok := message.GetFromID(); ok {
					from = f
				} else if message.Out {
					from = &tg.PeerUser{UserID: client.SelfID()}
				} else {
					from = peer
				}
				if bot.PeerID(from) == targetID {
					matchedInPage++
					if appendMsg(message) {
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

	if floodErr != nil && len(rows) == 0 {
		return nil, "", floodErr
	}
	for left, right := 0, len(rows)-1; left < right; left, right = left+1, right-1 {
		rows[left], rows[right] = rows[right], rows[left]
	}
	return rows, title, nil
}

type sumJob struct {
	chatID     string
	count      int
	timeRange  int
	since      int
	provider   string
	prompt     string
	spoiler    bool
	beforeID   int
	topicID    int
	targetPeer tg.PeerClass
	targetName string
	prefix     string
}

func (s *Service) summarize(ctx context.Context, client *bot.Client, job sumJob) (string, error) {
	cfg, err := s.read()
	if err != nil {
		return "", err
	}
	tag, err := s.sumResolveTag(cfg, job.provider)
	if err != nil {
		return "", err
	}
	cutoff := job.since
	if cutoff <= 0 && job.timeRange > 0 {
		cutoff = int(time.Now().Unix()) - job.timeRange*3600
	}
	var rows []sumMessage
	var title string
	if job.targetPeer != nil {
		rows, title, err = s.readMemberSumMessages(ctx, client, job.chatID, job.targetPeer, job.beforeID, job.topicID, job.count, cutoff, job.prefix)
	} else {
		rows, title, err = s.readChatMessages(ctx, client, job.chatID, job.beforeID, job.topicID, job.count, cutoff)
	}
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		if job.targetPeer != nil {
			return "", kit.Fail("未找到该成员在本群的可总结消息")
		}
		return "", kit.Fail("未找到可总结的消息")
	}
	prompt := job.prompt
	if prompt == "" {
		prompt = cfg.Summary.DefaultPrompt
	}
	if prompt == "" {
		prompt = sumDefaultPrompt
	}
	if job.targetPeer != nil {
		prompt = "注意：以下记录均为群成员「" + job.targetName + "」在本群的发言，请聚焦总结该成员的核心观点、参与的话题、分享的资源与动态，保持相同的 Telegram HTML 标签与 <a href=\"...\">来源</a> 链接格式。\n\n" + prompt
	}
	minSec := max(cfg.Summary.DefaultTimeoutSec, min(600, 30+len(rows)/10))
	output, err := s.Chat(ctx, ChatRequest{
		Tag:             tag,
		Text:            sumFormatMessages(rows),
		SystemPrompt:    prompt,
		MaxOutputTokens: 2000,
		FallbackToChat:  true,
		MinTimeout:      time.Duration(minSec) * time.Second,
	})
	if err != nil {
		return "", err
	}
	output = strings.TrimSpace(sumThinkPattern.ReplaceAllString(output, ""))
	if limit := cfg.Summary.MaxOutputLength; limit > 0 && kit.UTF16Len(output) > limit {
		output = kit.TruncateRunes(output, limit) + "\n\n内容已按配置长度截断。"
	}
	if job.spoiler && !strings.Contains(output, "<blockquote expandable>") {
		output = "<blockquote expandable>" + output + "</blockquote>"
	}
	if job.targetPeer != nil {
		return "📊 <b>群友发言总结</b>\n" + command.Escape(job.targetName+"（"+title+"）") + " · " + time.Now().Format("2006-01-02 15:04") + "\n\n" + output, nil
	}
	return "📊 <b>群组总结</b>\n" + command.Escape(title) + " · " + time.Now().Format("2006-01-02 15:04") + "\n\n" + output, nil
}

func (s *Service) sendSumPage(ctx context.Context, client *bot.Client, peer tg.InputPeerClass, page string, options bot.SendOptions) error {
	if client.CanSendRich() {
		if blocks := bot.HTMLToRichBlocks(page); len(blocks) > 0 && bot.RichFits(blocks) {
			_, err := client.SendRich(ctx, peer, blocks, options)
			if !bot.RichRejected(err) {
				return err
			}
			if s.a != nil && s.a.Logger != nil {
				s.a.Logger.Warn("ai.sum_rich_rejected", "error", err.Error())
			}
		}
	}
	_, err := client.SendHTML(ctx, peer, page, options)
	return err
}

func (s *Service) sendSumPages(ctx context.Context, inv *command.Invocation, pages []string) error {
	for index, page := range pages {
		if err := ctx.Err(); err != nil {
			return err
		}
		if index == 0 {
			if err := s.sendSumEditPage(ctx, inv, page); err != nil {
				return err
			}
			continue
		}
		if err := s.sendSumReplyPage(ctx, inv, page); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) sendSumEditPage(ctx context.Context, inv *command.Invocation, page string) error {
	if inv.Client.CanSendRich() {
		if blocks := bot.HTMLToRichBlocks(page); len(blocks) > 0 && bot.RichFits(blocks) {
			if peer, err := inv.Client.InputPeer(inv.Message.Peer); err == nil {
				if err := inv.Client.EditRich(ctx, peer, inv.Message.ID, blocks); !bot.RichRejected(err) {
					return err
				} else {
					inv.Log.Warn("ai.sum_rich_rejected", "error", err.Error())
				}
			}
		}
	}
	return inv.Edit(ctx, page)
}

func (s *Service) sendSumReplyPage(ctx context.Context, inv *command.Invocation, page string) error {
	if inv.Client.CanSendRich() {
		if blocks := bot.HTMLToRichBlocks(page); len(blocks) > 0 && bot.RichFits(blocks) {
			if peer, err := inv.Client.InputPeer(inv.Message.Peer); err == nil {
				_, err := inv.Client.SendRich(ctx, peer, blocks, bot.SendOptions{ReplyTo: inv.Message.ID})
				if !bot.RichRejected(err) {
					return err
				}
				inv.Log.Warn("ai.sum_rich_rejected", "error", err.Error())
			}
		}
	}
	return inv.Reply(ctx, page)
}
