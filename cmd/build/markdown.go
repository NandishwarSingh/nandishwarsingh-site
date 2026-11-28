package main

import (
	"html"
	"html/template"
	"regexp"
	"strconv"
	"strings"
)

// markdown renders a Linux lesson. It is the blog's Markdown subset
// (cmd/blog/markdown.go) plus what lessons need: `inline code`, tables,
// "::: Answer" ... ":::" blocks that open on click, and "$ " prompts in
// fenced code, shown muted and left out when the reader copies. Every "## "
// heading gets an id and is returned for the page's contents list.
func markdown(src string) (template.HTML, []link) {
	m := &mdRenderer{ids: map[string]int{}}
	body := m.render(strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n"))
	return template.HTML(body), m.contents
}

type mdRenderer struct {
	contents []link
	ids      map[string]int
}

func (m *mdRenderer) render(lines []string) string {
	var out strings.Builder
	var para []string
	flush := func() {
		if len(para) > 0 {
			out.WriteString("<p>" + inline(strings.Join(para, " ")) + "</p>")
			para = nil
		}
	}
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		switch {
		case trimmed == "":
			flush()
		case strings.HasPrefix(trimmed, "```"):
			flush()
			var code []string
			for i++; i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), "```"); i++ {
				code = append(code, strings.TrimRight(lines[i], " \t"))
			}
			out.WriteString("<pre>" + terminal(code) + "</pre>")
		case strings.HasPrefix(trimmed, ":::"):
			flush()
			summary := strings.TrimSpace(strings.TrimPrefix(trimmed, ":::"))
			if summary == "" {
				summary = "Answer"
			}
			var inner []string
			fenced := false
			for i++; i < len(lines); i++ {
				t := strings.TrimSpace(lines[i])
				if strings.HasPrefix(t, "```") {
					fenced = !fenced
				}
				if t == ":::" && !fenced {
					break
				}
				inner = append(inner, lines[i])
			}
			out.WriteString("<details><summary>" + inline(summary) + "</summary>" + m.render(inner) + "</details>")
		case strings.HasPrefix(trimmed, "### "):
			flush()
			out.WriteString("<h3>" + inline(trimmed[4:]) + "</h3>")
		case strings.HasPrefix(trimmed, "## "):
			flush()
			title := strings.TrimSpace(trimmed[3:])
			id := m.id(title)
			m.contents = append(m.contents, link{Title: plainInline(title), Href: "#" + id})
			out.WriteString(`<h2 id="` + id + `">` + inline(title) + "</h2>")
		case strings.HasPrefix(trimmed, "|"):
			flush()
			var rows []string
			for ; i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), "|"); i++ {
				rows = append(rows, strings.TrimSpace(lines[i]))
			}
			i--
			out.WriteString(table(rows))
		case strings.HasPrefix(trimmed, "> "):
			flush()
			var quote []string
			for ; i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), ">"); i++ {
				quote = append(quote, strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[i]), ">")))
			}
			i--
			out.WriteString("<blockquote><p>" + inline(strings.Join(quote, " ")) + "</p></blockquote>")
		case reBullet.MatchString(trimmed) || reNumber.MatchString(trimmed):
			flush()
			tag, re := "ul", reBullet
			if reNumber.MatchString(trimmed) {
				tag, re = "ol", reNumber
			}
			out.WriteString("<" + tag + ">")
			for ; i < len(lines) && re.MatchString(strings.TrimSpace(lines[i])); i++ {
				item := re.ReplaceAllString(strings.TrimSpace(lines[i]), "")
				// An indented line continues the item above it.
				for i+1 < len(lines) && strings.HasPrefix(lines[i+1], "  ") && strings.TrimSpace(lines[i+1]) != "" {
					i++
					item += " " + strings.TrimSpace(lines[i])
				}
				out.WriteString("<li>" + inline(item) + "</li>")
			}
			i--
			out.WriteString("</" + tag + ">")
		default:
			para = append(para, trimmed)
		}
	}
	flush()
	return out.String()
}

// id turns a heading into a unique fragment, e.g. "Run it: ls -l" to
// "run-it-ls-l".
func (m *mdRenderer) id(title string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(plainInline(title)) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		case !dash && b.Len() > 0:
			b.WriteByte('-')
			dash = true
		}
	}
	id := strings.TrimSuffix(b.String(), "-")
	if id == "" {
		id = "section"
	}
	m.ids[id]++
	if n := m.ids[id]; n > 1 {
		id += "-" + strconv.Itoa(n)
	}
	return id
}

