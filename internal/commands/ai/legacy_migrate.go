package ai

import (
	"encoding/json"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// legacySumProvider 对应旧版 data/sum.json 里的服务商结构。
type legacySumProvider struct {
	Name    string `json:"name"`
	BaseURL string `json:"base_url"`
	APIKey  string `json:"api_key"`
	Model   string `json:"model"`
	Type    string `json:"type,omitempty"`
}

// legacySumAIConfig 对应旧版 data/sum.json 里的 aiConfig 结构。
type legacySumAIConfig struct {
	Providers              map[string]legacySumProvider `json:"providers"`
	DefaultProvider        string                       `json:"default_provider,omitempty"`
	DefaultPrompt          string                       `json:"default_prompt,omitempty"`
	DefaultSpoiler         bool                         `json:"default_spoiler"`
	DefaultTimeout         int                          `json:"default_timeout,omitempty"`
	DefaultReasoningEffort string                       `json:"default_reasoning_effort,omitempty"`
	DefaultServiceTier     string                       `json:"default_service_tier,omitempty"`
	ReplyMode              bool                         `json:"reply_mode"`
	MaxOutputLength        int                          `json:"max_output_length"`
	LinkPreview            bool                         `json:"link_preview"`
	AIMigrated             bool                         `json:"aiMigrated,omitempty"`
}

// legacySumDB 对应旧版 data/sum.json 顶层结构。
type legacySumDB struct {
	Seq               json.Number       `json:"seq"`
	Tasks             []aiSummaryTask   `json:"tasks"`
	AIConfig          legacySumAIConfig `json:"aiConfig"`
	DefaultPushTarget string            `json:"defaultPushTarget,omitempty"`
}

// legacyTTSDoc 对应旧版 data/t.json 顶层结构。
type legacyTTSDoc struct {
	Users  map[string]aiTTSUser `json:"users"`
	Roles  map[string]string    `json:"roles"`
	Covers map[string]string    `json:"covers,omitempty"`
	Model  string               `json:"model,omitempty"`
}

var (
	legacyTagBad  = regexp.MustCompile(`[^A-Za-z0-9._-]`)
	legacyDashRun = regexp.MustCompile(`-+`)
	legacyRespMod = regexp.MustCompile(`(?i)^(gpt-[5-9]|o[1-9])`)
)

func sanitizeLegacyTag(name string, index int) string {
	tag := strings.Trim(legacyDashRun.ReplaceAllString(legacyTagBad.ReplaceAllString(strings.TrimSpace(name), "-"), "-"), "-")
	if tag == "" {
		tag = "sum-" + strconv.Itoa(index+1)
	}
	if len(tag) > 64 {
		tag = tag[:64]
	}
	return tag
}

func mapLegacySumProtocol(provider legacySumProvider) (rawURL, kind string, responses bool) {
	rawURL = strings.TrimSpace(provider.BaseURL)
	lowerType := strings.ToLower(strings.TrimSpace(provider.Type))
	lowerModel := strings.ToLower(strings.TrimSpace(provider.Model))
	parsed, err := url.Parse(rawURL)
	host := ""
	if err == nil {
		host = strings.ToLower(parsed.Hostname())
	}
	switch {
	case lowerType == "gemini" || strings.HasPrefix(lowerModel, "gemini") || host == "generativelanguage.googleapis.com":
		if err == nil && (parsed.Path == "" || parsed.Path == "/") {
			rawURL = parsed.Scheme + "://" + parsed.Host + "/v1beta"
		}
		return rawURL, "gemini", false
	case lowerType == "anthropic" || strings.HasPrefix(lowerModel, "claude") || host == "api.anthropic.com":
		return rawURL, "anthropic", false
	case lowerType == "responses":
		return rawURL, "openai-compatible", true
	default:
		kind = "openai-compatible"
		if host == "api.openai.com" {
			kind = "openai"
		}
		return rawURL, kind, legacyRespMod.MatchString(lowerModel)
	}
}

// migrateLegacyData 自动将旧版 data/sum.json 和 data/t.json 合并到 data/ai.json，
// 保证升级后现有配置、定时任务、Fish Audio Key、音色与封面无需重新配置。
func (s *Service) migrateLegacyData() {
	if s == nil || s.a == nil {
		return
	}
	dataDir := s.a.DataDir()
	if dataDir == "" {
		return
	}
	s.migrateLegacySum(filepath.Join(dataDir, "sum.json"))
	s.migrateLegacyTTS(filepath.Join(dataDir, "t.json"))
}

func (s *Service) migrateLegacySum(path string) {
	cfg, err := s.read()
	if err != nil || cfg.SumMigrated {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) && s.a != nil && s.a.Logger != nil {
			s.a.Logger.Warn("ai.migrate_sum_read_failed", slog.String("error", err.Error()))
		}
		return
	}
	var legacy legacySumDB
	if err := json.Unmarshal(raw, &legacy); err != nil {
		if s.a != nil && s.a.Logger != nil {
			s.a.Logger.Warn("ai.migrate_sum_parse_failed", slog.String("error", err.Error()))
		}
		return
	}
	names := make([]string, 0, len(legacy.AIConfig.Providers))
	for name := range legacy.AIConfig.Providers {
		names = append(names, name)
	}
	sort.Strings(names)

	tagMap := map[string]string{}
	for idx, origName := range names {
		provider := legacy.AIConfig.Providers[origName]
		if strings.TrimSpace(provider.BaseURL) == "" || strings.TrimSpace(provider.APIKey) == "" {
			continue
		}
		rawURL, kind, responses := mapLegacySumProtocol(provider)
		models := map[string]string{}
		if m := strings.TrimSpace(provider.Model); m != "" {
			models["chat"] = m
		}
		actualTag, _, importErr := s.ImportProvider(ProviderImport{
			Tag:       sanitizeLegacyTag(origName, idx),
			URL:       rawURL,
			Key:       provider.APIKey,
			Type:      kind,
			Responses: responses,
			Models:    models,
		})
		if importErr != nil {
			if s.a != nil && s.a.Logger != nil {
				s.a.Logger.Warn("ai.migrate_sum_provider_skipped", slog.String("name", origName), slog.String("error", importErr.Error()))
			}
			continue
		}
		tagMap[origName] = actualTag
	}

	timeoutSec := 60
	if v := legacy.AIConfig.DefaultTimeout; v >= 10 && v <= 300 {
		timeoutSec = v
	} else if v > 300 {
		timeoutSec = max(10, v/1000)
	}

	_ = s.update(func(c *aiConfig) error {
		if c.SumMigrated {
			return nil
		}
		if def := strings.TrimSpace(legacy.AIConfig.DefaultProvider); def != "" {
			if mapped, ok := tagMap[def]; ok {
				c.Summary.DefaultTag = mapped
			} else if _, exists := c.Configs[def]; exists {
				c.Summary.DefaultTag = def
			}
		}
		if c.CurrentChatTag == "" && c.Summary.DefaultTag != "" {
			if prov, ok := c.Configs[c.Summary.DefaultTag]; ok && prov.Models["chat"] != "" {
				c.CurrentChatTag = c.Summary.DefaultTag
				c.CurrentChatModel = prov.Models["chat"]
			}
		}
		if len(legacy.Seq) > 0 && string(legacy.Seq) != `""` {
			c.Summary.Seq = legacy.Seq
		}
		if legacy.DefaultPushTarget != "" && c.Summary.DefaultPushTarget == "" {
			c.Summary.DefaultPushTarget = legacy.DefaultPushTarget
		}
		c.Summary.DefaultSpoiler = legacy.AIConfig.DefaultSpoiler
		c.Summary.ReplyMode = legacy.AIConfig.ReplyMode
		c.Summary.LinkPreview = legacy.AIConfig.LinkPreview
		if legacy.AIConfig.MaxOutputLength > 0 {
			c.Summary.MaxOutputLength = legacy.AIConfig.MaxOutputLength
		}
		c.Summary.DefaultTimeoutSec = timeoutSec
		if p := strings.TrimSpace(legacy.AIConfig.DefaultPrompt); p != "" && p != sumDefaultPrompt {
			c.Summary.DefaultPrompt = p
		}
		if len(legacy.Tasks) > 0 {
			tasks := make([]aiSummaryTask, len(legacy.Tasks))
			copy(tasks, legacy.Tasks)
			for i := range tasks {
				if mapped, ok := tagMap[tasks[i].AIProvider]; ok {
					tasks[i].AIProvider = mapped
				}
			}
			c.Summary.Tasks = tasks
		}
		c.SumMigrated = true
		return nil
	})
}

