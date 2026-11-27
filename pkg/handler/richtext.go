package handler

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/korotovsky/slack-mcp-server/pkg/provider/edge"
)

// Text cells take markdown: [label](url) and bare URLs become links, <@U…>/<#C…> mentions,
// **bold**, _italic_, `code`, ~~strike~~, and lines starting "• ", "- ", "* " or "1. " become lists.

const escapable = "\\[]()*_~`<>•-"

var (
	listItemRe  = regexp.MustCompile(`^( *)(•|-|\*|(\d{1,3})\.) (.*)$`)
	mdLinkRe    = regexp.MustCompile(`^\[([^\]\n]+)\]\(((?:https?://|mailto:)[^\s()\\]+)\)`)
	bareURLRe   = regexp.MustCompile(`^https?://[^\s<>\\]+`)
	userRefRe   = regexp.MustCompile(`^<@([UW][A-Z0-9]+)>`)
	chanRefRe   = regexp.MustCompile(`^<#([CG][A-Z0-9]+)(?:\|[^>]*)?>`)
	broadcastRe = regexp.MustCompile(`^<!(here|channel|everyone)>`)
)

func plainRichText(s string) []any {
	if s == "" {
		return []any{}
	}
	return []any{map[string]any{
		"type": "rich_text",
		"elements": []any{map[string]any{
			"type":     "rich_text_section",
			"elements": []any{map[string]any{"type": "text", "text": s}},
		}},
	}}
}

func markdownToRichText(s string) []any {
	if s == "" {
		return []any{}
	}
	var (
		blocks  []any
		section []string
		list    map[string]any
	)
	flushSection := func(beforeList bool) {
		if len(section) == 0 {
			return
		}
		text := strings.Join(section, "\n")
		section = nil
		if beforeList {
			text += "\n"
		}
		if text == "" {
			return
		}
		blocks = append(blocks, map[string]any{"type": "rich_text_section", "elements": parseInline(text)})
	}
	for _, line := range strings.Split(s, "\n") {
		m := listItemRe.FindStringSubmatch(line)
		if m == nil {
			list = nil
			section = append(section, line)
			continue
		}
		flushSection(true)
		indent, style := min(len(m[1])/2, 8), "bullet"
		if m[3] != "" {
			style = "ordered"
		}
		if list == nil || list["style"] != style || list["indent"] != indent {
			list = map[string]any{"type": "rich_text_list", "style": style, "indent": indent, "elements": []any{}}
			if n, _ := strconv.Atoi(m[3]); n > 1 {
				list["offset"] = n - 1
			}
			blocks = append(blocks, list)
		}
		list["elements"] = append(list["elements"].([]any), map[string]any{"type": "rich_text_section", "elements": parseInline(m[4])})
	}
	flushSection(false)
	if len(blocks) == 0 {
		return []any{}
	}
	return []any{map[string]any{"type": "rich_text", "elements": blocks}}
}

func wordEdge(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }

// styledSpan finds "<mark>text<mark>" at s[i:], returning the inner text and the index after it.
func styledSpan(s string, i int, mark string) (string, int, bool) {
	if !strings.HasPrefix(s[i:], mark) {
		return "", 0, false
	}
	rest := s[i+len(mark):]
	end := strings.Index(rest, mark)
	if end <= 0 {
		return "", 0, false
	}
	inner := rest[:end]
	if strings.TrimSpace(inner) != inner || strings.Contains(inner, "\n") {
		return "", 0, false
	}
	after := i + len(mark) + end + len(mark)
	if mark == "_" {
		prev, _ := utf8.DecodeLastRuneInString(s[:i])
		next, _ := utf8.DecodeRuneInString(s[after:])
		if (i > 0 && !wordEdge(prev)) || (after < len(s) && !wordEdge(next)) {
			return "", 0, false
		}
	}
	return inner, after, true
}

