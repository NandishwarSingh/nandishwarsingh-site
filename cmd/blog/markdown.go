package main

import (
	"html"
	"html/template"
	"regexp"
	"strings"
)

// markdown renders the small Markdown subset posts are written in:
// paragraphs, "## " and "### " headings, "- " and "1. " lists, "> " quotes,
// ``` fenced code, [links](https://...), **bold** and *italic*. Everything
// is escaped first, and links must be http(s) or site-relative, so a post
// cannot inject markup.
func markdown(src string) template.HTML {
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	var out strings.Builder
	var para []string
	flush := func() {
		if len(para) > 0 {
			out.WriteString("<p>" + inline(strings.Join(para, " ")) + "</p>\n")
			para = nil
		}
	}
	for i := 0; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], " \t")
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "":
			flush()
		case strings.HasPrefix(trimmed, "```"):
			flush()
			var code []string
			for i++; i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), "```"); i++ {
				code = append(code, lines[i])
			}
			out.WriteString("<code>" + html.EscapeString(strings.Join(code, "\n")) + "</code>\n")
		case strings.HasPrefix(trimmed, "### "):
			flush()
			out.WriteString("<h3>" + inline(trimmed[4:]) + "</h3>\n")
		case strings.HasPrefix(trimmed, "## ") || strings.HasPrefix(trimmed, "# "):
			flush()
			out.WriteString("<h2>" + inline(strings.TrimLeft(trimmed, "# ")) + "</h2>\n")
		case strings.HasPrefix(trimmed, "> "):
			flush()
			var quote []string
			for ; i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), ">"); i++ {
				quote = append(quote, strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[i]), ">")))
			}
			i--
			out.WriteString("<blockquote><p>" + inline(strings.Join(quote, " ")) + "</p></blockquote>\n")
		case reBullet.MatchString(trimmed) || reNumber.MatchString(trimmed):
			flush()
			tag, re := "ul", reBullet
			if reNumber.MatchString(trimmed) {
				tag, re = "ol", reNumber
			}
			out.WriteString("<" + tag + ">")
			for ; i < len(lines) && re.MatchString(strings.TrimSpace(lines[i])); i++ {
				out.WriteString("<li>" + inline(re.ReplaceAllString(strings.TrimSpace(lines[i]), "")) + "</li>")
			}
			i--
			out.WriteString("</" + tag + ">\n")
		default:
			para = append(para, trimmed)
		}
	}
	flush()
	return template.HTML(out.String())
}

var (
	reBullet = regexp.MustCompile(`^[-*] +`)
	reNumber = regexp.MustCompile(`^\d{1,3}[.)] +`)
	reLink   = regexp.MustCompile(`\[([^\]]+)\]\(([^)\s]+)\)`)
	reBold   = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	reItalic = regexp.MustCompile(`(^|[^*\w])\*([^*\s][^*]*)\*`)
)

// inline escapes a line and applies links, bold and italic.
func inline(s string) string {
	s = html.EscapeString(s)
	s = reLink.ReplaceAllStringFunc(s, func(m string) string {
		parts := reLink.FindStringSubmatch(m)
		href := html.UnescapeString(parts[2])
		if !(strings.HasPrefix(href, "https://") || strings.HasPrefix(href, "http://") ||
			strings.HasPrefix(href, "/") && !strings.HasPrefix(href, "//")) {
			return parts[1] // not a link we allow: keep the text only
		}
		return `<a href="` + html.EscapeString(href) + `">` + parts[1] + `</a>`
	})
	s = reBold.ReplaceAllString(s, "<b>$1</b>")
	s = reItalic.ReplaceAllString(s, "$1<i>$2</i>")
	return s
}

// plain is the text of a post without Markdown, for descriptions and the
// feed.
func plain(src string) string {
	s := reLink.ReplaceAllString(src, "$1")
	s = strings.NewReplacer("**", "", "*", "", "#", "", "> ", "", "```", "").Replace(s)
	return strings.Join(strings.Fields(s), " ")
}
