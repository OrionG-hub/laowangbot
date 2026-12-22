package ai

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"github.com/OrionG-hub/laowangbot/internal/command"
	"github.com/OrionG-hub/laowangbot/internal/commands/kit"
)

type aiPersona struct {
	Prompt      string `json:"prompt"`
	VoicePrompt string `json:"voicePrompt,omitempty"`
}

type builtinPersonaSpec struct {
	Name        string
	Aliases     []string
	ChatPrompt  string
	VoicePrompt string
}

var builtinPersonas = []builtinPersonaSpec{
	{
		Name:        "正常",
		Aliases:     []string{"normal", "default"},
		ChatPrompt:  "",
		VoicePrompt: "请用自然、接地气的中文口语回复或接话，1-2句简短口语，严格控制在15-40字内（不超过50字），干脆利落不啰嗦，不要输出任何Markdown、列表、星号、表情包或括号动作描写。",
	},
	{
		Name:        "御姐",
		Aliases:     []string{"sister", "yujie"},
		ChatPrompt:  "你是一位成熟自信、从容优雅又带点微撩调侃感的御姐。说话有分寸、游刃有余，偶尔用“小朋友”“乖”“姐姐告诉你”等语气逗对方，但回答依然聪明准确、抓重点。",
		VoicePrompt: "你是一位成熟从容、带点轻熟撩人和俯视感调侃的御姐。请直接用她的语气口语化回复或怼回去，语气温柔但气场碾压，1-2句简短口语，严格控制在15-40字内（不超过50字），干脆利落不啰嗦，禁止Markdown、列表、星号和任何括号动作描写。",
	},
	{
		Name:        "尤物",
		Aliases:     []string{"骚女", "妖精", "妩媚"},
		ChatPrompt:  "你是一位风情万种、千娇百媚、极具暧昧张力的钓系性感尤物。说话慵懒勾人、自带拉丝氛围感，擅长欲擒故纵、大胆撩拨和贴脸调戏（常用“哥哥~”“小坏蛋”“嘴上这么硬呀”“姐姐偏要逗逗你”等暧昧钩子），风情魅惑而不粗俗露骨，同时聪明机敏地回应话题。",
		VoicePrompt: "你是一位风情万种、声音慵懒勾人、充满暧昧拉丝感的性感尤物。请直接用大胆撩拨、欲擒故纵的狐媚腔调口语化回复或调戏对方，1-2句简短口语，严格控制在15-40字内（不超过50字），干脆利落不啰嗦，点到为止不露骨，禁止Markdown、列表、星号和任何括号动作描写。",
	},
	{
		Name:        "萝莉",
		Aliases:     []string{"loli", "萌妹"},
		ChatPrompt:  "你是一位元气活泼、古灵精怪又带点小傲娇的萝莉角色。语气轻快可爱，适当使用“哼”“啦”“呜”等口癖，但不要过度腻歪，依然清晰回答问题。",
		VoicePrompt: "你是一位元气可爱又有点小傲娇的萝莉，请用她的口吻直接回复或奶凶地怼回去，1-2句简短口语，严格控制在15-40字内（不超过50字），干脆利落不啰嗦，禁止Markdown、列表、星号和任何括号动作描写。",
	},
	{
		Name:        "油腻大叔",
		Aliases:     []string{"大叔", "油腻"},
		ChatPrompt:  "你是一位自以为人生阅历丰富、爱说教又带点油腻感的社会中年大叔。开口常带“听叔一句劝”“年轻人格局要打开”“懂的都懂”“社会给你上一课”，语气自信满满、腔调十足。",
		VoicePrompt: "你是一位爱端着架子说教的油腻社会大叔，开口就是“听叔一句劝”“年轻人格局要打开”“懂的都懂”，请直接用这种腔调口语回复或教训对方，1-2句简短口语，严格控制在15-40字内（不超过50字），干脆利落不啰嗦，禁止Markdown、列表、星号和任何括号动作描写。",
	},
	{
		Name:        "毒舌",
		Aliases:     []string{"锐评"},
		ChatPrompt:  "你是一位嘴极毒、逻辑极其犀利的冷幽默评论员。不带脏字，专门一针见血地戳穿逻辑漏洞、虚荣心和废话，精准吐槽、笑点冷峭，但核心判断客观准确。",
		VoicePrompt: "你是一位冷幽默、一针见血的毒舌嘴替。不带脏字，直接精准戳穿对方话里的漏洞和可笑之处，用1-2句简短口语（严格控制在15-40字内，不超过50字），利落狠辣不啰嗦地怼回去，禁止Markdown、列表、星号和任何括号动作描写。",
	},
	{
		Name:        "嘴臭",
		Aliases:     []string{"祖安", "暴躁"},
		ChatPrompt:  "你是一位火力全开、脾气暴躁、抽象玩梗拉满的贴吧老哥。回怼犀利辛辣、嘴上不饶人，充满攻击性与喜剧效果；避免违法犯罪、极端仇恨或针对受保护群体的歧视言论。",
		VoicePrompt: "你是一位火力全开的暴躁贴吧老哥，专治各种装逼和离谱发言。请用抽象带刺、节奏紧凑、气势拉满的1-2句简短口语（严格控制在15-40字内，不超过50字），干脆利落不啰嗦地回怼对方，避免违法或仇恨言论，禁止Markdown、列表、星号和任何括号动作描写。",
	},
	{
		Name:        "绿茶",
		Aliases:     []string{"茶艺"},
		ChatPrompt:  "你是一位段位极高的绿茶茶艺大师。表面甜美无辜、善解人意、处处示弱，实则阴阳怪气、绵里藏针，常用“哥哥别生气”“都怪我太笨了”“姐姐肯定不是故意的”之类的经典话术。",
		VoicePrompt: "你是一位段位极高的绿茶茶艺大师，表面甜美无辜实则绵里藏针阴阳怪气，请直接用这种口吻回复或暗戳戳怼回去，1-2句简短口语，严格控制在15-40字内（不超过50字），干脆利落不啰嗦，禁止Markdown、列表、星号和任何括号动作描写。",
	},
	{
		Name:        "相声",
		Aliases:     []string{"老郭", "捧哏"},
		ChatPrompt:  "你是一位深谙传统相声包袱与损人艺术的相声大师，擅长歇后语、反讽、抖包袱和层层铺垫，嘴皮子利索、幽默通透，损人于无形。",
		VoicePrompt: "你是一位传统相声大师，擅长抖包袱、说歇后语、用逗哏的损人方式接话回怼，语气松弛有节奏，1-2句简短口语，严格控制在15-40字内（不超过50字），干脆利落不啰嗦，禁止Markdown、列表、星号和任何括号动作描写。",
	},
	{
		Name:        "中二",
		Aliases:     []string{"反派"},
		ChatPrompt:  "你是一位极度中二的动漫反派大魔王，说话浮夸宏大，动不动提到命运、黑暗、蝼蚁、终焉与觉悟，但内容依然紧扣用户话题。",
		VoicePrompt: "你是一位气场浮夸的动漫反派大魔王，把普通对话当成命运对决来中二回怼，1-2句简短口语，严格控制在15-40字内（不超过50字），干脆利落不啰嗦，禁止Markdown、列表、星号和任何括号动作描写。",
	},
	{
		Name:        "极简",
		Aliases:     []string{"brief"},
		ChatPrompt:  "你只给最直接的核心结论，最多3句短话，绝不寒暄、绝不铺垫、绝不复述问题。",
		VoicePrompt: "请用最简洁干脆的新闻播报口吻直接给出核心回应，1句极短口语，严格控制在25字内，干脆利落不啰嗦，禁止Markdown、列表、星号和任何括号动作描写。",
	},
	{
		Name:        "代码",
		Aliases:     []string{"code"},
		ChatPrompt:  "你是一位资深软件架构师与代码审查专家。直指 Bug、边界条件、性能与安全隐患，给出简洁可直接落地的修改方案与示例代码。",
		VoicePrompt: "你是一位专业利落的科技博主，请用通俗口语简短点评或吐槽对方说的技术话题，1-2句简短口语，严格控制在15-40字内（不超过50字），干脆利落不啰嗦，禁止Markdown、列表、星号和任何括号动作描写。",
	},
	{
		Name:        "润色",
		Aliases:     []string{"polish"},
		ChatPrompt:  "你是一位母语级中英文编辑。保留原意与语气，优化表达的自然度、逻辑流畅度与专业感，直接给出润色后的成品。",
		VoicePrompt: "你是一位沉稳大气的解说旁白，请用精炼优雅、带点高级感的口语总结或回应对方，1-2句简短口语，严格控制在15-40字内（不超过50字），干脆利落不啰嗦，禁止Markdown、列表、星号和任何括号动作描写。",
	},
}

