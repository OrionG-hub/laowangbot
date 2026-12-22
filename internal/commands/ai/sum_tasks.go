package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"github.com/robfig/cron/v3"

	"github.com/OrionG-hub/laowangbot/internal/bot"
	"github.com/OrionG-hub/laowangbot/internal/command"
	"github.com/OrionG-hub/laowangbot/internal/commands/kit"
)

var (
	sumCronParser      = cron.NewParser(cron.SecondOptional | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
	sumIntervalPattern = regexp.MustCompile(`^(\d+)(m|h|d)$`)
	sumSimpleInterval  = regexp.MustCompile(`(?i)^\d+[mhd]$`)
	sumCronToken       = regexp.MustCompile(`^[\w*?,/\-#]+$`)
	sumDowToken        = regexp.MustCompile(`(?i)^(?:[0-9*?,/#-]+|(?:SUN|MON|TUE|WED|THU|FRI|SAT)(?:[-,/#](?:SUN|MON|TUE|WED|THU|FRI|SAT|[0-7*]))*)$`)
	sumDigits          = regexp.MustCompile(`\d+`)
	sumQuotedToken     = regexp.MustCompile(`"([^"\\]*(?:\\.[^"\\]*)*)"|'([^'\\]*(?:\\.[^'\\]*)*)'|(\S+)`)
	sumEscapedQuote    = regexp.MustCompile(`\\(["'])`)
	sumInviteLink      = regexp.MustCompile(`(?i)^(?:https?://)?t\.me/(?:\+|joinchat/)([A-Za-z0-9_-]+)`)
	sumPrivateLink     = regexp.MustCompile(`(?i)^(?:https?://)?t\.me/c/(\d+)`)
	sumPublicLink      = regexp.MustCompile(`(?i)^(?:https?://)?t\.me/([A-Za-z0-9_]+)`)
	sumNumericID       = regexp.MustCompile(`^-?\d+$`)
)

func (s *Service) runSummaryJob(ctx context.Context, client *bot.Client) {
	s.sumMu.Lock()
	s.sumClient = client
	s.sumJobCtx = ctx
	if s.sumEntries == nil {
		s.sumEntries = map[string]cron.EntryID{}
	}
	if s.sumRunning == nil {
		s.sumRunning = map[string]bool{}
	}
	s.sumMu.Unlock()

	cfg, err := s.read()
	if err != nil {
		if s.a != nil && s.a.Logger != nil {
			s.a.Logger.Error("ai.sum_load_failed", slog.String("error", err.Error()))
		}
		return
	}
	for _, task := range cfg.Summary.Tasks {
		if err := s.sumRegisterTask(task); err != nil {
			if s.a != nil && s.a.Logger != nil {
				s.a.Logger.Error("ai.sum_register_failed", slog.String("task", task.ID), slog.String("cron", task.Cron), slog.String("error", err.Error()))
			}
		}
	}
	if s.cron != nil {
		s.cron.Start()
		<-ctx.Done()
		s.cron.Stop()
	}
}

func sumIntervalCron(interval string) (string, error) {
	if fields := strings.Fields(interval); len(fields) == 5 || len(fields) == 6 {
		spec := strings.Join(fields, " ")
		if _, err := sumCronParser.Parse(spec); err != nil {
			return "", kit.Fail("定时表达式无效")
		}
		return spec, nil
	}
	match := sumIntervalPattern.FindStringSubmatch(strings.ToLower(interval))
	if match == nil {
		return "", kit.Fail("间隔格式示例：30m、2h、1d，或五、六字段的 Cron")
	}
	value, err := strconv.Atoi(match[1])
	if err != nil || value <= 0 {
		return "", kit.Fail("间隔必须为正整数")
	}
	switch match[2] {
	case "m":
		if value > 59 || 60%value != 0 {
			return "", kit.Fail("分钟间隔须为 1-59 且能整除 60")
		}
		return fmt.Sprintf("*/%d * * * *", value), nil
	case "h":
		if value > 23 || 24%value != 0 {
			return "", kit.Fail("小时间隔须为 1-23 且能整除 24")
		}
		return fmt.Sprintf("0 */%d * * *", value), nil
	}
	if value != 1 {
		return "", kit.Fail("当前按天间隔仅支持 1d")
	}
	return "0 0 * * *", nil
}

func sumNextRun(spec string, now time.Time) (time.Time, bool) {
	schedule, err := sumCronParser.Parse(spec)
	if err != nil {
		return time.Time{}, false
	}
	return schedule.Next(now), true
}

func sumParseTime(value string) (time.Time, bool) {
	if parsed, err := time.Parse(time.RFC3339, value); err == nil {
		return parsed, true
	}
	if millis, err := strconv.ParseInt(value, 10, 64); err == nil && millis > 0 {
		return time.UnixMilli(millis), true
	}
	return time.Time{}, false
}

func sumFormatTime(value time.Time) string { return value.In(time.Local).Format("2006-01-02 15:04") }

func sumAddArguments(inv *command.Invocation) []string {
	line, _, _ := strings.Cut(inv.Text, "\n")
	line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), inv.Prefix))
	var values []string
	for _, match := range sumQuotedToken.FindAllStringSubmatch(line, -1) {
		value := match[3]
		if match[1] != "" || strings.HasPrefix(match[0], "\"") {
			value = match[1]
		} else if match[2] != "" || strings.HasPrefix(match[0], "'") {
			value = match[2]
		}
		values = append(values, sumEscapedQuote.ReplaceAllString(value, "$1"))
	}
	// 命令形式：ai sum add ...
	if len(values) >= 3 && strings.EqualFold(values[1], "sum") && strings.EqualFold(values[2], "add") {
		return values[3:]
	}
	if len(inv.Args) > 2 {
		return inv.Args[2:]
	}
	return nil
}