func (s *Service) migrateLegacyTTS(path string) {
	cfg, err := s.read()
	if err != nil || cfg.TTSMigrated {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) && s.a != nil && s.a.Logger != nil {
			s.a.Logger.Warn("ai.migrate_tts_read_failed", slog.String("error", err.Error()))
		}
		return
	}
	var legacy legacyTTSDoc
	if err := json.Unmarshal(raw, &legacy); err != nil {
		if s.a != nil && s.a.Logger != nil {
			s.a.Logger.Warn("ai.migrate_tts_parse_failed", slog.String("error", err.Error()))
		}
		return
	}
	_ = s.update(func(c *aiConfig) error {
		if c.TTSMigrated {
			return nil
		}
		if c.TTS.Voices == nil {
			c.TTS.Voices = map[string]string{}
		}
		if c.TTS.Covers == nil {
			c.TTS.Covers = map[string]string{}
		}
		for name, id := range legacy.Roles {
			if _, exists := c.TTS.Voices[name]; !exists {
				c.TTS.Voices[name] = id
			}
		}
		for name, link := range legacy.Covers {
			if _, exists := c.TTS.Covers[name]; !exists {
				c.TTS.Covers[name] = link
			}
		}
		if c.TTS.Model == "" && legacy.Model != "" {
			c.TTS.Model = legacy.Model
		}
		if len(legacy.Users) > 0 {
			if c.TTS.LegacyUsers == nil {
				c.TTS.LegacyUsers = map[string]aiTTSUser{}
			}
			for uid, u := range legacy.Users {
				c.TTS.LegacyUsers[uid] = u
			}
			if c.TTS.APIKey == "" {
				keys := make([]string, 0, len(legacy.Users))
				for uid := range legacy.Users {
					keys = append(keys, uid)
				}
				sort.Strings(keys)
				for _, uid := range keys {
					u := legacy.Users[uid]
					if strings.TrimSpace(u.APIKey) != "" {
						c.TTS.APIKey = u.APIKey
						if c.TTS.DefaultVoice == "" {
							c.TTS.DefaultVoice = u.DefaultRole
						}
						if c.TTS.DefaultID == "" {
							c.TTS.DefaultID = u.DefaultRoleID
						}
						break
					}
				}
			}
		}
		c.TTSMigrated = true
		return nil
	})
}
