package pmcaptcha

import (
	"context"
	"errors"
	"fmt"
	api "github.com/OrionG-hub/laowangbot/pkg/pluginapi"
	"html"
	"slices"
	"strconv"
	"strings"
	"time"
)

const Help = "PMCaptcha · 私聊验证（主命令 pmcaptcha；默认别名 pmc，可通过 alias 修改）\n默认关闭；开启后陌生私聊归档并静音，验证码需另行开启。"

// HelpText renders ai-style compact help: one expandable blockquote,
// one line per command. Section "" is the full page; a named section
// shows only that group.
func HelpText(prefix, section string) string {
	p := html.EscapeString(prefix)
	groups := []struct {
		key, title string
		lines      []string
	}{
		{"basic", "⚙️ 启停与状态", []string{
			"pmc on|off</code> - 启用/停用私聊验证（停用取消待验证，保留配置）",
			"pmc status</code> - 查看完整配置和统计",
			"pmc folders</code> - 查看分组与自动规则",
			"pmc fixfolder</code> - 清除通过分组的联系人/非联系人自动规则",
		}},
		{"captcha", "🔢 验证码", []string{
			"pmc captcha on|off</code> - 开启/关闭验证码发送",
			"pmc captcha math|text|img_digit|img_mixed</code> - 四则运算/文字问答/数字图片/混合图片",
		}},
		{"set", "🛠️ 规则设置", []string{
			"pmc set time <秒></code> - 验证时限，0 不限",
			"pmc set tries <次数></code> - 尝试上限，0 不限",
			"pmc set keyword <文本></code> - 文字模式答案；省略文本清除",
			"pmc set prompt <文本></code> - 自定义提示，支持 {question}/{keyword}",
			"pmc set fail block report</code> - 失败动作多选：block/delete/report/mute/archive/none（delete 双方撤回；始终静音归档）",
			"pmc set pass unmute unarchive wl</code> - 通过动作多选：unmute/unarchive/wl/add_folder/none",
			"pmc set folder <ID></code> - 通过分组，0 不启用、1 归档、>=2 自定义",
			"pmc set initiative on|off</code> - 主动会话放行",
			"pmc set initiative-failed on|off</code> - 失败后主动发消息是否放行（默认关）",
			"pmc set history <N></code> - 历史消息阈值，<=0 禁用",
			"pmc set groups <N></code> - 共同群阈值，-1 禁用、0 全部满足",
			"pmc set wl-words <词…></code> - 白词，空格分隔，none 清空",
			"pmc set bl-words <词…></code> - 黑词，空格分隔，none 清空",
			"pmc set premium allow|ban|only|none</code> - Premium 策略",
		}},
		{"ai", "🤖 AI 广告识别", []string{
			"pmc ai</code> - 查看状态（验证通过后前 N 条文本消息过 AI，明显广告删消息并清零计数；白名单免查，AI 出错放行）",
			"pmc ai set <接口地址> <Key> <模型></code> - OpenAI 兼容接口，地址填到 /v1 或裸域名均可",
			"pmc ai on|off</code> - 开启/关闭（需先 set）",
			"pmc ai count <N></code> - 检测前 N 条，默认 5",
			"pmc ai threshold <0-1></code> - 拦截置信度阈值，默认 0.7",
			"pmc ai action delete|fail</code> - 只删消息（默认）/删并按失败动作处理",
			"pmc ai test <文本></code> - 试一次 AI 判定，验证接口配置",
		}},
		{"wl", "✅ 白名单", []string{
			"pmc wl</code> - 查看白名单",
			"pmc wl add <ID/@user></code> - 加入白名单，支持回复消息",
			"pmc wl del <ID/@user></code> - 移出白名单及通过记录，支持回复",
			"pmc wl pass <ID/@user></code> - 手动通过并加入白名单，支持回复",
			"pmc wl del all</code> - 清空白名单",
			"pmc wl cleanbots</code> - 清理白名单机器人",
		}},
		{"record", "📋 验证记录", []string{
			"pmc record verified|failed</code> - 查看通过/失败记录",
			"pmc record del verified|failed <ID|all></code> - 删除记录",
		}},
	}
	var b strings.Builder
	b.WriteString("<blockquote expandable><b>🛡️ 私聊验证 PMCaptcha</b>\n默认关闭；开启后陌生私聊归档并静音，验证码需另行开启。")
	for _, g := range groups {
		if section != "" && section != g.key {
			continue
		}
		b.WriteString("\n\n<b>" + g.title + ":</b>")
		for _, l := range g.lines {
			cmd, desc, _ := strings.Cut(l, "</code> - ")
			b.WriteString("\n• <code>" + p + html.EscapeString(cmd) + "</code> - " + html.EscapeString(desc))
		}
	}
	b.WriteString("</blockquote>")
	if section == "" || section == "ai" {
		b.WriteString("\n\n<b>密钥配置：</b>涉及 API Key 的命令请在收藏夹中执行。")
	}
	return b.String()
}
func (p *Plugin) command(ctx context.Context, a []string, ev api.Event) (string, error) {
	if len(a) == 0 {
		return HelpText(".", ""), nil
	}
	cmd := strings.ToLower(a[0])
	arg := func(i int) string {
		if i < len(a) {
			return a[i]
		}
		return ""
	}
	switch cmd {
	case "h", "help", "?":
		return HelpText(".", arg(1)), nil
	case "status":
		c := p.config
		return fmt.Sprintf("PMCaptcha 5.1.2 Merged (Go)\n\n基础：插件=%t，验证码=%t，模式=%s\n超时=%d 秒，最大次数=%d（0 不限）\n关键词=%s\n自定义提示=%s\n\n失败动作：归档、静音；附加=%s\n通过动作=%s，通过分组=%d\n\n自动规则（按顺序）：\n主动会话=%t，失败后主动放行=%t\n历史阈值=%d（<=0 禁用）\n共同群阈值=%d（-1 禁用、0 全部满足）\n白词=%s\n黑词=%s\nPremium=%s\n\nAI 广告识别=%t，接口=%s，模型=%s\n检测前 %d 条，阈值=%.2f，动作=%s，已拦截=%d\n\n白名单=%d，通过记录=%d，失败记录=%d，待验证=%d", c.Enabled, c.Captcha, c.Mode, c.Timeout, c.Tries, c.Keyword, c.Prompt, strings.Join(c.Fail, "、"), strings.Join(c.Pass, "、"), c.Folder, c.Initiative, c.InitiativeFailed, c.History, c.Groups, strings.Join(c.WLWords, "、"), strings.Join(c.BLWords, "、"), c.Premium, c.AIEnabled, c.AIEndpoint, c.AIModel, c.AICount, c.AIThreshold, c.AIAction, p.data.AIBlocked, len(p.data.Whitelist), len(p.data.Verified), len(p.data.Failed), len(p.states)), nil
	case "on", "off":
		c := p.config
		c.Enabled = cmd == "on"
		if e := p.saveConfig(c); e != nil {
			return "", e
		}
		if e := p.refresh(ctx); e != nil {
			return "", fmt.Errorf("配置已保存，待验证更新失败: %w", e)
		}
		return "插件已" + map[bool]string{true: "启用", false: "禁用"}[c.Enabled] + "，验证码配置保留。", nil
	case "captcha":
		sub := strings.ToLower(arg(1))
		if sub == "mode" {
			sub = strings.ToLower(arg(2))
		}
		if sub == "" {
			return fmt.Sprintf("验证码开启=%t，模式=%s\n%s", p.config.Captcha, p.config.Mode, HelpText(".", "captcha")), nil
		}
		c := p.config
		if sub == "on" || sub == "off" {
			c.Captcha = sub == "on"
		} else {
			c.Mode = sub
		}
		if e := p.saveConfig(c); e != nil {
			return "", e
		}
		if e := p.refresh(ctx); e != nil {
			return "", fmt.Errorf("配置已保存，待验证更新失败: %w", e)
		}
		return "验证码配置已保存（已发送题目保留原答案）。", nil
	case "set":
		return p.set(ctx, a[1:])
	case "ai":
		return p.aiCommand(ctx, a[1:])
	case "folders":
		r, e := p.call(ctx, api.Call{Method: "folders"})
		if e != nil {
			return "", e
		}
		rows := []string{"【Telegram 分组】", "ID 1 为系统归档；以下命令设置验证通过后的分组。"}
		for _, f := range r.Folders {
			rows = append(rows, fmt.Sprintf("\n【%s · ID %d】\n联系人：%t；非联系人：%t\n群组：%t；频道：%t；机器人：%t\n排除静音：%t；排除归档：%t\n手动包含：%d；手动排除：%d", f.Title, f.ID, f.Contacts, f.NonContacts, f.Groups, f.Broadcasts, f.Bots, f.ExcludeMuted, f.ExcludeArchived, f.IncludeCount, f.ExcludeCount), fmt.Sprintf(".pmcaptcha set folder %d", f.ID))
		}
		if len(r.Folders) == 0 {
			rows = append(rows, "暂无自定义分组")
		}
		return strings.Join(rows, "\n"), nil
	case "fixfolder":
		if p.config.Folder <= 1 {
			return "", errors.New("请先 set folder 设置 >=2 的自定义分组")
		}
		if e := p.action(ctx, 0, "folder_normalize"); e != nil {
			return "", e
		}
		p.normalized = true
		return "已清除通过分组的联系人/非联系人自动规则，其余规则和成员保留。", nil
	case "wl", "whitelist":
		return p.whitelist(ctx, a[1:], ev)
	case "add", "del", "pass", "cleanbots":
		return p.whitelist(ctx, a, ev)
	case "record", "records":
		return p.records(ctx, a[1:])
	default:
		return "", fmt.Errorf("未知命令 %s；使用 pmc h", cmd)
	}
}
func (p *Plugin) set(ctx context.Context, a []string) (string, error) {
	if len(a) == 0 {
		return HelpText(".", "set"), nil
	}
	key := strings.ReplaceAll(strings.ToLower(a[0]), "_", "-")
	v := strings.Join(a[1:], " ")
	c := p.config
	switch key {
	case "time", "timeout", "tries", "folder", "history", "groups":
		n, e := strconv.Atoi(v)
		if e != nil {
			return "", errors.New("参数须为整数")
		}
		switch key {
		case "time", "timeout":
			c.Timeout = n
		case "tries":
			c.Tries = n
		case "folder":
			c.Folder = n
		case "history":
			c.History = n
		case "groups":
			c.Groups = n
		}
	case "keyword":
		c.Keyword = v
	case "prompt":
		c.Prompt = v
	case "initiative", "initiative-failed":
		if v != "on" && v != "off" {
			return "", errors.New("请使用 on/off")
		}
		if key == "initiative" {
			c.Initiative = v == "on"
		} else {
			c.InitiativeFailed = v == "on"
		}
	case "premium":
		c.Premium = strings.ToLower(v)
	case "wl-words", "bl-words":
		if v == "" {
			if key == "wl-words" {
				return strings.Join(c.WLWords, " "), nil
			}
			return strings.Join(c.BLWords, " "), nil
		}
		words := slices.Clone(a[1:])
		if contains(words, "none") {
			words = []string{}
		}
		if key == "wl-words" {
			c.WLWords = words
		} else {
			c.BLWords = words
		}
	case "fail", "pass":
		if v == "" {
			return HelpText(".", "set"), nil
		}
		aliases := map[string]string{"屏蔽": "block", "删除": "delete", "举报": "report", "静音": "mute", "归档": "archive", "取消静音": "unmute", "取消归档": "unarchive", "白名单": "wl", "加入分组": "add_folder", "分组": "add_folder", "无": "none"}
		var actions []string
		for _, s := range a[1:] {
			s = strings.ToLower(s)
			if x, ok := aliases[s]; ok {
				s = x
			}
			if s == "none" {
				actions = []string{}
				break
			}
			if s == "kick" || s == "ban" || s == "踢出" || s == "封禁" {
				return "", errors.New("kick/ban 在私聊无效，请使用 block")
			}
			if !contains(actions, s) {
				actions = append(actions, s)
			}
		}
		if key == "fail" {
			c.Fail = actions
		} else {
			c.Pass = actions
		}
	case "ext-timeout", "exttimeout":
		return "", errors.New("ext-timeout 已移除，请使用 set time")
	default:
		return "", fmt.Errorf("未知或已移除参数 %s；使用 pmc h set", key)
	}
	if e := p.saveConfig(c); e != nil {
		return "", e
	}
	p.normalized = false
	if e := p.refresh(ctx); e != nil {
		return "", fmt.Errorf("配置已保存，待验证更新失败: %w", e)
	}
	return "配置已保存；待验证提示已刷新。", nil
}
func (p *Plugin) target(ctx context.Context, arg string, ev api.Event) (int64, error) {
	if ev.ReplyToID > 0 {
		r, e := p.call(ctx, api.Call{Method: "messages", Target: ev.ChatID, IDs: []int{ev.ReplyToID}})
		if e != nil {
			return 0, e
		}
		if len(r.Messages) > 0 {
			arg = r.Messages[0].SenderID
		}
	}
	id, e := strconv.ParseInt(arg, 10, 64)
	if e != nil {
		r, err := p.call(ctx, api.Call{Method: "resolve", Target: arg})
		if err != nil {
			return 0, err
		}
		if r.Entity == nil {
			return 0, errors.New("无法解析用户")
		}
		id, e = strconv.ParseInt(r.Entity.ID, 10, 64)
	}
	if e != nil || id <= 0 {
		return 0, errors.New("请提供有效用户 ID/@用户名或回复消息")
	}
	return id, nil
}
func (p *Plugin) whitelist(ctx context.Context, a []string, ev api.Event) (string, error) {
	if len(a) == 0 {
		var rows []string
		for _, id := range p.data.Whitelist {
			u, e := p.info(ctx, id)
			if e != nil {
				rows = append(rows, idText(id)+"（信息读取失败）\n.pmcaptcha wl del "+idText(id))
				continue
			}
			if !u.Entity.Bot {
				rows = append(rows, fmt.Sprintf("%s (%d)\n移出白名单：\n.pmcaptcha wl del %d", u.Entity.Name, id, id))
			}
		}
		return "白名单：\n" + strings.Join(rows, "\n"), nil
	}
	sub := a[0]
	arg := ""
	if len(a) > 1 {
		arg = a[1]
	}
	d := cloneData(p.data)
	if sub == "cleanbots" {
		kept := []int64{}
		n := 0
		for _, id := range d.Whitelist {
			u, e := p.info(ctx, id)
			if e != nil {
				return "", fmt.Errorf("清理未保存，读取 %d 失败: %w", id, e)
			}
			if u.Entity.Bot {
				n++
			} else {
				kept = append(kept, id)
			}
		}
		d.Whitelist = kept
		if e := p.saveData(d); e != nil {
			return "", e
		}
		return fmt.Sprintf("已移除 %d 个机器人", n), nil
	}
	if sub == "del" && arg == "all" {
		d.Whitelist = []int64{}
		if e := p.saveData(d); e != nil {
			return "", e
		}
		return "白名单已清空", nil
	}
	if sub != "add" && sub != "del" && sub != "pass" {
		return "", errors.New("使用 wl add/del/pass/cleanbots")
	}
	id, e := p.target(ctx, arg, ev)
	if e != nil {
		return "", e
	}
	if sub == "del" {
		d.Whitelist = slices.DeleteFunc(d.Whitelist, func(v int64) bool { return v == id })
		d.Verified = remove(d.Verified, id)
	} else {
		u, e := p.info(ctx, id)
		if e != nil {
			return "", e
		}
		if u.Entity.Bot || u.Entity.Self || id == 777000 {
			return "", errors.New("不能添加机器人、自身或官方服务号")
		}
		if !slices.Contains(d.Whitelist, id) {
			d.Whitelist = append(d.Whitelist, id)
		}
		d.Verified = remove(d.Verified, id)
		if sub == "pass" {
			d.Failed = remove(d.Failed, id)
			d.Verified = upsert(d.Verified, Record{ID: id, Name: u.Entity.Name, Username: u.Entity.Username, Time: time.Now().UTC().Format(time.RFC3339)})
		}
	}
	if e = p.saveData(d); e != nil {
		return "", e
	}
	if sub == "pass" || sub == "add" {
		s := p.states[id]
		delete(p.states, id)
		if e = p.cleanup(ctx, id, s); e != nil {
			return "", fmt.Errorf("白名单已保存，但清理验证消息失败: %w", e)
		}
	}
	return "白名单已更新", nil
}
func (p *Plugin) records(ctx context.Context, a []string) (string, error) {
	if len(a) == 0 {
		return fmt.Sprintf("通过 %d 人，失败 %d 人", len(p.data.Verified), len(p.data.Failed)), nil
	}
	d := cloneData(p.data)
	kind := a[0]
	if kind == "del" {
		if len(a) != 3 || (a[1] != "verified" && a[1] != "failed") {
			return "", errors.New("用法 record del verified/failed <ID>/all")
		}
		var rs []Record
		if a[1] == "verified" {
			rs = d.Verified
		} else {
			rs = d.Failed
		}
		if a[2] == "all" {
			rs = []Record{}
		} else {
			id, e := strconv.ParseInt(a[2], 10, 64)
			if e != nil || id <= 0 {
				return "", errors.New("无效用户 ID")
			}
			rs = remove(rs, id)
		}
		if a[1] == "verified" {
			d.Verified = rs
		} else {
			d.Failed = rs
		}
		if e := p.saveData(d); e != nil {
			return "", e
		}
		return "记录已删除", nil
	}
	var rs []Record
	switch kind {
	case "verified":
		rs = d.Verified
	case "failed":
		rs = d.Failed
	default:
		return "", errors.New("使用 record verified/failed")
	}
	var rows []string
	for _, r := range rs {
		if slices.Contains(d.Whitelist, r.ID) || (kind == "failed" && has(d.Verified, r.ID)) {
			continue
		}
		if u, e := p.info(ctx, r.ID); e == nil {
			if u.Entity.Bot {
				continue
			}
			r.Name = u.Entity.Name
		}
		rows = append(rows, fmt.Sprintf("%s (%d) @%s\n时间：%s\n原因：%s\n删除此记录：\n.pmcaptcha record del %s %d", r.Name, r.ID, r.Username, r.Time, r.Reason, kind, r.ID))
	}
	return map[string]string{"verified": "通过记录", "failed": "失败记录"}[kind] + "：\n" + strings.Join(rows, "\n\n"), nil
}