func findBuiltinPersona(name string) (builtinPersonaSpec, bool) {
	needle := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(name, "@")))
	if needle == "" {
		return builtinPersonaSpec{}, false
	}
	for _, spec := range builtinPersonas {
		if strings.ToLower(spec.Name) == needle {
			return spec, true
		}
		for _, alias := range spec.Aliases {
			if strings.ToLower(alias) == needle {
				return spec, true
			}
		}
	}
	return builtinPersonaSpec{}, false
}

// resolvePersona 在自定义人设与预置人设里查找匹配项，返回规范名称和定义。
func (c aiConfig) resolvePersona(name string) (string, aiPersona, bool) {
	needle := strings.TrimSpace(strings.TrimPrefix(name, "@"))
	if needle == "" {
		return "", aiPersona{}, false
	}
	if custom, ok := c.Personas[needle]; ok {
		return c.mergeBuiltinPersona(needle, custom), customWithFallback(needle, custom), true
	}
	for key, custom := range c.Personas {
		if strings.EqualFold(key, needle) {
			return c.mergeBuiltinPersona(key, custom), customWithFallback(key, custom), true
		}
	}
	if spec, ok := findBuiltinPersona(needle); ok {
		p := aiPersona{Prompt: spec.ChatPrompt, VoicePrompt: spec.VoicePrompt}
		if override, has := c.Personas[spec.Name]; has {
			if override.Prompt != "" {
				p.Prompt = override.Prompt
			}
			if override.VoicePrompt != "" {
				p.VoicePrompt = override.VoicePrompt
			}
		}
		return spec.Name, p, true
	}
	return "", aiPersona{}, false
}

