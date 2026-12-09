package command

import (
	"strings"

	"github.com/OrionG-hub/laowangbot/internal/bot"
)

// Escape 把不可信的文本转义成能安全放进 HTML 的形式。
func Escape(value string) string { return bot.Escape(value) }

// Code 用 <code> 包住转义后的文本。
func Code(value string) string { return bot.Code(value) }

// Bold 用 <b> 包住转义后的文本。
func Bold(value string) string { return bot.Bold(value) }

// EscapedPages 把纯文本分页，每页转义后的 HTML 不超过 limit 个字符，
// 不会把一个字符拆开。每一页都已经转义过。
func EscapedPages(text string, limit int) []string {
	var pages []string
	var page strings.Builder
	for _, r := range text {
		escaped := Escape(string(r))
		if page.Len()+len(escaped) > limit {
			pages = append(pages, page.String())
			page.Reset()
		}
		page.WriteString(escaped)
	}
	if page.Len() > 0 || len(pages) == 0 {
		pages = append(pages, page.String())
	}
	return pages
}

var htmlTags = map[string]bool{"b": true, "strong": true, "i": true, "em": true, "u": true, "ins": true, "s": true,
	"strike": true, "del": true, "code": true, "pre": true, "a": true, "blockquote": true, "tg-spoiler": true}

// HTMLPages 把 HTML 分成每页最多 limit 个字符，在每页末尾闭合还开着的
// 标签，到下一页再重新打开。格式不对的标记按可见文本显示。
func HTMLPages(text string, limit int) []string {
	type open struct{ name, tag string }
	var pages []string
	var stack []open
	var page strings.Builder
	visible := false
	closingLen := 0
	writeClosing := func(b *strings.Builder) {
		for index := len(stack) - 1; index >= 0; index-- {
			b.WriteString("</")
			b.WriteString(stack[index].name)
			b.WriteByte('>')
		}
	}
	flush := func() {
		if visible {
			writeClosing(&page)
			pages = append(pages, page.String())
		}
		page.Reset()
		for _, tag := range stack {
			page.WriteString(tag.tag)
		}
		visible = false
	}
	appendToken := func(token string, content bool) {
		if page.Len()+len(token)+closingLen > limit {
			flush()
		}
		page.WriteString(token)
		visible = visible || content
	}
	for _, token := range tokenizeHTML(text) {
		if strings.HasPrefix(token, "</") && strings.HasSuffix(token, ">") {
			name := strings.ToLower(strings.TrimSpace(token[2 : len(token)-1]))
			if len(stack) > 0 && stack[len(stack)-1].name == name {
				page.WriteString("</")
				page.WriteString(name)
				page.WriteByte('>')
				closingLen -= len(name) + 3
				stack = stack[:len(stack)-1]
				continue
			}
		}
		if strings.HasPrefix(token, "<") && strings.HasSuffix(token, ">") && !strings.HasPrefix(token, "</") && len(token) < 1000 && len(stack) < 16 {
			body := token[1 : len(token)-1]
			name, attrs, _ := strings.Cut(body, " ")
			name = strings.ToLower(name)
			if htmlTags[name] {
				attrs = strings.TrimSpace(attrs)
				valid := attrs == ""
				switch name {
				case "a":
					valid = strings.HasPrefix(attrs, "href=\"") && strings.HasSuffix(attrs, "\"") && (strings.HasPrefix(attrs, "href=\"http") || strings.HasPrefix(attrs, "href=\"tg://"))
				case "blockquote":
					valid = attrs == "" || attrs == "expandable"
				}
				if valid {
					tagCloseLen := len(name) + 3
					if page.Len()+len(token)+closingLen+tagCloseLen > limit {
						flush()
					}
					page.WriteString(token)
					stack = append(stack, open{name: name, tag: token})
					closingLen += tagCloseLen
					continue
				}
			}
		}
		if isEntity(token) {
			appendToken(token, true)
			continue
		}
		for _, r := range token {
			switch r {
			case '&':
				appendToken("&amp;", true)
			case '<':
				appendToken("&lt;", true)
			case '>':
				appendToken("&gt;", true)
			case '"':
				appendToken("&quot;", true)
			default:
				var buf [4]byte
				n := encodeRune(buf[:], r)
				if page.Len()+n+closingLen > limit {
					flush()
				}
				page.Write(buf[:n])
				visible = true
			}
		}
	}
	flush()
	if len(pages) == 0 {
		return []string{""}
	}
	return pages
}

func encodeRune(p []byte, r rune) int {
	if uint32(r) < 0x80 {
		p[0] = byte(r)
		return 1
	}
	return copy(p, string(r))
}

func isEntity(token string) bool {
	if !strings.HasPrefix(token, "&") || !strings.HasSuffix(token, ";") {
		return false
	}
	switch strings.ToLower(token[1 : len(token)-1]) {
	case "amp", "lt", "gt", "quot", "apos":
		return true
	}
	body := token[1 : len(token)-1]
	if strings.HasPrefix(body, "#x") || strings.HasPrefix(body, "#X") {
		return len(body) > 2
	}
	return strings.HasPrefix(body, "#") && len(body) > 1
}

// tokenizeHTML 把文本切成标签、实体和连续的普通文本。
func tokenizeHTML(text string) []string {
	var tokens []string
	for index := 0; index < len(text); {
		switch text[index] {
		case '<':
			end := strings.IndexByte(text[index:], '>')
			if end < 0 {
				tokens = append(tokens, text[index:index+1])
				index++
				continue
			}
			tokens = append(tokens, text[index:index+end+1])
			index += end + 1
		case '&':
			end := strings.IndexByte(text[index:], ';')
			if end < 0 || end > 12 {
				tokens = append(tokens, text[index:index+1])
				index++
				continue
			}
			candidate := text[index : index+end+1]
			if isEntity(candidate) {
				tokens = append(tokens, candidate)
				index += end + 1
			} else {
				tokens = append(tokens, "&")
				index++
			}
		default:
			end := strings.IndexAny(text[index:], "<&")
			if end < 0 {
				tokens = append(tokens, text[index:])
				index = len(text)
			} else {
				tokens = append(tokens, text[index:index+end])
				index += end
			}
		}
	}
	return tokens
}