func parseInline(s string) []any {
	var (
		out []any
		buf strings.Builder
	)
	flush := func() {
		if buf.Len() > 0 {
			out = append(out, map[string]any{"type": "text", "text": buf.String()})
			buf.Reset()
		}
	}
	styles := []struct{ mark, key string }{{"**", "bold"}, {"~~", "strike"}, {"`", "code"}, {"_", "italic"}}
	for i := 0; i < len(s); {
		rest := s[i:]
		if rest[0] == '\\' && len(rest) > 1 {
			if r, n := utf8.DecodeRuneInString(rest[1:]); strings.ContainsRune(escapable, r) {
				buf.WriteRune(r)
				i += 1 + n
				continue
			}
		}
		if m := mdLinkRe.FindStringSubmatch(rest); m != nil {
			flush()
			out = append(out, map[string]any{"type": "link", "url": m[2], "text": m[1]})
			i += len(m[0])
			continue
		}
		if prev, _ := utf8.DecodeLastRuneInString(s[:i]); i == 0 || wordEdge(prev) {
			if u := bareURLRe.FindString(rest); u != "" {
				u = trimURL(u)
				flush()
				out = append(out, map[string]any{"type": "link", "url": u})
				i += len(u)
				continue
			}
		}
		if m := userRefRe.FindStringSubmatch(rest); m != nil {
			flush()
			out = append(out, map[string]any{"type": "user", "user_id": m[1]})
			i += len(m[0])
			continue
		}
		if m := chanRefRe.FindStringSubmatch(rest); m != nil {
			flush()
			out = append(out, map[string]any{"type": "channel", "channel_id": m[1]})
			i += len(m[0])
			continue
		}
		if m := broadcastRe.FindStringSubmatch(rest); m != nil {
			flush()
			out = append(out, map[string]any{"type": "broadcast", "range": m[1]})
			i += len(m[0])
			continue
		}
		matched := false
		for _, st := range styles {
			if inner, after, ok := styledSpan(s, i, st.mark); ok {
				flush()
				out = append(out, map[string]any{"type": "text", "text": inner, "style": map[string]any{st.key: true}})
				i, matched = after, true
				break
			}
		}
		if matched {
			continue
		}
		r, n := utf8.DecodeRuneInString(rest)
		buf.WriteRune(r)
		i += n
	}
	flush()
	return out
}

// trimURL drops sentence punctuation and an unmatched closing paren from a bare URL's end.
func trimURL(u string) string {
	for len(u) > 0 {
		last := u[len(u)-1]
		switch {
		case strings.IndexByte(".,;:!?'\"", last) >= 0:
			u = u[:len(u)-1]
		case last == ')' && strings.Count(u, "(") < strings.Count(u, ")"):
			u = u[:len(u)-1]
		default:
			return u
		}
	}
	return u
}

// richTextToMarkdown renders a text cell as the markdown that writes it back unchanged; when
// plain rendering would re-read as markup, inline markup characters are backslash-escaped.
func richTextToMarkdown(blocks []edge.RichTextBlock) string {
	want := canonicalRichText(blocks)
	plain := renderBlocks(blocks, false)
	if reflect.DeepEqual(canonicalAny(markdownToRichText(plain)), want) {
		return plain
	}
	escaped := renderBlocks(blocks, true)
	if reflect.DeepEqual(canonicalAny(markdownToRichText(escaped)), want) {
		return escaped
	}
	return plain
}

func renderBlocks(blocks []edge.RichTextBlock, escapeAll bool) string {
	parts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		var sb strings.Builder
		for k, e := range b.Elements {
			nextIsList := k+1 < len(b.Elements) && b.Elements[k+1].Type == "rich_text_list"
			switch e.Type {
			case "rich_text_list":
				if k > 0 {
					sb.WriteString("\n")
				}
				for j, item := range e.Elements {
					if j > 0 {
						sb.WriteString("\n")
					}
					sb.WriteString(strings.Repeat("  ", e.Indent))
					if listStyle(e) == "ordered" {
						sb.WriteString(strconv.Itoa(e.Offset+j+1) + ". ")
					} else {
						sb.WriteString("• ")
					}
					sb.WriteString(renderInline(item.Elements, escapeAll))
				}
			case "rich_text_quote":
				sb.WriteString("> " + strings.ReplaceAll(renderInline(e.Elements, escapeAll), "\n", "\n> "))
			case "rich_text_preformatted":
				sb.WriteString("```\n" + renderInline(e.Elements, false) + "\n```")
			default:
				if k > 0 && b.Elements[k-1].Type == "rich_text_list" {
					sb.WriteString("\n")
				}
				text := renderInline(e.Elements, escapeAll)
				if nextIsList {
					text = strings.TrimSuffix(text, "\n")
				}
				sb.WriteString(text)
			}
		}
		parts = append(parts, sb.String())
	}
	return strings.Join(parts, "\n")
}

func listStyle(e edge.RichTextElement) string {
	var s string
	_ = json.Unmarshal(e.Style, &s)
	return s
}

func textStyle(e edge.RichTextElement) map[string]bool {
	m := map[string]bool{}
	_ = json.Unmarshal(e.Style, &m)
	return m
}