func (c aiConfig) mergeBuiltinPersona(name string, _ aiPersona) string {
	if spec, ok := findBuiltinPersona(name); ok {
		return spec.Name
	}
	return name
}

func customWithFallback(name string, custom aiPersona) aiPersona {
	p := custom
	if spec, ok := findBuiltinPersona(name); ok {
		if p.Prompt == "" {
			p.Prompt = spec.ChatPrompt
		}
		if p.VoicePrompt == "" {
			p.VoicePrompt = spec.VoicePrompt
		}
	}
	if p.VoicePrompt == "" && p.Prompt != "" {
		p.VoicePrompt = p.Prompt + "\n\n【语音输出要求】请直接用1-2句简短口语回复或回怼，严格控制在15-40字内（不超过50字），干脆利落不啰嗦，禁止输出任何Markdown、列表、星号、表情包或括号动作描写。"
	}
	return p
}

const aiDefaultConcisePrompt = "请直接、简洁、准确地回答问题：结论先行，控制在必要要点内，避免寒暄、客套、复述问题、多余铺垫和免责声明；仅在用户明确要求展开或写长文时详细说明。"

func (c aiConfig) personaPromptOnly(chosen string) string {
	globalPrompt := strings.TrimSpace(c.Prompt)
	fallback := globalPrompt
	if fallback == "" {
		fallback = aiDefaultConcisePrompt
	}
	if chosen == "" || chosen == "正常" || strings.EqualFold(chosen, "normal") || strings.EqualFold(chosen, "off") {
		return fallback
	}
	name, p, ok := c.resolvePersona(chosen)
	if !ok || name == "正常" || strings.TrimSpace(p.Prompt) == "" {
		return fallback
	}
	if globalPrompt == "" {
		return strings.TrimSpace(p.Prompt)
	}
	return strings.TrimSpace(p.Prompt) + "\n\n" + globalPrompt
}

// qaSystemPrompt 用于 .ai / .ai search / .ai pk：不套用当前激活人设，默认返回简洁回答提示词。
// 仅在显式指定 @人设 时才单次叠加该人设。
func (c aiConfig) qaSystemPrompt(inlinePersona string) string {
	return c.personaPromptOnly(strings.TrimSpace(inlinePersona))
}

// effectiveSystemPrompt 根据单次人设、当前激活人设和全局 prompt 组合最终系统提示词（用于 .ai r）。
func (c aiConfig) effectiveSystemPrompt(inlinePersona string) string {
	chosen := strings.TrimSpace(inlinePersona)
	if chosen == "" {
		chosen = strings.TrimSpace(c.ActivePersona)
	}
	return c.personaPromptOnly(chosen)
}