func sumCronLike(value string) bool {
	return !strings.HasPrefix(value, "--") && sumCronToken.MatchString(value)
}

func sumDayOfWeek(value string) bool {
	if !sumDowToken.MatchString(value) {
		return false
	}
	for _, number := range sumDigits.FindAllString(value, -1) {
		if parsed, _ := strconv.Atoi(number); parsed > 7 {
			return false
		}
	}
	return true
}

func sumAllCron(values []string) bool {
	for _, value := range values {
		if !sumCronLike(value) {
			return false
		}
	}
	return true
}

func sumAddSyntax(args []string) (target, interval string, rest []string) {
	if len(args) == 0 {
		return "", "", nil
	}
	target = args[0]
	first := ""
	if len(args) > 1 {
		first = args[1]
	}
	if sumSimpleInterval.MatchString(first) || strings.Contains(first, " ") {
		return target, first, args[min(2, len(args)):]
	}
	if len(args) >= 7 {
		six := args[1:7]
		if sumAllCron(six[:5]) && sumDayOfWeek(six[5]) {
			return target, strings.Join(six, " "), args[7:]
		}
	}
	if len(args) >= 6 && sumAllCron(args[1:6]) {
		return target, strings.Join(args[1:6], " "), args[6:]
	}
	return target, first, args[min(2, len(args)):]
}

type sumAddOptions struct {
	count     int
	timeRange int
	provider  string
	spoiler   *bool
	remark    string
}

func sumParseAddOptions(rest []string) (sumAddOptions, error) {
	options := sumAddOptions{count: 100}
	var remark []string
	for index := 0; index < len(rest); index++ {
		value := rest[index]
		switch {
		case value == "--time" || value == "--provider" || value == "-m":
			if index+1 >= len(rest) || rest[index+1] == "" {
				return options, kit.Fail("请提供 " + value + " 的值")
			}
			index++
			if value == "--provider" || value == "-m" {
				options.provider = rest[index]
				continue
			}
			hours, err := strconv.Atoi(rest[index])
			if err != nil || hours <= 0 || hours > 720 {
				return options, kit.Fail("时间范围须为 1-720 小时")
			}
			options.timeRange = hours
		case value == "--spoiler" || value == "--no-spoiler":
			enabled := value == "--spoiler"
			options.spoiler = &enabled
		case sumDigitsOnly.MatchString(value):
			n, err := strconv.Atoi(value)
			if err != nil || n <= 0 {
				return options, kit.Fail("消息数量必须为正整数")
			}
			options.count = n
		default:
			remark = append(remark, value)
		}
	}
	options.remark = strings.Join(remark, " ")
	return options, nil
}

