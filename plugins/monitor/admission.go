package monitor

import (
	api "github.com/OrionG-hub/laowangbot/pkg/pluginapi"
	"regexp"
	"strconv"
	"strings"
)

type filterRule struct {
	plain          string
	re             *regexp.Regexp
	passToWorkerRe bool
}

func compileFilterRules(keys []string) []filterRule {
	if len(keys) == 0 {
		return nil
	}
	rules := make([]filterRule, 0, len(keys))
	for _, k := range keys {
		trimmed := strings.TrimSpace(k)
		if len(trimmed) >= 3 && strings.EqualFold(trimmed[:3], "re:") {
			pattern := strings.TrimSpace(trimmed[3:])
			if pattern == "" {
				continue
			}
			// RE2 guarantees linear-time matching with zero backtracking on the update thread.
			// Fall back to worker-side regexp2 only for PCRE-only syntax (lookaround/backref).
			if compiled, err := regexp.Compile("(?i)" + pattern); err == nil {
				rules = append(rules, filterRule{re: compiled})
			} else {
				rules = append(rules, filterRule{passToWorkerRe: true})
			}
			continue
		}
		rules = append(rules, filterRule{plain: strings.ToLower(k)})
	}
	return rules
}

func matchFilterRules(rules []filterRule, rawText, lowerText string) bool {
	for _, rule := range rules {
		if rule.passToWorkerRe {
			return true
		}
		if rule.re != nil {
			if rule.re.MatchString(rawText) {
				return true
			}
			continue
		}
		if strings.Contains(lowerText, rule.plain) {
			return true
		}
	}
	return false
}

// EventFilter snapshots settings under the plugin lock into immutable lookup
// structures. The returned predicate never acquires that lock or performs
// network/backtracking regex work on the update thread.
func (m *Monitor) EventFilter() func(api.Event) bool {
	m.mu.Lock()
	s := m.state.Settings
	isGlobalEnabled := s.IsGlobalEnabled
	monitorAllGroups := s.MonitorAllGroups
	hasTargets := len(s.TargetGroups) > 0
	botID := s.BotID

	excluded := make(map[string]struct{}, len(s.ExcludedGroups))
	for _, id := range s.ExcludedGroups {
		excluded[id] = struct{}{}
	}
	enabled := make(map[string]struct{}, len(s.EnabledGroups))
	for _, id := range s.EnabledGroups {
		enabled[id] = struct{}{}
	}
	groupUsers := make(map[string]map[string]struct{}, len(s.GroupUsers))
	for gid, users := range s.GroupUsers {
		if len(users) == 0 {
			continue
		}
		set := make(map[string]struct{}, len(users))
		for _, u := range users {
			set[u] = struct{}{}
		}
		groupUsers[gid] = set
	}
	globalRules := compileFilterRules(s.Keywords)
	groupRules := make(map[string][]filterRule, len(s.GroupKeywords))
	for gid, kws := range s.GroupKeywords {
		if compiled := compileFilterRules(kws); len(compiled) > 0 {
			groupRules[gid] = compiled
		}
	}
	m.mu.Unlock()

	return func(e api.Event) bool {
		if stale(e) {
			return false
		}
		if strings.HasPrefix(e.Text, ".monitor sync ") {
			return true
		}
		if strings.HasPrefix(e.Text, ".") || !isGlobalEnabled || !hasTargets {
			return false
		}
		id1 := e.ChatID
		id2 := ""
		if !strings.HasPrefix(id1, "-") {
			id2 = "-100" + id1
		}
		if _, ex := excluded[id1]; ex {
			return false
		}
		if id2 != "" {
			if _, ex := excluded[id2]; ex {
				return false
			}
		}
		allowed := monitorAllGroups
		if !allowed {
			_, allowed = enabled[id1]
			if !allowed && id2 != "" {
				_, allowed = enabled[id2]
			}
		}
		if !allowed {
			return false
		}
		// Older hosts without snapshots may have button keywords absent in e.Text.
		if e.Message == nil {
			return true
		}
		sender := e.Message.SenderID
		if sender == "" {
			sender = strconv.FormatInt(e.SenderID, 10)
		}
		if botID != "" && sender == botID {
			return false
		}
		if set := groupUsers[id1]; set != nil {
			if _, ok := set[sender]; ok {
				return true
			}
		}
		if id2 != "" {
			if set := groupUsers[id2]; set != nil {
				if _, ok := set[sender]; ok {
					return true
				}
			}
		}
		rawText := e.Message.Text
		if len(e.Message.Buttons) > 0 {
			var b strings.Builder
			b.WriteString(rawText)
			for _, btn := range e.Message.Buttons {
				b.WriteByte(' ')
				b.WriteString(btn.Text)
			}
			rawText = b.String()
		}
		lowerText := strings.ToLower(rawText)
		if matchFilterRules(globalRules, rawText, lowerText) {
			return true
		}
		if rules := groupRules[id1]; len(rules) > 0 && matchFilterRules(rules, rawText, lowerText) {
			return true
		}
		if id2 != "" {
			if rules := groupRules[id2]; len(rules) > 0 && matchFilterRules(rules, rawText, lowerText) {
				return true
			}
		}
		return false
	}
}
