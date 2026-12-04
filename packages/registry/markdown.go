package main

// A small markdown renderer for package readmes, standard library only. Everything a package says is escaped:
// raw HTML shows as text, links keep only http(s), mailto and relative addresses, and images show as links so a
// readme can't make the viewer's browser fetch from elsewhere.
//
// Blocks: ATX and setext headings, paragraphs, fenced and indented code, block quotes, rules, bullet and numbered
// lists (nested by indent), and pipe tables. Inline: code spans, **strong**, *em*, ~~strike~~, links, autolinks
// <https://…>, backslash escapes and hard breaks.

import (
	"html"
	"html/template"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

func renderMarkdown(src string) template.HTML {
	src = strings.ReplaceAll(strings.ReplaceAll(src, "\r\n", "\n"), "\t", "    ")
	var b strings.Builder
	mdBlocks(&b, strings.Split(src, "\n"))
	return template.HTML(b.String())
}

var (
	mdHeading  = regexp.MustCompile(`^ {0,3}(#{1,6})(?:[ ]+(.*?))?(?:[ ]+#+)?[ ]*$`)
	mdRule     = regexp.MustCompile(`^ {0,3}((?:\*[ ]*){3,}|(?:-[ ]*){3,}|(?:_[ ]*){3,})$`)
	mdFence    = regexp.MustCompile("^( {0,3})(`{3,}|~{3,})[ ]*([^`\\s]*)")
	mdBullet   = regexp.MustCompile(`^( *)([-*+])( +|$)`)
	mdOrdered  = regexp.MustCompile(`^( *)(\d{1,9})[.)]( +|$)`)
	mdSetext   = regexp.MustCompile(`^ {0,3}(=+|-+)[ ]*$`)
	mdTableSep = regexp.MustCompile(`^ *\|? *:?-+:? *(\| *:?-+:? *)*\|? *$`)
)

func blank(s string) bool { return strings.TrimSpace(s) == "" }

func mdBlocks(b *strings.Builder, lines []string) {
	for i := 0; i < len(lines); {
		line := lines[i]
		switch {
		case blank(line):
			i++
		case mdFence.MatchString(line):
			m := mdFence.FindStringSubmatch(line)
			indent, fence := len(m[1]), m[2]
			i++
			var code []string
			for ; i < len(lines); i++ {
				t := strings.TrimLeft(lines[i], " ")
				if strings.HasPrefix(t, fence) && blank(strings.TrimLeft(t, fence[:1])) {
					i++
					break
				}
				code = append(code, trimIndent(lines[i], indent))
			}
			b.WriteString("<pre><code")
			if m[3] != "" {
				b.WriteString(` class="language-` + html.EscapeString(m[3]) + `"`)
			}
			b.WriteString(">" + html.EscapeString(strings.Join(code, "\n")) + "</code></pre>\n")
		case strings.HasPrefix(line, "    "):
			var code []string
			for ; i < len(lines) && (strings.HasPrefix(lines[i], "    ") || blank(lines[i])); i++ {
				code = append(code, trimIndent(lines[i], 4))
			}
			for len(code) > 0 && blank(code[len(code)-1]) {
				code = code[:len(code)-1]
			}
			b.WriteString("<pre><code>" + html.EscapeString(strings.Join(code, "\n")) + "</code></pre>\n")
		case mdHeading.MatchString(line):
			m := mdHeading.FindStringSubmatch(line)
			mdHeadingTag(b, len(m[1]), m[2])
			i++
		case mdRule.MatchString(line):
			b.WriteString("<hr>\n")
			i++
		case strings.HasPrefix(strings.TrimLeft(line, " "), ">"):
			var inner []string
			for ; i < len(lines) && !blank(lines[i]); i++ {
				t := strings.TrimLeft(lines[i], " ")
				if strings.HasPrefix(t, ">") {
					t = strings.TrimPrefix(strings.TrimPrefix(t, ">"), " ")
				}
				inner = append(inner, t)
			}
			b.WriteString("<blockquote>\n")
			mdBlocks(b, inner)
			b.WriteString("</blockquote>\n")
		case mdBullet.MatchString(line) || mdOrdered.MatchString(line):
			i = mdList(b, lines, i)
		case i+1 < len(lines) && strings.Contains(line, "|") && mdTableSep.MatchString(lines[i+1]) && strings.Contains(lines[i+1], "-"):
			i = mdTable(b, lines, i)
		default:
			var para []string
			for ; i < len(lines) && !blank(lines[i]); i++ {
				if len(para) > 0 && (mdHeading.MatchString(lines[i]) || mdFence.MatchString(lines[i]) || mdRule.MatchString(lines[i]) && !mdSetext.MatchString(lines[i]) ||
					strings.HasPrefix(strings.TrimLeft(lines[i], " "), ">") || mdBullet.MatchString(lines[i]) || mdOrdered.MatchString(lines[i])) {
					break
				}
				if len(para) > 0 && mdSetext.MatchString(lines[i]) {
					level := 2
					if strings.TrimSpace(lines[i])[0] == '=' {
						level = 1
					}
					mdHeadingTag(b, level, strings.Join(para, "\n"))
					para = nil
					i++
					break
				}
				para = append(para, lines[i])
			}
			if len(para) > 0 {
				b.WriteString("<p>" + mdInline(strings.TrimSpace(strings.Join(para, "\n"))) + "</p>\n")
			}
		}
	}
}

func mdHeadingTag(b *strings.Builder, level int, text string) {
	n := strconv.Itoa(level)
	b.WriteString("<h" + n + ">" + mdInline(strings.TrimSpace(text)) + "</h" + n + ">\n")
}

func trimIndent(s string, n int) string {
	for k := 0; k < n && strings.HasPrefix(s, " "); k++ {
		s = s[1:]
	}
	return s
}

// One list, starting at lines[i]; items carry on while lines are blank, indented under the item, or new items
// of the same kind. Returns the line after the list.
func mdList(b *strings.Builder, lines []string, i int) int {
	ordered := mdOrdered.MatchString(lines[i]) && !mdBullet.MatchString(lines[i])
	re := mdBullet
	tag := "ul"
	if ordered {
		re, tag = mdOrdered, "ol"
	}
	m := re.FindStringSubmatch(lines[i])
	base := len(m[1])
	b.WriteString("<" + tag)
	if ordered {
		if start, _ := strconv.Atoi(m[2]); start != 1 {
			b.WriteString(` start="` + strconv.Itoa(start) + `"`)
		}
	}
	b.WriteString(">\n")
	loose := false
	type item struct{ lines []string }
	var items []item
	for i < len(lines) {
		m := re.FindStringSubmatch(lines[i])
		if m == nil || len(m[1]) != base {
			break
		}
		width := len(m[0])
		if m[3] == "" {
			width++
		}
		it := item{lines: []string{lines[i][len(m[0]):]}}
		i++
		for i < len(lines) {
			if blank(lines[i]) {
				j := i
				for j < len(lines) && blank(lines[j]) {
					j++
				}
				if j < len(lines) && (indentOf(lines[j]) >= width || sameKindItem(re, lines[j], base)) {
					loose = loose || indentOf(lines[j]) >= width || sameKindItem(re, lines[j], base)
					for ; i < j; i++ {
						it.lines = append(it.lines, "")
					}
					continue
				}
				break
			}
			if indentOf(lines[i]) >= width {
				it.lines = append(it.lines, trimIndent(lines[i], width))
			} else if sameKindItem(re, lines[i], base) || indentOf(lines[i]) <= base && (mdBullet.MatchString(lines[i]) || mdOrdered.MatchString(lines[i]) || mdHeading.MatchString(lines[i]) || mdFence.MatchString(lines[i])) {
				break
			} else {
				it.lines = append(it.lines, strings.TrimLeft(lines[i], " ")) // a lazy continuation
			}
			i++
		}
		items = append(items, it)
	}
	for _, it := range items {
		var inner strings.Builder
		mdBlocks(&inner, it.lines)
		s := inner.String()
		if !loose && strings.HasPrefix(s, "<p>") {
			s = strings.Replace(s, "<p>", "", 1)
			s = strings.Replace(s, "</p>\n", "", 1)
		}
		b.WriteString("<li>" + strings.TrimSuffix(s, "\n") + "</li>\n")
	}
	b.WriteString("</" + tag + ">\n")
	return i
}

func indentOf(s string) int { return len(s) - len(strings.TrimLeft(s, " ")) }

func sameKindItem(re *regexp.Regexp, s string, base int) bool {
	m := re.FindStringSubmatch(s)
	return m != nil && len(m[1]) == base
}

func mdTable(b *strings.Builder, lines []string, i int) int {
	head := mdCells(lines[i])
	var align []string
	for _, c := range mdCells(lines[i+1]) {
		switch l, r := strings.HasPrefix(c, ":"), strings.HasSuffix(c, ":"); {
		case l && r:
			align = append(align, "center")
		case r:
			align = append(align, "right")
		case l:
			align = append(align, "left")
		default:
			align = append(align, "")
		}
	}
	row := func(cells []string, cell string) {
		b.WriteString("<tr>")
		for k := range head {
			c := ""
			if k < len(cells) {
				c = cells[k]
			}
			b.WriteString("<" + cell)
			if k < len(align) && align[k] != "" {
				b.WriteString(` style="text-align:` + align[k] + `"`)
			}
			b.WriteString(">" + mdInline(c) + "</" + cell + ">")
		}
		b.WriteString("</tr>\n")
	}
	b.WriteString("<div class=\"table\"><table>\n<thead>\n")
	row(head, "th")
	b.WriteString("</thead>\n<tbody>\n")
	for i += 2; i < len(lines) && !blank(lines[i]) && strings.Contains(lines[i], "|"); i++ {
		row(mdCells(lines[i]), "td")
	}
	b.WriteString("</tbody>\n</table></div>\n")
	return i
}

func mdCells(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimSuffix(strings.TrimPrefix(line, "|"), "|")
	var cells []string
	var cur strings.Builder
	code := false
	for k := 0; k < len(line); k++ {
		switch c := line[k]; {
		case c == '\\' && k+1 < len(line) && line[k+1] == '|':
			cur.WriteByte('|')
			k++
		case c == '`':
			code = !code
			cur.WriteByte(c)
		case c == '|' && !code:
			cells = append(cells, strings.TrimSpace(cur.String()))
			cur.Reset()
		default:
			cur.WriteByte(c)
		}
	}
	return append(cells, strings.TrimSpace(cur.String()))
}

const mdEscapable = "\\`*_{}[]()#+-.!|~<>\""

// Inline markup within one block. The text is escaped piece by piece as it's copied out.
func mdInline(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s) && strings.IndexByte(mdEscapable, s[i+1]) >= 0:
			b.WriteString(html.EscapeString(s[i+1 : i+2]))
			i += 2
		case c == '\\' && i+1 < len(s) && s[i+1] == '\n':
			b.WriteString("<br>\n")
			i += 2
		case c == ' ' && strings.HasPrefix(s[i:], "  \n"):
			b.WriteString("<br>\n")
			i += 3
		case c == '`':
			n := run(s[i:], '`')
			fence := s[i : i+n]
			if end := strings.Index(s[i+n:], fence); end >= 0 {
				code := s[i+n : i+n+end]
				if t := strings.TrimSpace(code); t != "" && strings.HasPrefix(code, " ") && strings.HasSuffix(code, " ") {
					code = code[1 : len(code)-1]
				}
				b.WriteString("<code>" + html.EscapeString(strings.ReplaceAll(code, "\n", " ")) + "</code>")
				i += n + end + n
			} else {
				b.WriteString(fence)
				i += n
			}
		case c == '<':
			if end := strings.IndexByte(s[i:], '>'); end > 0 {
				if href, ok := safeURL(s[i+1 : i+end]); ok && strings.Contains(s[i+1:i+end], ":") && !strings.ContainsAny(s[i+1:i+end], " \n") {
					b.WriteString(mdLink(href, html.EscapeString(s[i+1:i+end])))
					i += end + 1
					continue
				}
			}
			b.WriteString("&lt;")
			i++
		case c == '!' && i+1 < len(s) && s[i+1] == '[':
			if text, href, n, ok := mdLinkAt(s[i+1:]); ok {
				label := html.EscapeString(text)
				if label == "" {
					label = "image"
				}
				if u, ok := safeURL(href); ok {
					b.WriteString(mdLink(u, "🖼 "+label))
				} else {
					b.WriteString(label)
				}
				i += 1 + n
			} else {
				b.WriteString("!")
				i++
			}
		case c == '[':
			if text, href, n, ok := mdLinkAt(s[i:]); ok {
				if u, ok := safeURL(href); ok {
					b.WriteString(mdLink(u, mdInline(text)))
				} else {
					b.WriteString(mdInline(text))
				}
				i += n
			} else {
				b.WriteString("[")
				i++
			}
		case (c == '*' || c == '_' || c == '~') && i+1 < len(s):
			n := run(s[i:], c)
			if c == '~' && n != 2 || n > 3 {
				b.WriteString(html.EscapeString(s[i : i+n]))
				i += n
				continue
			}
			delim := s[i : i+n]
			end := closing(s, i+n, delim)
			if end < 0 || blank(s[i+n:i+n+1]) || c == '_' && i > 0 && isWord(s[i-1]) {
				b.WriteString(html.EscapeString(delim))
				i += n
				continue
			}
			inner := mdInline(s[i+n : end])
			switch {
			case c == '~':
				b.WriteString("<del>" + inner + "</del>")
			case n == 1:
				b.WriteString("<em>" + inner + "</em>")
			case n == 2:
				b.WriteString("<strong>" + inner + "</strong>")
			default:
				b.WriteString("<strong><em>" + inner + "</em></strong>")
			}
			i = end + n
		default:
			j := i + 1
			for j < len(s) && strings.IndexByte("\\` <![*_~", s[j]) < 0 {
				j++
			}
			b.WriteString(html.EscapeString(s[i:j]))
			i = j
		}
	}
	return b.String()
}