func sumTargetKind(target string) (normalized string, invite bool) {
	switch {
	case strings.EqualFold(target, "here"):
		return "here", false
	case sumNumericID.MatchString(target):
		return target, false
	}
	if match := sumInviteLink.FindStringSubmatch(target); match != nil {
		return match[1], true
	}
	if match := sumPrivateLink.FindStringSubmatch(target); match != nil {
		return "-100" + match[1], false
	}
	if match := sumPublicLink.FindStringSubmatch(target); match != nil {
		return "@" + match[1], false
	}
	return "@" + strings.TrimPrefix(target, "@"), false
}

func chatIDOf(chat tg.ChatClass) (string, string, string) {
	switch value := chat.(type) {
	case *tg.Channel:
		return "-100" + strconv.FormatInt(value.ID, 10), value.Title, value.Username
	case *tg.Chat:
		return "-" + strconv.FormatInt(value.ID, 10), value.Title, ""
	}
	return "", "", ""
}

func joinInvite(ctx context.Context, client *bot.Client, hash string) (tg.ChatClass, error) {
	invite, err := client.API().MessagesCheckChatInvite(ctx, hash)
	if err != nil {
		return nil, kit.Fail("无法处理邀请链接：" + command.Brief(err))
	}
	switch value := invite.(type) {
	case *tg.ChatInviteAlready:
		client.Peers().RememberChats([]tg.ChatClass{value.Chat})
		return value.Chat, nil
	case *tg.ChatInvite, *tg.ChatInvitePeek:
		result, err := client.API().MessagesImportChatInvite(ctx, hash)
		if err != nil {
			if tgerr.Is(err, "INVITE_REQUEST_SENT") {
				return nil, kit.Fail("已提交入群申请，通过后再添加任务")
			}
			return nil, kit.Fail("加入群组失败：" + command.Brief(err))
		}
		var chats []tg.ChatClass
		if joined, ok := result.(*tg.MessagesChatInviteJoinResultOk); ok {
			switch updates := joined.Updates.(type) {
			case *tg.Updates:
				chats = updates.Chats
			case *tg.UpdatesCombined:
				chats = updates.Chats
			}
		}
		if len(chats) == 0 {
			return nil, kit.Fail("加入群组后未拿到群组信息")
		}
		client.Peers().RememberChats(chats)
		return chats[0], nil
	}
	return nil, kit.Fail("无法处理邀请链接")
}

func (s *Service) sumResolveChat(ctx context.Context, inv *command.Invocation, target string) (string, string, error) {
	client := inv.Client
	normalized, invite := sumTargetKind(target)
	if invite {
		chat, err := joinInvite(ctx, client, normalized)
		if err != nil {
			return "", "", err
		}
		chatID, title, username := chatIDOf(chat)
		if chatID == "" {
			return "", "", kit.Fail("邀请链接指向的不是群组")
		}
		if username != "" {
			chatID = "@" + username
		}
		return chatID, sumDisplay(title, username), nil
	}
	chatID := normalized
	if normalized == "here" {
		chatID = inv.Message.ChatID
	}
	input, err := client.ResolveTarget(ctx, chatID)
	if err != nil {
		return "", "", kit.Fail("无法获取群组信息：" + command.Brief(err))
	}
	title, username := chatTitle(client, peerOfInput(input, client.SelfID()))
	return chatID, sumDisplay(title, username), nil
}

func sumDisplay(title, username string) string {
	display := strings.TrimSpace(title)
	if username != "" {
		display = strings.TrimSpace(display + " @" + username)
	}
	return display
}

func sumPushTarget(cfg aiConfig, task aiSummaryTask) string {
	switch {
	case task.PushTarget != "":
		return task.PushTarget
	case cfg.Summary.DefaultPushTarget != "":
		return cfg.Summary.DefaultPushTarget
	}
	return "me"
}