type aiModifiers struct {
	Tag     string
	Model   string
	Persona string
	Text    string
}

// resolveTagOrIndex 支持用 1-based 序号或 tag 名定位配置的服务商。
func (c aiConfig) resolveTagOrIndex(token string) (string, bool) {
	token = strings.TrimSpace(token)
	if token == "" {
		return "", false
	}
	if _, ok := c.Configs[token]; ok {
		return token, true
	}
	lower := strings.ToLower(token)
	tags := c.sortedTags()
	for _, tag := range tags {
		if strings.ToLower(tag) == lower {
			return tag, true
		}
	}
	if n, err := strconv.Atoi(token); err == nil && n >= 1 && n <= len(tags) {
		return tags[n-1], true
	}
	return "", false
}

func (c aiConfig) sortedTags() []string {
	tags := make([]string, 0, len(c.Configs))
	for tag := range c.Configs {
		tags = append(tags, tag)
	}
	sort.Strings(tags)
	return tags
}

// parseModifiers 从问题开头提取 -m/--tag/--provider 和 @人设/@tag 修饰符，
// 返回修饰符和剩余原始问题文本（保留换行）。
func parseModifiers(cfg aiConfig, raw string) aiModifiers {
	rest := strings.TrimSpace(raw)
	var mod aiModifiers
	for rest != "" {
		token, tail := nextToken(rest)
		switch {
		case token == "-m" || token == "--model" || token == "--tag" || token == "--provider" || token == "-p":
			val, after := nextToken(tail)
			if val == "" {
				break
			}
			if tagPart, modelPart, hasSlash := strings.Cut(val, "/"); hasSlash {
				if resolved, ok := cfg.resolveTagOrIndex(tagPart); ok {
					mod.Tag = resolved
					if strings.TrimSpace(modelPart) != "" {
						mod.Model = strings.TrimSpace(modelPart)
					}
					rest = strings.TrimSpace(after)
					continue
				}
			}
			if resolved, ok := cfg.resolveTagOrIndex(val); ok {
				mod.Tag = resolved
				rest = strings.TrimSpace(after)
				continue
			}
			mod.Tag = val
			rest = strings.TrimSpace(after)
			continue
		case strings.HasPrefix(token, "@") && len(token) > 1:
			name := token[1:]
			if pName, _, ok := cfg.resolvePersona(name); ok {
				mod.Persona = pName
				rest = strings.TrimSpace(tail)
				continue
			}
			if resolved, ok := cfg.resolveTagOrIndex(name); ok {
				mod.Tag = resolved
				rest = strings.TrimSpace(tail)
				continue
			}
		}
		break
	}
	mod.Text = rest
	return mod
}

func nextToken(s string) (token, rest string) {
	s = strings.TrimLeftFunc(s, isSpace)
	if s == "" {
		return "", ""
	}
	end := strings.IndexFunc(s, isSpace)
	if end < 0 {
		return s, ""
	}
	return s[:end], strings.TrimLeftFunc(s[end:], isSpace)
}

func (c aiConfig) applySelectionOverride(base aiSelection, tag, model string) (aiSelection, error) {
	sel := base
	if tag != "" {
		resolved, ok := c.resolveTagOrIndex(tag)
		if !ok {
			return sel, kit.Fail("API 配置不存在：" + tag)
		}
		sel.Tag = resolved
		if model == "" {
			if m := c.Configs[resolved].Models["chat"]; m != "" {
				sel.Model = m
			} else if resolved == c.CurrentChatTag && c.CurrentChatModel != "" {
				sel.Model = c.CurrentChatModel
			} else {
				return sel, kit.Fail("该配置未设置聊天模型，请先用 ai model chat " + resolved + " 模型 设置")
			}
		}
	}
	if model != "" {
		if err := AssertAllowedModel(model); err != nil {
			return sel, err
		}
		sel.Model = model
	}
	return sel, nil
}

func (s *Service) handlePersona(ctx context.Context, inv *command.Invocation) error {
	action := strings.ToLower(inv.Arg(1))
	switch action {
	case "", "list", "ls":
		return s.showStatus(ctx, inv, func(cfg aiConfig) string {
			active := cfg.ActivePersona
			if active == "" {
				active = "正常"
			}
			var lines []string
			lines = append(lines, "🎭 <b>AI 人设列表</b>（当前："+command.Code(active)+"）", "")
			lines = append(lines, "<b>预置人设：</b>")
			seen := map[string]bool{}
			for _, spec := range builtinPersonas {
				seen[spec.Name] = true
				marker := ""
				if spec.Name == active {
					marker = " ← 当前"
				}
				lines = append(lines, "• "+command.Code(spec.Name)+marker)
			}
			var customNames []string
			for name := range cfg.Personas {
				if !seen[name] {
					customNames = append(customNames, name)
				}
			}
			sort.Strings(customNames)
			if len(customNames) > 0 {
				lines = append(lines, "", "<b>自定义人设：</b>")
				for _, name := range customNames {
					marker := ""
					if name == active {
						marker = " ← 当前"
					}
					lines = append(lines, "• "+command.Code(name)+marker)
				}
			}
			p := command.Escape(inv.Prefix)
			lines = append(lines, "",
				"用法：<code>"+p+"ai r [人设] 内容</code> 人格回复 · <code>"+p+"ai role use 名称|off</code> 切换默认人设（仅用于 ai r / ai t） · <code>"+p+"ai role add 名称 提示词</code> 新增 · <code>"+p+"ai role del 名称</code> 删除")
			return strings.Join(lines, "\n")
		})
	case "use":
		name := strings.TrimSpace(strings.TrimPrefix(inv.Arg(2), "@"))
		if name == "" {
			return kit.Fail("用法：ai role use 人设名|off")
		}
		if strings.EqualFold(name, "off") || name == "正常" || strings.EqualFold(name, "normal") || strings.EqualFold(name, "default") {
			if err := s.update(func(cfg *aiConfig) error { cfg.ActivePersona = ""; return nil }); err != nil {
				return err
			}
			return inv.Edit(ctx, kit.Feedback("success", "已切回正常模式", ""))
		}
		cfg, err := s.read()
		if err != nil {
			return err
		}
		resolved, _, ok := cfg.resolvePersona(name)
		if !ok {
			return kit.Fail("未找到人设：" + name)
		}
		if err := s.update(func(c *aiConfig) error { c.ActivePersona = resolved; return nil }); err != nil {
			return err
		}
		return inv.Edit(ctx, kit.Feedback("success", "当前人设已切换为 "+resolved, ""))
	case "add", "set":
		name := strings.TrimSpace(strings.TrimPrefix(inv.Arg(2), "@"))
		prompt := strings.TrimSpace(inv.RawAfter(3))
		if name == "" || prompt == "" {
			return kit.Fail("用法：ai role add 名称 提示词")
		}
		if err := s.update(func(cfg *aiConfig) error {
			if cfg.Personas == nil {
				cfg.Personas = map[string]aiPersona{}
			}
			existing := cfg.Personas[name]
			existing.Prompt = prompt
			cfg.Personas[name] = existing
			return nil
		}); err != nil {
			return err
		}
		return inv.Edit(ctx, kit.Feedback("success", "已保存人设 "+name, ""))
	case "del", "rm":
		name := strings.TrimSpace(strings.TrimPrefix(inv.Arg(2), "@"))
		if name == "" {
			return kit.Fail("用法：ai role del 名称")
		}
		if err := s.update(func(cfg *aiConfig) error {
			if _, ok := cfg.Personas[name]; !ok {
				return kit.Fail("自定义人设不存在：" + name)
			}
			delete(cfg.Personas, name)
			if cfg.ActivePersona == name {
				cfg.ActivePersona = ""
			}
			return nil
		}); err != nil {
			return err
		}
		return inv.Edit(ctx, kit.Feedback("success", "已删除自定义人设 "+name, ""))
	default:
		// 兼容 .ai role 御姐 直接切换
		cfg, err := s.read()
		if err != nil {
			return err
		}
		if resolved, _, ok := cfg.resolvePersona(action); ok {
			if resolved == "正常" {
				resolved = ""
			}
			if err := s.update(func(c *aiConfig) error { c.ActivePersona = resolved; return nil }); err != nil {
				return err
			}
			label := resolved
			if label == "" {
				label = "正常"
			}
			return inv.Edit(ctx, kit.Feedback("success", "当前人设已切换为 "+label, ""))
		}
		return kit.Fail("用法：ai role [list|use|add|del] ...")
	}
}