func (p *Plugin) aiCommand(ctx context.Context, a []string) (string, error) {
	c := p.config
	status := func() string {
		key := "未设置"
		if c.AIKey != "" {
			key = "已设置"
		}
		return fmt.Sprintf("AI 广告识别=%t\n接口=%s\nKey=%s，模型=%s\n检测前 %d 条，阈值=%.2f，动作=%s，已拦截=%d", c.AIEnabled, c.AIEndpoint, key, c.AIModel, c.AICount, c.AIThreshold, c.AIAction, p.data.AIBlocked)
	}
	if len(a) == 0 {
		return html.EscapeString(status()) + "\n\n" + HelpText(".", "ai"), nil
	}
	switch strings.ToLower(a[0]) {
	case "on", "off":
		if a[0] == "on" && (c.AIEndpoint == "" || c.AIKey == "" || c.AIModel == "") {
			return "", errors.New("请先 .pmc ai set <接口地址> <Key> <模型>")
		}
		c.AIEnabled = a[0] == "on"
	case "set":
		if len(a) != 4 {
			return "", errors.New("用法 ai set <接口地址> <Key> <模型>；带 Key 的指令只能发收藏夹")
		}
		c.AIEndpoint, c.AIKey, c.AIModel = a[1], a[2], a[3]
	case "count":
		n, e := strconv.Atoi(argAt(a, 1))
		if e != nil || n < 0 {
			return "", errors.New("count 须为非负整数")
		}
		c.AICount = n
	case "threshold":
		f, e := strconv.ParseFloat(argAt(a, 1), 64)
		if e != nil || f <= 0 || f > 1 {
			return "", errors.New("threshold 须为 0-1 之间的小数")
		}
		c.AIThreshold = f
	case "action":
		v := strings.ToLower(argAt(a, 1))
		if v != "delete" && v != "fail" {
			return "", errors.New("action 只能是 delete 或 fail")
		}
		c.AIAction = v
	case "test":
		text := strings.TrimSpace(strings.Join(a[1:], " "))
		if text == "" {
			return "", errors.New("用法 ai test <文本>")
		}
		if c.AIEndpoint == "" || c.AIKey == "" || c.AIModel == "" {
			return "", errors.New("请先 .pmc ai set <接口地址> <Key> <模型>")
		}
		ad, conf, reason, e := aiVerdict(ctx, c, text)
		if e != nil {
			return "", fmt.Errorf("AI 判定失败: %w", e)
		}
		return fmt.Sprintf("判定：广告=%t，置信度=%.2f，理由=%s（阈值 %.2f，%s）", ad, conf, reason, c.AIThreshold, map[bool]string{true: "会拦截", false: "会放行"}[ad && conf >= c.AIThreshold]), nil
	default:
		return "", errors.New("未知 ai 子命令；使用 pmc h ai")
	}
	if e := p.saveConfig(c); e != nil {
		return "", e
	}
	return "AI 广告识别配置已保存。\n" + status(), nil
}
func argAt(a []string, i int) string {
	if i < len(a) {
		return a[i]
	}
	return ""
}