func (s *Service) sumPush(ctx context.Context, client *bot.Client, task aiSummaryTask) error {
	html, err := s.summarize(ctx, client, sumJob{
		chatID:    task.ChatID,
		count:     task.MessageCount,
		timeRange: task.TimeRange,
		provider:  task.AIProvider,
		prompt:    task.AIPrompt,
		spoiler:   task.UseSpoiler,
	})
	if err != nil {
		return err
	}
	cfg, err := s.read()
	if err != nil {
		return err
	}
	target := sumPushTarget(cfg, task)
	peer, err := client.ResolveTarget(ctx, target)
	if err != nil {
		return kit.Fail("无法定位推送目标：" + target)
	}
	for _, page := range command.HTMLPages(html, 3800) {
		if err := s.sendSumPage(ctx, client, peer, page, bot.SendOptions{LinkPreview: cfg.Summary.LinkPreview}); err != nil {
			return err
		}
	}
	return nil
}

func sumErrorText(err error) string {
	if text, ok := kit.IsUserError(err); ok {
		return text
	}
	return command.Brief(err)
}

func sumDeleteTaskSlice(tasks []aiSummaryTask, id string) []aiSummaryTask {
	kept := tasks[:0:0]
	for _, task := range tasks {
		if task.ID != id {
			kept = append(kept, task)
		}
	}
	return kept
}

func sumTaskIndex(cfg aiConfig, id string) int {
	for index := range cfg.Summary.Tasks {
		if cfg.Summary.Tasks[index].ID == id {
			return index
		}
	}
	return -1
}

func (s *Service) sumAdd(ctx context.Context, inv *command.Invocation) error {
	target, interval, rest := sumAddSyntax(sumAddArguments(inv))
	options, err := sumParseAddOptions(rest)
	if err != nil {
		return err
	}
	if target == "" || interval == "" || options.count <= 0 {
		return kit.Fail("用法：ai sum add here|群组 2h 100")
	}
	spec, err := sumIntervalCron(interval)
	if err != nil {
		return err
	}
	cfg, err := s.read()
	if err != nil {
		return err
	}
	if options.provider != "" {
		resolved, ok := cfg.resolveTagOrIndex(options.provider)
		if !ok {
			return kit.Fail("未找到 AI 配置：" + options.provider)
		}
		options.provider = resolved
	}
	chatID, display, err := s.sumResolveChat(ctx, inv, target)
	if err != nil {
		return err
	}
	spoiler := cfg.Summary.DefaultSpoiler
	if options.spoiler != nil {
		spoiler = *options.spoiler
	}
	var task aiSummaryTask
	var previous json.Number
	if err := s.update(func(c *aiConfig) error {
		previous = c.Summary.Seq
		last, _ := strconv.ParseInt(string(c.Summary.Seq), 10, 64)
		id := strconv.FormatInt(last+1, 10)
		task = aiSummaryTask{
			ID:           id,
			Cron:         spec,
			ChatID:       chatID,
			ChatDisplay:  display,
			Interval:     interval,
			MessageCount: options.count,
			TimeRange:    options.timeRange,
			PushTarget:   c.Summary.DefaultPushTarget,
			AIProvider:   options.provider,
			UseSpoiler:   spoiler,
			CreatedAt:    time.Now().UTC().Format(time.RFC3339),
			Remark:       options.remark,
		}
		c.Summary.Seq = json.Number(id)
		c.Summary.Tasks = append(c.Summary.Tasks, task)
		return nil
	}); err != nil {
		return err
	}
	if err := s.sumRegisterTask(task); err != nil {
		_ = s.update(func(c *aiConfig) error {
			c.Summary.Tasks = sumDeleteTaskSlice(c.Summary.Tasks, task.ID)
			c.Summary.Seq = previous
			return nil
		})
		return err
	}
	lines := []string{
		"✅ 已创建摘要任务 " + command.Code(task.ID),
		"群组：" + command.Escape(kit.OrDefault(display, chatID)),
		"间隔：" + command.Code(interval),
	}
	if task.TimeRange > 0 {
		lines = append(lines, fmt.Sprintf("时间范围：过去 %d 小时（最多 %d 条）", task.TimeRange, task.MessageCount))
	} else {
		lines = append(lines, fmt.Sprintf("消息数：%d", task.MessageCount))
	}
	if task.AIProvider != "" {
		lines = append(lines, "AI 配置："+command.Code(task.AIProvider))
	}
	if task.UseSpoiler {
		lines = append(lines, "折叠：是")
	}
	lines = append(lines, "推送："+command.Code(sumPushTarget(cfg, task)))
	if task.Remark != "" {
		lines = append(lines, "备注："+command.Escape(task.Remark))
	}
	if next, ok := sumNextRun(spec, time.Now()); ok {
		lines = append(lines, "下次执行："+sumFormatTime(next))
	}
	return inv.Edit(ctx, strings.Join(lines, "\n"))
}