func run(s string, c byte) int {
	n := 0
	for n < len(s) && s[n] == c {
		n++
	}
	return n
}

func isWord(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// Where delim closes, from start: not after a space, not inside a code span, and for _ not mid-word.
func closing(s string, start int, delim string) int {
	for k := start; k < len(s); k++ {
		switch {
		case s[k] == '\\':
			k++
		case s[k] == '`':
			n := run(s[k:], '`')
			if end := strings.Index(s[k+n:], s[k:k+n]); end >= 0 {
				k += n + end + n - 1
			}
		case strings.HasPrefix(s[k:], delim) && k > start && s[k-1] != ' ' && s[k-1] != '\n':
			after := k + len(delim)
			if after < len(s) && s[after] == delim[0] {
				k = after // a longer run: not this one
				continue
			}
			if delim[0] == '_' && after < len(s) && isWord(s[after]) {
				continue
			}
			return k
		}
	}
	return -1
}

// [text](href "title") at the start of s: the text, the href, and how many bytes it took.
func mdLinkAt(s string) (text, href string, n int, ok bool) {
	depth := 0
	for k := 0; k < len(s); k++ {
		switch s[k] {
		case '\\':
			k++
		case '[':
			depth++
		case ']':
			if depth--; depth == 0 {
				if k+1 >= len(s) || s[k+1] != '(' {
					return "", "", 0, false
				}
				end := strings.IndexByte(s[k+2:], ')')
				if end < 0 {
					return "", "", 0, false
				}
				dest := strings.TrimSpace(s[k+2 : k+2+end])
				if sp := strings.IndexAny(dest, " \n"); sp >= 0 {
					dest = dest[:sp] // drop a title
				}
				dest = strings.TrimSuffix(strings.TrimPrefix(dest, "<"), ">")
				return s[1:k], dest, k + 3 + end, true
			}
		}
	}
	return "", "", 0, false
}

// Only http(s), mailto and relative addresses, so a readme can't make a javascript: link.
func safeURL(href string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(href))
	if err != nil {
		return "", false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "mailto":
	case "":
		if u.Host != "" { // //host/path
			return "", false
		}
	default:
		return "", false
	}
	return u.String(), true
}

func mdLink(href, label string) string {
	attrs := ""
	if strings.HasPrefix(href, "http") {
		attrs = ` rel="nofollow noopener" target="_blank"`
	}
	return `<a href="` + html.EscapeString(href) + `"` + attrs + ">" + label + "</a>"
}