// terminal renders a fenced block. A line starting with a prompt, "$ " or
// one like "ubuntu@linux:~$ " or "root@linux:/etc# ", is a command: the
// prompt is muted (and not selectable, so a copied command runs as is) and
// the command is bold; a command ending in "\" continues on the next line,
// and a line starting with "> " right after a command is more typed input
// (a here-document), with Bash's "> " prompt muted. Every other line is
// output, shown as is.
func terminal(lines []string) string {
	var out strings.Builder
	command, typed := false, false
	for n, line := range lines {
		if n > 0 {
			out.WriteByte('\n')
		}
		prompt := rePrompt.FindString(line)
		if prompt == "" && typed && strings.HasPrefix(line, "> ") {
			prompt = "> "
		}
		switch {
		case prompt != "":
			out.WriteString("<span>" + escapeText(prompt) + "</span><b>" + escapeText(line[len(prompt):]) + "</b>")
			command, typed = strings.HasSuffix(line, `\`), true
		case command:
			out.WriteString("<b>" + escapeText(line) + "</b>")
			command = strings.HasSuffix(line, `\`)
		default:
			out.WriteString(escapeText(line))
			typed = false
		}
	}
	return out.String()
}

// table renders "| a | b |" rows; the first row is the header and a
// "|---|---|" row after it is skipped.
func table(rows []string) string {
	var out strings.Builder
	out.WriteString("<table>")
	for n, row := range rows {
		if reDivider.MatchString(row) {
			continue
		}
		tag := "td"
		if n == 0 {
			tag = "th"
		}
		out.WriteString("<tr>")
		for _, cell := range cells(row) {
			out.WriteString("<" + tag + ">" + inline(cell) + "</" + tag + ">")
		}
		out.WriteString("</tr>")
	}
	return out.String() + "</table>"
}

// cells splits a table row on "|", except inside `code`, so a cell can
// show a pipe like `ls | wc -l`.
func cells(row string) []string {
	row = strings.TrimSuffix(strings.TrimPrefix(row, "|"), "|")
	var out []string
	var cell strings.Builder
	code := false
	for _, r := range row {
		switch {
		case r == '`':
			code = !code
		case r == '|' && !code:
			out = append(out, strings.TrimSpace(cell.String()))
			cell.Reset()
			continue
		}
		cell.WriteRune(r)
	}
	return append(out, strings.TrimSpace(cell.String()))
}

var (
	reBullet  = regexp.MustCompile(`^[-*] +`)
	reNumber  = regexp.MustCompile(`^\d{1,3}[.)] +`)
	reDivider = regexp.MustCompile(`^\|[\s:|-]+\|$`)
	rePrompt  = regexp.MustCompile(`^(\$ |[a-z_][\w.-]*@[\w.-]+:[^\s$#]*[$#] )`)
	reLink    = regexp.MustCompile(`\[([^\]]+)\]\(([^)\s]+)\)`)
	reBold    = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	reItalic  = regexp.MustCompile(`(^|[^*\w])\*([^*\s][^*]*)\*`)
)

// inline renders a line: `code` is escaped and left alone, and the text
// around it gets links, bold and italic.
func inline(s string) string {
	parts := strings.Split(s, "`")
	var out strings.Builder
	for n, part := range parts {
		switch {
		case n%2 == 1 && n < len(parts)-1:
			out.WriteString("<code>" + escapeText(part) + "</code>")
		case n%2 == 1:
			out.WriteString("`" + text(part)) // an unclosed backtick is just a backtick
		default:
			out.WriteString(text(part))
		}
	}
	return out.String()
}

func text(s string) string {
	s = escapeText(s)
	s = reLink.ReplaceAllStringFunc(s, func(m string) string {
		parts := reLink.FindStringSubmatch(m)
		href := html.UnescapeString(parts[2])
		if !(strings.HasPrefix(href, "https://") || strings.HasPrefix(href, "http://") || strings.HasPrefix(href, "#") ||
			strings.HasPrefix(href, "/") && !strings.HasPrefix(href, "//")) {
			return parts[1] // not a link we allow: keep the text only
		}
		return `<a href="` + html.EscapeString(href) + `">` + parts[1] + `</a>`
	})
	s = reBold.ReplaceAllString(s, "<b>$1</b>")
	s = reItalic.ReplaceAllString(s, "$1<i>$2</i>")
	return s
}

// plainInline is a heading without its Markdown, for ids and the contents
// list.
func plainInline(s string) string {
	s = reLink.ReplaceAllString(s, "$1")
	return strings.NewReplacer("**", "", "`", "").Replace(s)
}

// escapeText escapes text content. Quotes are left alone: they are only
// special inside attributes, and commands are full of them.
var escapeText = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace
