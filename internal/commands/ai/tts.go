package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gotd/td/tg"

	"github.com/OrionG-hub/laowangbot/internal/bot"
	"github.com/OrionG-hub/laowangbot/internal/command"
	"github.com/OrionG-hub/laowangbot/internal/commands/kit"
	"github.com/OrionG-hub/laowangbot/internal/httpx"
	"github.com/OrionG-hub/laowangbot/internal/media"
)

const (
	fishEndpoint = "https://api.fish.audio/v1/tts"
	defaultVoice = "雷军"
	ttsMaxText   = 1000
	ttsMaxSpeak  = 500
)

var builtinVoices = map[string]string{
	"薯薯": "cc1c9874effe4526883662166456513c", "麦当劳": "4066d617322e41abb30ed70eaeaf273f",
	"影视飓风": "91648d8a8d9841c5a1c54fb18e54ab04", "丁真": "54a5170264694bfc8e9ad98df7bd89c3",
	"雷军": "aebaa2305aa2452fbdc8f41eec852a79", "蔡徐坤": "e4642e5edccd4d9ab61a69e82d4f8a14",
	"邓紫棋": "3b55b3d84d2f453a98d8ca9bb24182d6", "周杰伦": "1512d05841734931bf905d0520c272b1",
	"周星驰": "faa3273e5013411199abc13d8f3d6445", "孙笑川": "e80ea225770f42f79d50aa98be3cedfc",
	"央视配音": "59cb5986671546eaa6ca8ae6f29f6d22", "阿诺": "daeda14f742f47b8ac243ccf21c62df8",
	"卢本伟": "24d524b57c5948f598e9b74c4dacc7ab",
	"可莉":  "626bb6d3f3364c9cbc3aa6a67300a664", "刻晴": "5611bf78886a4a9998f56538c4ec7d8c",
	"烧姐姐": "60d377ebaae44829ad4425033b94fdea", "AD学姐": "7f92f8afb8ec43bf81429cc1c9199cb1",
	"御姐": "f44181a3d6d444beae284ad585a1af37", "台湾女": "e855dc04a51f48549b484e41c4d4d4cc",
	"御女茉莉": "6ce7ea8ada884bf3889fa7c7fb206691", "真实女声": "c189c7cff21c400ba67592406202a3a0",
	"女大学生": "5c353fdb312f4888836a9a5680099ef0", "温情女学生": "a1417155aa234890aab4a18686d12849",
	"蒋介石": "918a8277663d476b95e2c4867da0f6a6", "李云龙": "2e576989a8f94e888bf218de90f8c19a",
	"姜文": "ee58439a2e354525bd8fa79380418f4d", "黑手": "f7561ff309bd4040a59f1e600f4f4338",
	"马保国": "794ed17659b243f69cfe6838b03fd31a", "罗永浩": "9cc8e9b9d9ed471a82144300b608bf7f",
	"郭继承":  "ecf03a0cf954498ca0005c472ce7b141",
	"麦克阿瑟": "405736979e244634914add64e37290b0", "营销号": "9d2a825024ce4156a16ba3ff799c4554",
	"蜡笔小新": "60b9a847ba6e485fa8abbde1b9470bc4", "奶龙": "3d1cb00d75184099992ddbaf0fdd7387",
	"懒羊羊": "131c6b3a889543139680d8b3aa26b98d", "剑魔": "ffb55be33cbb4af19b07e9a0ef64dab1",
	"小明剑魔": "a9372068ed0740b48326cf9a74d7496a", "唐僧": "0fb04af381e845e49450762bc941508c",
	"孙悟空": "8d96d5525334476aa67677fb43059dc5", "王琨": "4f201abba2574feeae11e5ebf737859e",
	"麦辣鸡腿堡": "c293697468924f3089cd9b90520dbc16", "猪八戒": "4313e3ec56f14eb3946630dbdad01059",
	"夏(中配) 蔚蓝档案": "c5fca4f670214e3cb7fbb9d595552e6e", "蔚蓝档案阿洛娜": "6ec8168d8392467c82358a780b35c5ca",
	"蔚蓝档案星野": "057265ac020c41a9a91d57c747d3b4c0",
	"赛马娘":    "0eb38bc974e1459facca38b359e13511", "温柔动听女声": "faccba1a8ac54016bcfc02761285e67f",
	"嘉岚3.0": "fbe02f8306fc4d3d915e9871722a39d5", "宣传片": "dd43b30d04d9446a94ebe41f301229b5",
	"千早爱音": "c5c17c9709384ba9a4b294662a2af0b1", "爱丽丝": "e488ebeadd83496b97a3cd472dcd04ab",
	"贝利亚": "99503144194c45ed8fb998ceac181dcc", "莫提斯": "4ed45d53ee9245d9abf20db5221b19b2",
	"影视解说": "39ea63baf6c0480cb8148dc7955db78e", "曹操": "f6f293aabfe24e46aff0fc309c233d31",
	"井芹仁菜": "4ca68a299cb24ae599dbb828dc31a73c", "甜美女主播": "e752df7d20cd4576af9a207520349a33",
	"曼波": "0f08cacd3e354471a4b94dd00b4cc4a3", "董宇辉": "c7cbda1c101c4ce8906c046f01eca1a2",
	"派蒙": "eacc56f8ab48443fa84421c547d3b60e", "郭德纲": "7c66db6e457c4d53b1fe428a8c547953",
	"女主播": "57eab548c7ed4ddc974c4c153cb015b2", "齐静春": "0ab6ea77e6684c76b57bada57c414698",
	"刘晓艳": "d7f9fafe40de426eac31d938f2bb0a54", "丰川祥子": "8ce20e146c9545619e5f6f4c95564a2d",
	"若叶睦": "12bc421f1dfd424f9616da7545fd0aeb", "高松灯": "73b1537fdc11434b965ad01857438ec6",
	"DIO": "5a8e46f1b94c4351aebb8a66b113cec5", "军事纪录片": "64c23dd833354accbf9a5a955a7ad040",
	"新闻男": "2926cb350f1a426d800bf8c360c3cb94",
}

var builtinCovers = map[string]string{
	"薯薯": "https://raw.githubusercontent.com/Yu9191/-/main/image.png",
}

var (
	ttsEmojiRanges   = regexp.MustCompile(`[\x{1F600}-\x{1F64F}\x{1F300}-\x{1F5FF}\x{1F680}-\x{1F6FF}\x{2600}-\x{26FF}\x{2700}-\x{27BF}\x{FE0F}\x{200D}]`)
	ttsNotSpoken     = regexp.MustCompile(`[^\x{4e00}-\x{9fa5}a-zA-Z0-9\s，。？！、,?!.]`)
	ttsVoiceIDFormat = regexp.MustCompile(`^[0-9a-f]{32}$`)
	ttsModelFormat   = regexp.MustCompile(`^[A-Za-z0-9._-]{1,40}$`)
	ttsStageParens   = regexp.MustCompile(`（[^（）]{0,24}）|\([^()]{0,24}\)`)
)

func (c aiConfig) ttsVoices() map[string]string {
	merged := make(map[string]string, len(builtinVoices)+len(c.TTS.Voices))
	for name, id := range builtinVoices {
		merged[name] = id
	}
	for name, id := range c.TTS.Voices {
		merged[name] = id
	}
	return merged
}

func (c aiConfig) ttsVoiceNames() []string {
	var own, builtin []string
	for name := range c.ttsVoices() {
		if _, ok := builtinVoices[name]; ok {
			builtin = append(builtin, name)
		} else {
			own = append(own, name)
		}
	}
	sort.Strings(builtin)
	sort.Strings(own)
	return append(builtin, own...)
}

func (c aiConfig) ttsCover(role string) string {
	if link, ok := c.TTS.Covers[role]; ok {
		return link
	}
	return builtinCovers[role]
}

// ttsAccount 返回当前账号对应的 Fish Audio Key、基础默认音色名和模型 ID；
// 若 legacyUsers 里有当前账号的旧版 t.json 条目且未手动覆盖，优先使用它。
func (c aiConfig) ttsAccount(selfID string) (apiKey, voiceName, voiceID string) {
	if u, ok := c.TTS.LegacyUsers[selfID]; ok && strings.TrimSpace(u.APIKey) != "" {
		name, id := u.DefaultRole, u.DefaultRoleID
		if name == "" || id == "" {
			name = defaultVoice
			id = c.ttsVoices()[defaultVoice]
		}
		return u.APIKey, name, id
	}
	name, id := c.TTS.DefaultVoice, c.TTS.DefaultID
	if name == "" || id == "" {
		name = defaultVoice
		id = c.ttsVoices()[defaultVoice]
	}
	return c.TTS.APIKey, name, id
}

// resolveVoiceByNameOrIndex 按音色名（忽略大小写）或序号（#N 或 allowIndex 时的 N）查找 Fish Audio 音色。
func (c aiConfig) resolveVoiceByNameOrIndex(token string, allowIndex bool) (name, id string, ok bool) {
	token = strings.TrimSpace(token)
	if token == "" {
		return "", "", false
	}
	voices := c.ttsVoices()
	if strings.HasPrefix(token, "#") {
		idxToken := strings.TrimPrefix(token, "#")
		if n, err := strconv.Atoi(idxToken); err == nil && n >= 1 {
			names := c.ttsVoiceNames()
			if n <= len(names) {
				vName := names[n-1]
				return vName, voices[vName], true
			}
		}
		return "", "", false
	}
	if vID, exists := voices[token]; exists {
		return token, vID, true
	}
	for vName, vID := range voices {
		if strings.EqualFold(vName, token) {
			return vName, vID, true
		}
	}
	if allowIndex {
		if n, err := strconv.Atoi(token); err == nil && n >= 1 {
			names := c.ttsVoiceNames()
			if n <= len(names) {
				vName := names[n-1]
				return vName, voices[vName], true
			}
		}
	}
	return "", "", false
}

type voiceKeywordRule struct {
	Keywords []string
	Voice    string
}

var voiceKeywordRules = []voiceKeywordRule{
	{Keywords: []string{"萝莉", "猫娘", "萌妹", "小女孩", "妹妹"}, Voice: "可莉"},
	{Keywords: []string{"御姐", "女王", "熟女", "大姐姐"}, Voice: "御女茉莉"},
	{Keywords: []string{"绿茶", "茶艺", "甜妹", "女友", "软妹"}, Voice: "温柔动听女声"},
	{Keywords: []string{"学姐", "女大", "少女"}, Voice: "女大学生"},
	{Keywords: []string{"主播", "客服"}, Voice: "甜美女主播"},
	{Keywords: []string{"嘴臭", "祖安", "暴躁", "贴吧", "抽象", "喷子"}, Voice: "孙笑川"},
	{Keywords: []string{"毒舌", "锐评", "刻薄", "严师", "骂醒", "老师"}, Voice: "刘晓艳"},
	{Keywords: []string{"油腻", "大叔", "爹味", "老登"}, Voice: "马保国"},
	{Keywords: []string{"霸总", "帝王", "枭雄", "主公"}, Voice: "曹操"},
	{Keywords: []string{"相声", "说书", "京味", "捧哏", "逗哏"}, Voice: "郭德纲"},
	{Keywords: []string{"中二", "反派", "魔王"}, Voice: "DIO"},
	{Keywords: []string{"营销号", "震惊"}, Voice: "营销号"},
	{Keywords: []string{"军事", "战局"}, Voice: "军事纪录片"},
	{Keywords: []string{"新闻", "播音", "官方", "央视"}, Voice: "央视配音"},
	{Keywords: []string{"解说", "电影", "故事"}, Voice: "影视解说"},
	{Keywords: []string{"代码", "极客", "科技", "程序员"}, Voice: "影视飓风"},
	{Keywords: []string{"润色", "宣传", "旁白"}, Voice: "宣传片"},
}

// autoMatchVoice 根据人设名与提示词语义自动匹配最契合的 Fish Audio 音色。
func autoMatchVoice(personaName, prompt string, voices map[string]string) (name, id string, ok bool) {
	text := strings.ToLower(strings.TrimSpace(personaName + " " + prompt))
	if text == "" {
		return "", "", false
	}
	// A: 若人设名或提示词直接包含某个音色名（长名优先，避免短名误命中），直接匹配该音色
	names := make([]string, 0, len(voices))
	for vName := range voices {
		names = append(names, vName)
	}
	sort.Slice(names, func(i, j int) bool {
		ri, rj := utf8.RuneCountInString(names[i]), utf8.RuneCountInString(names[j])
		if ri != rj {
			return ri > rj
		}
		return names[i] < names[j]
	})
	for _, vName := range names {
		if vName == "御姐" {
			continue
		}
		if utf8.RuneCountInString(vName) >= 2 && strings.Contains(text, strings.ToLower(vName)) {
			return vName, voices[vName], true
		}
	}
	// B: 按人设/提示词风格关键词匹配
	for _, rule := range voiceKeywordRules {
		for _, kw := range rule.Keywords {
			if strings.Contains(text, kw) {
				if vID, exists := voices[rule.Voice]; exists {
					return rule.Voice, vID, true
				}
			}
		}
	}
	return "", "", false
}

// effectiveTTSVoice 返回当前 .ai t 实际生效的音色与是否处于单独固定模式。
func (c aiConfig) effectiveTTSVoice(selfID string) (voiceName, voiceID string, isFixed bool) {
	_, baseName, baseID := c.ttsAccount(selfID)
	if c.TTS.VoiceMode == "fixed" {
		return baseName, baseID, true
	}
	voices := c.ttsVoices()
	if c.ActivePersona != "" && c.ActivePersona != "正常" {
		if pName, p, ok := c.resolvePersona(c.ActivePersona); ok {
			if p.Voice != "" {
				if id, exists := voices[p.Voice]; exists {
					return p.Voice, id, false
				}
			}
			if mName, mID, ok := autoMatchVoice(pName, p.Prompt+" "+p.VoicePrompt, voices); ok {
				return mName, mID, false
			}
		}
	}
	if strings.TrimSpace(c.Prompt) != "" {
		if mName, mID, ok := autoMatchVoice("", c.Prompt, voices); ok {
			return mName, mID, false
		}
	}
	return baseName, baseID, false
}

func extractVoiceFlag(raw string) (voiceToken, rest string) {
	cur := strings.TrimSpace(raw)
	if cur == "" {
		return "", ""
	}
	var kept []string
	for cur != "" {
		tok, tail := nextToken(cur)
		if (tok == "-v" || tok == "--voice") && tail != "" {
			val, after := nextToken(tail)
			if val != "" && voiceToken == "" {
				voiceToken = val
				cur = strings.TrimSpace(after)
				continue
			}
		}
		kept = append(kept, tok)
		cur = strings.TrimSpace(tail)
	}
	return voiceToken, strings.TrimSpace(strings.Join(kept, " "))
}

func cleanSpokenText(text string) string {
	text = ttsEmojiRanges.ReplaceAllString(text, "")
	text = ttsNotSpoken.ReplaceAllString(text, "")
	var out strings.Builder
	var previous rune
	for _, r := range text {
		if r == previous && strings.ContainsRune("，。？！、,?!.", r) {
			continue
		}
		out.WriteRune(r)
		previous = r
	}
	return strings.TrimSpace(out.String())
}

func sanitizeAIReplyForTTS(text string) string {
	text = strings.TrimSpace(sumThinkPattern.ReplaceAllString(text, ""))
	stripped := strings.TrimSpace(ttsStageParens.ReplaceAllString(text, ""))
	if cleanSpokenText(stripped) != "" {
		text = stripped
	}
	text = cleanSpokenText(text)
	if runes := []rune(text); len(runes) > ttsMaxSpeak {
		text = strings.TrimSpace(string(runes[:ttsMaxSpeak]))
	}
	return text
}

func parseFishAPIKey(args []string, prefix string) (string, error) {
	if len(args) == 0 {
		return "", kit.Fail("用法：" + prefix + "ai t key 你的密钥（在 https://fish.audio/ 申请）")
	}
	if len(args) == 2 && strings.EqualFold(args[0], "bearer") {
		args = args[1:]
	} else if len(args) > 1 {
		return "", kit.Fail("请直接发送 " + prefix + "ai t key 你的密钥（不要附加多余前缀或空格）")
	}
	value := strings.TrimSpace(args[0])
	value = strings.Trim(value, "\"'`“”‘’")
	value = strings.Map(func(r rune) rune {
		switch r {
		case '\u200b', '\u200c', '\u200d', '\ufeff':
			return -1
		}
		return r
	}, value)
	if len(value) < 16 || strings.IndexFunc(value, func(r rune) bool { return r <= 0x20 || r >= 0x7f }) >= 0 {
		return "", kit.Fail("API Key 格式无效，请直接发送 " + prefix + "ai t key 你的密钥")
	}
	return value, nil
}

func fishAPIError(response httpx.Response) error {
	var detail struct {
		Message string `json:"message"`
		Detail  any    `json:"detail"`
	}
	_ = json.Unmarshal(response.Body, &detail)
	reason := detail.Message
	if reason == "" && detail.Detail != nil {
		reason = fmt.Sprint(detail.Detail)
	}
	if reason == "" {
		reason = strings.TrimSpace(string(response.Body))
	}
	if utf8.RuneCountInString(reason) > 200 {
		reason = string([]rune(reason)[:200]) + "…"
	}
	withReason := func(prefix string) error {
		if reason == "" {
			return kit.Fail(prefix)
		}
		return kit.Fail(prefix + "：" + reason)
	}
	switch response.Status {
	case 401:
		return withReason("API Key 无效（401）")
	case 403:
		return withReason("API Key 权限不足或请求被拒绝（403）")
	case 402:
		return withReason("fish.audio 账户余额不足")
	}
	if reason == "" {
		return kit.Failf("fish.audio 返回 HTTP %d", response.Status)
	}
	return kit.Failf("fish.audio 返回 HTTP %d：%s", response.Status, reason)
}

func synthesizeFish(ctx context.Context, model, key, voiceID, text string) ([]byte, error) {
	body, _ := json.Marshal(map[string]string{"text": text, "reference_id": voiceID, "format": "mp3"})
	headers := map[string]string{"Authorization": "Bearer " + key, "Content-Type": "application/json"}
	if model != "" {
		headers["model"] = model
	}
	target := fishEndpoint
	if override, set := os.LookupEnv("LAOWANGBOT_FISH_ENDPOINT"); set {
		if override != "" {
			target = override
		}
	} else if override := os.Getenv("MIBOT_FISH_ENDPOINT"); override != "" {
		target = override
	}
	response, err := httpx.Do(ctx, httpx.Request{
		Method:   "POST",
		URL:      target,
		Headers:  headers,
		Body:     body,
		Timeout:  2 * time.Minute,
		MaxBytes: 20 << 20,
	})
	if err != nil {
		return nil, err
	}
	if !response.OK() {
		return nil, fishAPIError(response)
	}
	if len(response.Body) == 0 {
		return nil, kit.Fail("fish.audio 返回了空的音频")
	}
	return response.Body, nil
}

func coverLink(link string) bool {
	parsed, err := url.Parse(link)
	return err == nil && (parsed.Scheme == "https" || parsed.Scheme == "http") && parsed.Host != ""
}

func downloadCover(ctx context.Context, link string) []byte {
	if !coverLink(link) {
		return nil
	}
	response, err := httpx.Do(ctx, httpx.Request{URL: link, Timeout: 30 * time.Second, MaxBytes: 5 << 20})
	if err != nil || !response.OK() {
		return nil
	}
	return response.Body
}

func ttsHelp(prefix string) string {
	p := command.Escape(prefix)
	code := func(args string) string { return "<code>" + p + "ai t" + command.Escape(args) + "</code>" }
	return "🔊 <b>AI 语音嘴替（原 .t）</b>\n\n" +
		"• " + code(" [人设|音色] [-v 音色] [补充指令]") + " - 智能识别回复链上下文，用人设写词并发语音回怼/回复\n" +
		"  预置人设：<code>正常</code> / <code>御姐</code> / <code>萝莉</code> / <code>油腻大叔</code> / <code>毒舌</code> / <code>嘴臭</code> / <code>绿茶</code> / <code>相声</code> / <code>中二</code>\n" +
		"• " + code(" say [-v 音色] [文本]") + " - 原文朗读（不经 AI 改写）\n" +
		"• " + code(" song 歌名 歌手 文本") + " - 生成带封面 MP3\n" +
		"• " + code(" voice [页码|音色名|#序号|auto]") + "（或 <code>role</code>） - 音色列表、单独固定或切回跟随全局自动匹配\n" +
		"• " + code(" voice 音色名 32位ID") + " - 新增自定义 Fish Audio 音色并固定\n" +
		"• " + code(" bind 人设名 音色名") + " - 绑定人设对应音色\n" +
		"• " + code(" key 你的密钥") + " - 设置 Fish Audio API Key（自动改写消息防泄露）\n" +
		"• " + code(" model [名称|default]") + " / " + code(" fm 图片链接")
}

func (s *Service) handleTTS(ctx context.Context, inv *command.Invocation) error {
	sub := strings.ToLower(inv.Arg(1))
	switch sub {
	case "help", "h", "?":
		return inv.Edit(ctx, ttsHelp(inv.Prefix))
	case "key", "tk":
		return s.ttsSetKey(ctx, inv)
	case "voice", "voices", "role", "roles", "ts":
		return s.ttsRoles(ctx, inv)
	case "bind":
		return s.ttsBind(ctx, inv)
	case "fm":
		return s.ttsSetCover(ctx, inv, inv.Arg(2))
	case "model":
		return s.ttsModel(ctx, inv, inv.Arg(2))
	case "song":
		return s.ttsSpeakVerbatim(ctx, inv, true)
	case "say":
		return s.ttsSpeakVerbatim(ctx, inv, false)
	}
	return s.ttsSmartReply(ctx, inv)
}

func (s *Service) ttsSetKey(ctx context.Context, inv *command.Invocation) error {
	var args []string
	if len(inv.Args) > 2 {
		args = inv.Args[2:]
	}
	value, err := parseFishAPIKey(args, inv.Prefix)
	if err != nil {
		msg, _ := kit.IsUserError(err)
		return inv.EditText(ctx, "❌ "+msg)
	}
	if err := inv.EditText(ctx, "⏳ 正在保存…"); err != nil {
		return err
	}
	if err := s.update(func(cfg *aiConfig) error {
		cfg.TTS.APIKey = value
		cfg.TTS.LegacyUsers = nil
		if cfg.TTS.DefaultVoice == "" {
			cfg.TTS.DefaultVoice = defaultVoice
			cfg.TTS.DefaultID = builtinVoices[defaultVoice]
		}
		return nil
	}); err != nil {
		return err
	}
	return inv.EditText(ctx, "✅ Fish Audio API Key 已保存")
}

func (s *Service) ttsRoles(ctx context.Context, inv *command.Invocation) error {
	cfg, err := s.read()
	if err != nil {
		return err
	}
	selfID := strconv.FormatInt(inv.Client.SelfID(), 10)
	_, baseName, _ := cfg.ttsAccount(selfID)
	effName, _, isFixed := cfg.effectiveTTSVoice(selfID)

	arg := inv.Arg(2)
	idArg := inv.Arg(3)
	lowerArg := strings.ToLower(strings.TrimSpace(arg))
	allowIndex := false

	// 切换回跟随全局自动匹配模式
	switch lowerArg {
	case "auto", "global", "follow", "跟随", "跟随全局":
		if err := s.update(func(c *aiConfig) error {
			c.TTS.VoiceMode = "auto"
			return nil
		}); err != nil {
			return err
		}
		updated, _ := s.read()
		newEff, _, _ := updated.effectiveTTSVoice(selfID)
		return inv.Edit(ctx, "✅ 语音音色已切换为跟随全局（当前自动匹配："+command.Escape(newEff)+"）")
	case "use":
		arg = inv.Arg(3)
		idArg = ""
		allowIndex = true
		if arg == "" {
			return inv.Edit(ctx, "用法："+command.Code(inv.Prefix+"ai t voice use 音色名|序号"))
		}
	}

	page, pageErr := strconv.Atoi(arg)
	if arg == "" || (!allowIndex && pageErr == nil && idArg == "") {
		const size = 20
		names := cfg.ttsVoiceNames()
		pages := max(1, (len(names)+size-1)/size)
		page = kit.Clamp(max(page, 1), 1, pages)
		statusLine := "模式：跟随全局自动匹配 · 当前生效：" + command.Bold(effName) + "（基础默认：" + command.Escape(baseName) + "）"
		if isFixed {
			statusLine = "模式：单独固定 · 当前音色：" + command.Bold(effName)
		}
		lines := []string{
			fmt.Sprintf("🎭 <b>Fish Audio 音色</b>（%d 个）· 第 %d/%d 页", len(names), page, pages),
			statusLine,
			"",
		}
		for index := (page - 1) * size; index < min(page*size, len(names)); index++ {
			lines = append(lines, strconv.Itoa(index+1)+". "+command.Escape(names[index]))
		}
		lines = append(lines, "",
			command.Code(inv.Prefix+"ai t voice 音色名|#序号")+" 单独固定 · "+
				command.Code(inv.Prefix+"ai t voice auto")+" 跟随全局 · "+
				command.Code(inv.Prefix+"ai t voice 音色名 模型ID")+" 新增 · "+
				command.Code(inv.Prefix+"ai t voice 2")+" 下一页")
		return inv.Edit(ctx, strings.Join(lines, "\n"))
	}

	name, id := arg, idArg
	added := idArg != ""
	if id == "" {
		resolvedName, resolvedID, ok := cfg.resolveVoiceByNameOrIndex(arg, allowIndex)
		if !ok {
			return inv.Edit(ctx, "❌ 没有这个音色："+command.Escape(arg)+"\n用 "+command.Code(inv.Prefix+"ai t voice 音色名 模型ID")+" 新增")
		}
		name, id = resolvedName, resolvedID
	} else if !ttsVoiceIDFormat.MatchString(id) {
		return inv.EditText(ctx, "❌ 模型 ID 是 fish.audio 上 32 位的十六进制串")
	}
	if err := s.update(func(c *aiConfig) error {
		if added {
			if c.TTS.Voices == nil {
				c.TTS.Voices = map[string]string{}
			}
			c.TTS.Voices[name] = id
		}
		if c.TTS.APIKey == "" {
			if u, ok := c.TTS.LegacyUsers[selfID]; ok && u.APIKey != "" {
				c.TTS.APIKey = u.APIKey
			}
		}
		c.TTS.LegacyUsers = nil
		c.TTS.DefaultVoice = name
		c.TTS.DefaultID = id
		c.TTS.VoiceMode = "fixed"
		return nil
	}); err != nil {
		return err
	}
	if added {
		return inv.Edit(ctx, "✅ 已新增音色 "+command.Escape(name)+" 并单独固定（"+command.Code(id)+"）")
	}
	return inv.Edit(ctx, "✅ 已单独固定语音音色："+command.Escape(name)+"（发 "+command.Code(inv.Prefix+"ai t voice auto")+" 可切回跟随全局）")
}

func (s *Service) ttsBind(ctx context.Context, inv *command.Invocation) error {
	name := strings.TrimSpace(strings.TrimPrefix(inv.Arg(2), "@"))
	voice := strings.TrimSpace(inv.Rest(3))
	if name == "" || voice == "" {
		return kit.Fail("用法：ai t bind 人设名 音色名")
	}
	cfg, err := s.read()
	if err != nil {
		return err
	}
	if _, ok := cfg.ttsVoices()[voice]; !ok {
		return kit.Fail("未找到音色：" + voice)
	}
	target := name
	if resolved, _, ok := cfg.resolvePersona(name); ok {
		target = resolved
	}
	if err := s.update(func(c *aiConfig) error {
		if c.Personas == nil {
			c.Personas = map[string]aiPersona{}
		}
		p := c.Personas[target]
		p.Voice = voice
		c.Personas[target] = p
		return nil
	}); err != nil {
		return err
	}
	return inv.Edit(ctx, kit.Feedback("success", "已将人设 "+target+" 绑定音色 "+voice, ""))
}

func (s *Service) ttsSetCover(ctx context.Context, inv *command.Invocation, link string) error {
	if !coverLink(link) {
		return inv.EditText(ctx, "用法："+inv.Prefix+"ai t fm https://图片链接")
	}
	cfg, err := s.read()
	if err != nil {
		return err
	}
	selfID := strconv.FormatInt(inv.Client.SelfID(), 10)
	_, role, _ := cfg.ttsAccount(selfID)
	if err := s.update(func(c *aiConfig) error {
		if c.TTS.Covers == nil {
			c.TTS.Covers = map[string]string{}
		}
		c.TTS.Covers[role] = link
		return nil
	}); err != nil {
		return err
	}
	return inv.EditText(ctx, "✅ 已给音色 "+role+" 设置封面")
}

func (s *Service) ttsModel(ctx context.Context, inv *command.Invocation, name string) error {
	if name == "" {
		cfg, err := s.read()
		if err != nil {
			return err
		}
		current := cfg.TTS.Model
		if current == "" {
			current = "未指定（接口默认）"
		}
		return inv.Edit(ctx, "当前 TTS 模型："+command.Code(current)+"\n可选如 s3-pro、s3-pro-free、s2.1-pro、s2.1-pro-free、s2-pro。")
	}
	if strings.EqualFold(name, "default") {
		name = ""
	} else if !ttsModelFormat.MatchString(name) {
		return inv.EditText(ctx, "❌ 模型名只能有字母、数字和 . _ -")
	}
	if err := s.update(func(c *aiConfig) error { c.TTS.Model = name; return nil }); err != nil {
		return err
	}
	if name == "" {
		return inv.EditText(ctx, "✅ TTS 模型交给接口决定")
	}
	return inv.Edit(ctx, "✅ TTS 模型设为 "+command.Code(name))
}

func (s *Service) ttsSpeakVerbatim(ctx context.Context, inv *command.Invocation, song bool) error {
	cfg, err := s.read()
	if err != nil {
		return err
	}
	selfID := strconv.FormatInt(inv.Client.SelfID(), 10)
	apiKey, _, _ := cfg.ttsAccount(selfID)
	if apiKey == "" {
		return inv.Edit(ctx, "❌ 还没设 Fish Audio API Key，先发 "+command.Code(inv.Prefix+"ai t key 你的密钥"))
	}
	role, voiceID, _ := cfg.effectiveTTSVoice(selfID)
	var title, artist, text string
	if song {
		title, artist, text = inv.Arg(2), inv.Arg(3), strings.TrimSpace(inv.Rest(4))
		if title == "" || artist == "" {
			return inv.EditText(ctx, "用法："+inv.Prefix+"ai t song 歌名 歌手 文本")
		}
	} else {
		var voiceTok string
		voiceTok, text = extractVoiceFlag(questionText(inv, 2))
		if voiceTok != "" {
			vName, vID, ok := cfg.resolveVoiceByNameOrIndex(voiceTok, true)
			if !ok {
				return kit.Fail("未找到音色：" + voiceTok)
			}
			role, voiceID = vName, vID
		}
	}
	var reply *bot.Message
	if inv.Message.ReplyToID != 0 {
		if r, err := inv.Client.GetReply(ctx, inv.Message); err == nil && r != nil {
			reply = r
			if text == "" {
				text = r.Text
			}
		}
	}
	if text == "" {
		return inv.Edit(ctx, ttsHelp(inv.Prefix))
	}
	text = cleanSpokenText(text)
	if text == "" {
		return inv.EditText(ctx, "❌ 去掉表情和符号之后没有能念的字了")
	}
	if count := utf8.RuneCountInString(text); count > ttsMaxText {
		return inv.EditText(ctx, fmt.Sprintf("❌ 太长了：%d 字，一次最多 %d 字", count, ttsMaxText))
	}
	if err := inv.EditText(ctx, "🔊 "+role+" 正在念…"); err != nil {
		return err
	}
	audio, err := synthesizeFish(ctx, cfg.TTS.Model, apiKey, voiceID, text)
	if err != nil {
		return err
	}
	return s.deliverFishAudio(ctx, inv, cfg, audio, song, title, artist, role, replyAnchor(inv.Message, reply))
}