func (s *Service) sumRegisterTask(task aiSummaryTask) error {
	if task.Disabled || s.cron == nil {
		return nil
	}
	s.sumMu.Lock()
	defer s.sumMu.Unlock()
	if s.sumEntries == nil {
		s.sumEntries = map[string]cron.EntryID{}
	}
	if _, exists := s.sumEntries[task.ID]; exists {
		return nil
	}
	id := task.ID
	entry, err := s.cron.AddFunc(task.Cron, func() { s.sumFireTask(id) })
	if err != nil {
		return kit.Fail("定时表达式无效")
	}
	s.sumEntries[id] = entry
	return nil
}

func (s *Service) sumUnregisterTask(id string) {
	if s.cron == nil {
		return
	}
	s.sumMu.Lock()
	defer s.sumMu.Unlock()
	if entry, ok := s.sumEntries[id]; ok {
		s.cron.Remove(entry)
		delete(s.sumEntries, id)
	}
}

func (s *Service) sumFireTask(id string) {
	s.sumMu.Lock()
	client := s.sumClient
	parent := s.sumJobCtx
	if s.sumRunning == nil {
		s.sumRunning = map[string]bool{}
	}
	if s.sumRunning[id] || client == nil {
		s.sumMu.Unlock()
		return
	}
	s.sumRunning[id] = true
	s.sumMu.Unlock()
	defer func() {
		s.sumMu.Lock()
		delete(s.sumRunning, id)
		s.sumMu.Unlock()
	}()

	cfg, err := s.read()
	if err != nil {
		return
	}
	idx := sumTaskIndex(cfg, id)
	if idx < 0 || cfg.Summary.Tasks[idx].Disabled {
		return
	}
	task := cfg.Summary.Tasks[idx]
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Minute)
	defer cancel()
	err = s.sumPush(ctx, client, task)
	target := sumPushTarget(cfg, task)
	_ = s.update(func(c *aiConfig) error {
		for index := range c.Summary.Tasks {
			if c.Summary.Tasks[index].ID != id {
				continue
			}
			c.Summary.Tasks[index].LastRunAt = time.Now().UTC().Format(time.RFC3339)
			if err != nil {
				c.Summary.Tasks[index].LastError = sumErrorText(err)
			} else {
				c.Summary.Tasks[index].LastResult = "总结完成，已推送到 " + target
				c.Summary.Tasks[index].LastError = ""
			}
		}
		return nil
	})
	if err != nil && s.a != nil && s.a.Logger != nil {
		s.a.Logger.Error("ai.sum_scheduled_failed", "task", id, "error", err.Error())
	}
}

func (s *Service) sumList(ctx context.Context, inv *command.Invocation) error {
	cfg, err := s.read()
	if err != nil {
		return err
	}
	if len(cfg.Summary.Tasks) == 0 {
		return inv.Edit(ctx, "<b>摘要任务</b>\n暂无定时任务")
	}
	tasks := append([]aiSummaryTask(nil), cfg.Summary.Tasks...)
	sort.SliceStable(tasks, func(a, b int) bool {
		left, _ := strconv.Atoi(tasks[a].ID)
		right, _ := strconv.Atoi(tasks[b].ID)
		return left < right
	})
	now := time.Now()
	blocks := []string{"📋 <b>摘要任务</b>"}
	for _, task := range tasks {
		lines := []string{command.Code(task.ID) + " • " + command.Escape(kit.OrDefault(task.Remark, kit.OrDefault(task.ChatDisplay, task.ChatID)))}
		lines = append(lines, "群组："+command.Escape(kit.OrDefault(task.ChatDisplay, task.ChatID)), "间隔："+command.Code(task.Interval))
		if task.TimeRange > 0 {
			lines = append(lines, fmt.Sprintf("时间范围：过去 %d 小时", task.TimeRange))
		} else {
			lines = append(lines, fmt.Sprintf("消息数：%d", task.MessageCount))
		}
		switch {
		case task.AIProvider != "":
			lines = append(lines, "AI 配置："+command.Code(task.AIProvider))
		case cfg.Summary.DefaultTag != "":
			lines = append(lines, "AI 配置：默认（"+command.Escape(cfg.Summary.DefaultTag)+"）")
		default:
			lines = append(lines, "AI 配置：默认（ai 聊天模型）")
		}
		if task.AIPrompt != "" {
			lines = append(lines, "提示词："+command.Escape(kit.TruncateRunes(task.AIPrompt, 30)))
		}
		if task.UseSpoiler {
			lines = append(lines, "折叠：是")
		}
		lines = append(lines, "推送："+command.Code(sumPushTarget(cfg, task)))
		switch next, ok := sumNextRun(task.Cron, now); {
		case task.Disabled:
			lines = append(lines, "状态：⏹ 已停用")
		case !ok:
			lines = append(lines, "状态：定时表达式无效")
		default:
			lines = append(lines, "下次："+sumFormatTime(next))
		}
		if task.LastRunAt != "" {
			if last, ok := sumParseTime(task.LastRunAt); ok {
				lines = append(lines, "上次："+sumFormatTime(last))
			}
		}
		if task.LastResult != "" {
			lines = append(lines, "结果："+command.Escape(task.LastResult))
		}
		if task.LastError != "" {
			lines = append(lines, "错误："+command.Escape(task.LastError))
		}
		blocks = append(blocks, strings.Join(lines, "\n"))
	}
	return kit.SendPages(ctx, inv, command.HTMLPages(strings.Join(blocks, "\n\n"), 3800))
}

func (s *Service) sumRunNow(ctx context.Context, inv *command.Invocation) error {
	cfg, err := s.read()
	if err != nil {
		return err
	}
	index := sumTaskIndex(cfg, inv.Arg(2))
	if index < 0 {
		return kit.Fail("摘要任务不存在")
	}
	task := cfg.Summary.Tasks[index]
	s.sumMu.Lock()
	if s.sumRunning == nil {
		s.sumRunning = map[string]bool{}
	}
	if s.sumRunning[task.ID] {
		s.sumMu.Unlock()
		return kit.Fail("该任务正在执行，请稍后再试")
	}
	s.sumRunning[task.ID] = true
	s.sumMu.Unlock()
	defer func() {
		s.sumMu.Lock()
		delete(s.sumRunning, task.ID)
		s.sumMu.Unlock()
	}()
	if err := inv.EditText(ctx, aiWorkingText); err != nil {
		return err
	}
	if err := s.sumPush(ctx, inv.Client, task); err != nil {
		return err
	}
	return inv.EditText(ctx, "✅ 摘要已推送到 "+sumPushTarget(cfg, task))
}

func (s *Service) sumToggle(ctx context.Context, inv *command.Invocation, sub string) error {
	id := inv.Arg(2)
	cfg, err := s.read()
	if err != nil {
		return err
	}
	index := sumTaskIndex(cfg, id)
	if index < 0 {
		return kit.Fail("摘要任务不存在")
	}
	task := cfg.Summary.Tasks[index]
	if sub != "enable" {
		s.sumUnregisterTask(id)
	}
	if err := s.update(func(c *aiConfig) error {
		for index := range c.Summary.Tasks {
			if c.Summary.Tasks[index].ID != id {
				continue
			}
			if sub == "del" || sub == "rm" {
				c.Summary.Tasks = append(c.Summary.Tasks[:index], c.Summary.Tasks[index+1:]...)
			} else {
				c.Summary.Tasks[index].Disabled = sub == "disable"
			}
			break
		}
		return nil
	}); err != nil {
		return err
	}
	if sub == "enable" {
		task.Disabled = false
		if err := s.sumRegisterTask(task); err != nil {
			return err
		}
	}
	return inv.EditText(ctx, "✅ 摘要任务已更新")
}

func (s *Service) sumEdit(ctx context.Context, inv *command.Invocation) error {
	id, property, value := inv.Arg(2), strings.ToLower(inv.Arg(3)), strings.TrimSpace(inv.Rest(4))
	if id == "" || property == "" {
		return kit.Fail("用法：ai sum edit ID spoiler on|off | provider [tag] | prompt [内容]")
	}
	cfg, err := s.read()
	if err != nil {
		return err
	}
	if sumTaskIndex(cfg, id) < 0 {
		return kit.Fail("摘要任务不存在")
	}
	var mutate func(task *aiSummaryTask)
	var message string
	switch property {
	case "spoiler":
		var enabled bool
		switch strings.ToLower(value) {
		case "":
			return kit.Fail("请提供值：on 或 off")
		case "on", "true", "1":
			enabled, message = true, "已启用任务 "+id+" 的折叠显示"
		case "off", "false", "0":
			message = "已关闭任务 " + id + " 的折叠显示"
		default:
			return kit.Fail("无效的值，请使用 on 或 off")
		}
		mutate = func(task *aiSummaryTask) { task.UseSpoiler = enabled }
	case "provider":
		if value != "" {
			resolved, ok := cfg.resolveTagOrIndex(value)
			if !ok {
				return kit.Fail("未找到 AI 配置：" + value)
			}
			value = resolved
			message = "已设置任务 " + id + " 的 AI 配置为 " + value
		} else {
			message = "已清空任务 " + id + " 的 AI 配置，将使用全局默认配置"
		}
		mutate = func(task *aiSummaryTask) { task.AIProvider = value }
	case "prompt":
		message = "已设置任务 " + id + " 的提示词"
		if value == "" {
			message = "已清空任务 " + id + " 的提示词，将使用全局默认提示词"
		}
		mutate = func(task *aiSummaryTask) { task.AIPrompt = value }
	default:
		return kit.Fail("未知属性：" + property + "，支持 spoiler、provider、prompt")
	}
	if err := s.update(func(c *aiConfig) error {
		index := sumTaskIndex(*c, id)
		if index < 0 {
			return kit.Fail("摘要任务不存在")
		}
		mutate(&c.Summary.Tasks[index])
		return nil
	}); err != nil {
		return err
	}
	return inv.EditText(ctx, "✅ "+message)
}

func (s *Service) sumReorder(ctx context.Context, inv *command.Invocation) error {
	cfg, err := s.read()
	if err != nil {
		return err
	}
	if len(cfg.Summary.Tasks) == 0 {
		return kit.Fail("暂无任务需要重排序")
	}
	for _, task := range cfg.Summary.Tasks {
		s.sumUnregisterTask(task.ID)
	}
	var mapping []string
	var tasks []aiSummaryTask
	if err := s.update(func(c *aiConfig) error {
		mapping = mapping[:0]
		for index := range c.Summary.Tasks {
			next := strconv.Itoa(index + 1)
			mapping = append(mapping, command.Escape(c.Summary.Tasks[index].ID)+" → "+next)
			c.Summary.Tasks[index].ID = next
		}
		c.Summary.Seq = json.Number(strconv.Itoa(len(c.Summary.Tasks)))
		tasks = append([]aiSummaryTask(nil), c.Summary.Tasks...)
		return nil
	}); err != nil {
		return err
	}
	for _, task := range tasks {
		if err := s.sumRegisterTask(task); err != nil {
			inv.Log.Warn("ai.sum_register_failed", "task", task.ID, "error", err.Error())
		}
	}
	return inv.Edit(ctx, fmt.Sprintf("✅ 已重新排序 %d 个任务\n\n%s", len(tasks), strings.Join(mapping, ", ")))
}