func escapeText(s string, all bool) string {
	var sb strings.Builder
	for i, r := range s {
		next, _ := utf8.DecodeRuneInString(s[i+utf8.RuneLen(r):])
		switch {
		case r == '\\' && strings.ContainsRune(escapable, next):
			sb.WriteString(`\\`)
		case all && strings.ContainsRune("[]*_~`<", r):
			sb.WriteRune('\\')
			sb.WriteRune(r)
		default:
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

func renderInline(elems []edge.RichTextElement, escapeAll bool) string {
	var sb strings.Builder
	for _, e := range elems {
		switch e.Type {
		case "text":
			st := textStyle(e)
			t := e.Text
			if st["code"] {
				t = "`" + t + "`"
			} else {
				t = escapeText(t, escapeAll)
			}
			if st["strike"] {
				t = "~~" + t + "~~"
			}
			if st["italic"] {
				t = "_" + t + "_"
			}
			if st["bold"] {
				t = "**" + t + "**"
			}
			sb.WriteString(t)
		case "link":
			if e.Text == "" || e.Text == e.URL {
				sb.WriteString(e.URL)
			} else {
				sb.WriteString("[" + e.Text + "](" + e.URL + ")")
			}
		case "user":
			sb.WriteString("<@" + e.UserID + ">")
		case "channel":
			sb.WriteString("<#" + e.ChannelID + ">")
		case "usergroup":
			sb.WriteString("<!subteam^" + e.UsergroupID + ">")
		case "broadcast":
			sb.WriteString("<!" + e.Range + ">")
		case "emoji":
			sb.WriteString(":" + e.Name + ":")
		default:
			if e.Text != "" {
				sb.WriteString(e.Text)
			} else {
				sb.WriteString(e.Fallback)
			}
		}
	}
	return sb.String()
}

// canonicalRichText reduces stored blocks to the shape markdownToRichText writes, for comparison.
func canonicalRichText(blocks []edge.RichTextBlock) any {
	b, err := json.Marshal(blocks)
	if err != nil {
		return nil
	}
	var v []any
	if err := json.Unmarshal(b, &v); err != nil {
		return nil
	}
	return canonicalAny(v)
}

func canonicalAny(v []any) any {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var blocks []any
	if err := json.Unmarshal(b, &blocks); err != nil {
		return nil
	}
	for _, blk := range blocks {
		m, ok := blk.(map[string]any)
		if !ok {
			continue
		}
		delete(m, "block_id")
		elems, _ := m["elements"].([]any)
		for k, e := range elems {
			em, ok := e.(map[string]any)
			if !ok {
				continue
			}
			for _, key := range []string{"border", "indent", "offset"} {
				if n, ok := em[key].(float64); ok && n == 0 {
					delete(em, key)
				}
			}
			if em["type"] == "rich_text_list" {
				items, _ := em["elements"].([]any)
				for _, it := range items {
					if im, ok := it.(map[string]any); ok {
						im["elements"] = mergeTexts(im["elements"])
					}
				}
				continue
			}
			em["elements"] = mergeTexts(em["elements"])
			if k+1 < len(elems) {
				if nm, ok := elems[k+1].(map[string]any); ok && nm["type"] == "rich_text_list" {
					trimLastNewline(em)
				}
			}
		}
	}
	return blocks
}

func trimLastNewline(section map[string]any) {
	inl, _ := section["elements"].([]any)
	if len(inl) == 0 {
		return
	}
	if last, ok := inl[len(inl)-1].(map[string]any); ok && last["type"] == "text" && last["style"] == nil {
		if t, _ := last["text"].(string); strings.HasSuffix(t, "\n") {
			last["text"] = strings.TrimSuffix(t, "\n")
			if last["text"] == "" {
				section["elements"] = inl[:len(inl)-1]
			}
		}
	}
}

// mergeTexts joins neighbouring unstyled text runs and drops empty ones and link texts equal to the URL.
func mergeTexts(v any) any {
	inl, _ := v.([]any)
	out := make([]any, 0, len(inl))
	for _, e := range inl {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		if m["type"] == "link" && (m["text"] == "" || m["text"] == m["url"]) {
			delete(m, "text")
		}
		if m["type"] == "text" {
			if st, ok := m["style"].(map[string]any); ok && len(st) == 0 {
				delete(m, "style")
			}
			if m["text"] == "" {
				continue
			}
			if n := len(out); n > 0 && m["style"] == nil {
				if p, ok := out[n-1].(map[string]any); ok && p["type"] == "text" && p["style"] == nil {
					p["text"] = fmt.Sprint(p["text"]) + fmt.Sprint(m["text"])
					continue
				}
			}
		}
		out = append(out, m)
	}
	return out
}