func resolveTTSPersonaAndVoice(cfg aiConfig, selfID, inlinePersona, inlineVoice, rawArgs string) (label, voicePrompt, voiceName, voiceID, instruction string) {
	voices := cfg.ttsVoices()
	effName, effID, isFixed := cfg.effectiveTTSVoice(selfID)
	rest := strings.TrimSpace(rawArgs)

	applyPersonaVoice := func(pName string, p aiPersona) (string, string) {
		if isFixed {
			return effName, effID
		}
		if p.Voice != "" {
			if id, exists := voices[p.Voice]; exists {
				return p.Voice, id
			}
		}
		if mName, mID, ok := autoMatchVoice(pName, p.Prompt+" "+p.VoicePrompt, voices); ok {
			return mName, mID
		}
		return effName, effID
	}

	first, tail := nextToken(rest)
	cleanFirst := strings.TrimPrefix(first, "@")

	switch {
	case inlinePersona != "":
		if pName, p, ok := cfg.resolvePersona(inlinePersona); ok {
			label = pName
			voicePrompt = p.VoicePrompt
			if voicePrompt == "" {
				voicePrompt = builtinPersonas[0].VoicePrompt
			}
			voiceName, voiceID = applyPersonaVoice(pName, p)
			instruction = rest
		}
	case cleanFirst != "":
		// 1) 优先匹配人设（御姐/萝莉/正常/油腻大叔/毒舌/嘴臭/绿茶/相声/中二/自定义）
		if pName, p, ok := cfg.resolvePersona(cleanFirst); ok {
			label = pName
			voicePrompt = p.VoicePrompt
			if voicePrompt == "" {
				voicePrompt = builtinPersonas[0].VoicePrompt
			}
			voiceName, voiceID = applyPersonaVoice(pName, p)
			instruction = strings.TrimSpace(tail)
			break
		}
		// 2) 再匹配 Fish Audio 音色名（郭德纲/刘晓艳/丁真/曼波/DIO/雷军等）
		if vName, vID, ok := cfg.resolveVoiceByNameOrIndex(cleanFirst, false); ok {
			label = vName
			voicePrompt = "你是「" + vName + "」，请完全代入该角色的经典说话语气、口头禅与人设进行口语回复或回怼。控制在2-3句短话内，不要输出任何Markdown、列表、星号、表情包或括号动作描写。"
			voiceName, voiceID = vName, vID
			instruction = strings.TrimSpace(tail)
		}
	}

	// 3) 都没有显式指定：沿用当前全局人设 / 全局 prompt + effectiveTTSVoice
	if label == "" {
		if cfg.ActivePersona != "" {
			if pName, p, ok := cfg.resolvePersona(cfg.ActivePersona); ok {
				label = pName
				voicePrompt = p.VoicePrompt
				if voicePrompt == "" {
					voicePrompt = builtinPersonas[0].VoicePrompt
				}
				voiceName, voiceID = effName, effID
				instruction = rest
			}
		}
		if label == "" {
			label = "正常"
			voicePrompt = builtinPersonas[0].VoicePrompt
			if strings.TrimSpace(cfg.Prompt) != "" {
				voicePrompt = strings.TrimSpace(cfg.Prompt) + "\n\n【语音输出要求】请直接用口语化的2-3句短话回复或回怼，禁止输出任何Markdown、列表、星号、表情包或括号动作描写。"
			}
			voiceName, voiceID = effName, effID
			instruction = rest
		}
	}

	// 4) 显式 -v 音色参数优先级最高（仅本次生效）
	if inlineVoice != "" {
		if vName, vID, ok := cfg.resolveVoiceByNameOrIndex(inlineVoice, true); ok {
			voiceName, voiceID = vName, vID
		}
	}
	return label, voicePrompt, voiceName, voiceID, instruction
}

func (s *Service) ttsSmartReply(ctx context.Context, inv *command.Invocation) error {
	cfg, err := s.read()
	if err != nil {
		return err
	}
	selfID := strconv.FormatInt(inv.Client.SelfID(), 10)
	apiKey, _, _ := cfg.ttsAccount(selfID)
	if apiKey == "" {
		return inv.Edit(ctx, "❌ 还没设 Fish Audio API Key，先发 "+command.Code(inv.Prefix+"ai t key 你的密钥"))
	}

	raw := questionText(inv, 1)
	voiceFlag, withoutVoice := extractVoiceFlag(raw)
	if voiceFlag != "" {
		if _, _, ok := cfg.resolveVoiceByNameOrIndex(voiceFlag, true); !ok {
			return kit.Fail("未找到音色：" + voiceFlag)
		}
	}
	mod := parseModifiers(cfg, withoutVoice)
	label, voicePrompt, voiceName, voiceID, instruction := resolveTTSPersonaAndVoice(cfg, selfID, mod.Persona, voiceFlag, mod.Text)

	var reply *bot.Message
	if inv.Message.ReplyToID != 0 {
		if r, rerr := inv.Client.GetReply(ctx, inv.Message); rerr == nil && r != nil {
			reply = r
		}
	}

	if reply == nil && instruction == "" {
		return inv.Edit(ctx, ttsHelp(inv.Prefix))
	}

	var chainMsgs []*bot.Message
	var chainLines []string
	if reply != nil {
		chainMsgs = append(chainMsgs, reply)
		sender := inv.Client.Peers().Title(reply.Sender)
		if sender == "" {
			sender = "对方"
		}
		txt := reply.Text
		if q := strings.TrimSpace(inv.Message.QuoteText); q != "" {
			txt = q
		}
		if cleaned := cleanAIContextText(txt); cleaned != "" {
			chainLines = append(chainLines, sender+": "+cleaned)
		}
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
			pSender := inv.Client.Peers().Title(prev.Sender)
			if pSender == "" {
				pSender = "群友"
			}
			if cleaned := cleanAIContextText(prev.Text); cleaned != "" {
				chainLines = append(chainLines, pSender+": "+cleaned)
			}
			cur = prev
		}
		slices.Reverse(chainLines)
	}

	fromReply, _ := collectImages(ctx, inv.Client, reply)
	fromOwn, _ := collectImages(ctx, inv.Client, inv.Message)
	images := mergeImages(fromReply, fromOwn)
	attachMsgs := append([]*bot.Message{inv.Message}, chainMsgs...)
	atts := collectAttachments(ctx, inv.Client, attachMsgs...)

	var userParts []string
	if len(chainLines) > 0 {
		userParts = append(userParts, "对话上下文（从旧到新，最后一条是你主要回应/回怼的对象）：\n"+strings.Join(chainLines, "\n"))
	}
	if atts.textBlock != "" {
		userParts = append(userParts, atts.textBlock)
	}
	if instruction != "" {
		userParts = append(userParts, "补充要求/你想说的话题：\n"+instruction)
	} else {
		userParts = append(userParts, "请结合以上上下文，直接用你的角色人设口语化回复或回怼最后一条消息。")
	}
	userText := strings.Join(userParts, "\n\n")

	sel, err := cfg.applySelectionOverride(cfg.selection("chat"), mod.Tag, mod.Model)
	if err != nil {
		return err
	}
	options := chatOptions{images: images.images, maxOutputTokens: 350}
	if len(atts.audios) > 0 {
		if prov, ok := cfg.Configs[sel.Tag]; ok && resolveProviderType(prov) == "gemini" {
			options.audios = atts.audios
		} else if tr, trErr := transcribeAudio(ctx, cfg, sel, atts.audios[0]); trErr == nil && tr != "" {
			userText += "\n\n[对方语音内容]: " + tr
		}
	}

	if err := inv.EditText(ctx, "🎭 正在构思台词（"+label+"）…"); err != nil {
		return err
	}
	aiReply, _, _, err := askWithFallback(ctx, cfg, sel, false, mod.Tag != "", userText, voicePrompt, options, nil)
	if err != nil {
		return err
	}
	spoken := sanitizeAIReplyForTTS(aiReply)
	if spoken == "" {
		return kit.Fail("AI 生成的台词过滤后为空，请重试")
	}
	if err := inv.EditText(ctx, "🔊 "+voiceName+" 正在发声…"); err != nil {
		return err
	}
	audio, err := synthesizeFish(ctx, cfg.TTS.Model, apiKey, voiceID, spoken)
	if err != nil {
		return err
	}
	return s.deliverFishAudio(ctx, inv, cfg, audio, false, "", "", voiceName, replyAnchor(inv.Message, reply))
}

func (s *Service) deliverFishAudio(ctx context.Context, inv *command.Invocation, cfg aiConfig, audio []byte, song bool, title, artist, role string, anchor int) error {
	directory, err := os.MkdirTemp("", "laowangbot-tts-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(directory)
	peer, err := inv.Client.InputPeer(inv.Message.Peer)
	if err != nil {
		return err
	}
	var options bot.DocumentOptions
	var data []byte
	if song {
		data, err = media.TaggedMP3(ctx, directory, audio, media.Tags{
			Title:  title,
			Artist: artist,
			Album:  role,
			Cover:  downloadCover(ctx, cfg.ttsCover(role)),
		})
		if err != nil {
			return kit.Fail("音频处理失败：" + command.Brief(err))
		}
		options = bot.DocumentOptions{
			Name:     title + ".mp3",
			MimeType: "audio/mpeg",
			Caption:  command.Escape(title + " - " + artist),
			Attributes: []tg.DocumentAttributeClass{
				&tg.DocumentAttributeAudio{
					Title:     title,
					Performer: artist,
					Duration:  media.Duration(ctx, directory, "song.mp3"),
				},
			},
		}
	} else {
		data, err = media.VoiceOgg(ctx, directory, audio)
		if err != nil {
			return kit.Fail("音频处理失败：" + command.Brief(err))
		}
		options = bot.DocumentOptions{
			Name:     "voice.ogg",
			MimeType: "audio/ogg",
			Attributes: []tg.DocumentAttributeClass{
				&tg.DocumentAttributeAudio{
					Voice:    true,
					Duration: media.Duration(ctx, directory, "voice.ogg"),
				},
			},
		}
	}
	options.ReplyTo = anchor
	if err := inv.Client.SendDocumentWith(ctx, peer, data, options); err != nil {
		return err
	}
	return inv.Client.DeleteMessage(ctx, inv.Message)
}
