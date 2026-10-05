package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html/template"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	maxPageBytes = 5000
	outDir       = "public"
)

type site struct {
	Name      string
	URL       string
	Headline  string
	Summary   string
	Email     string
	GitHub    string
	Projects  []struct{ Slug, Name, URL, Lang, Summary, Started, Updated, About, Notes string }
	Research  []struct{ Slug, Title, About string }
	Work      []struct{ Slug, Role, Org, Years, About string }
	Interests []struct{ Name, Note string }
	Education []struct{ What, Where, Years string }
	Posts     []struct{ Slug, Title, Date, Description string }
}

type fact struct{ K, V, Href string }

type link struct{ Title, Href string }

type item struct {
	Section string
	Title   string
	Lead    string
	Facts   []fact
	Body    template.HTML
	Prev    *link
	Next    *link
}

type page struct {
	Site        *site
	Path        string
	URL         string
	Title       string
	Description string
	NoIndex     bool
	CSS         template.CSS
	Item        *item
	template    string
	style       string
	file        string
}

var (
	newlineBetweenTags = regexp.MustCompile(`>\s*\n\s*<`)
	newlineInText      = regexp.MustCompile(`\s*\n\s*`)
)

func main() {
	if err := build(); err != nil {
		fmt.Fprintln(os.Stderr, "build:", err)
		os.Exit(1)
	}
}

func build() error {
	var s site
	raw, err := os.ReadFile("content/site.json")
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}

	pages := []page{
		{Path: "/", template: "index", style: "index", Title: s.Name, Description: s.Headline},
		{Path: "/resume/", template: "resume", style: "item", Title: "Resume · " + s.Name, Description: "Resume of " + s.Name + "."},
		{Path: "/contact/", template: "contact", style: "form", Title: "Contact · " + s.Name, Description: "Send " + s.Name + " a message."},
		{Path: "/contact/sent/", template: "sent", Title: "Message sent · " + s.Name, Description: "Your message was sent.", NoIndex: true},
		{Path: "/contact/error/", template: "error", Title: "Not sent · " + s.Name, Description: "Your message was not sent.", NoIndex: true},
		{Path: "/404.html", template: "notfound", Title: "Not found · " + s.Name, Description: "Page not found.", NoIndex: true, file: "404.html"},
	}

	var projects []item
	for _, p := range s.Projects {
		projects = append(projects, item{
			Section: "Projects", Title: p.Name, Lead: p.About,
			Facts: []fact{
				{K: "Language", V: p.Lang},
				{K: "Started", V: p.Started},
				{K: "Updated", V: p.Updated},
				{K: "Source", V: strings.TrimPrefix(p.URL, "https://"), Href: p.URL},
			},
			Body: paragraph(p.Notes),
		})
	}
	var research []item
	for _, r := range s.Research {
		research = append(research, item{Section: "Research", Title: r.Title, Lead: r.About})
	}
	var work []item
	for _, w := range s.Work {
		work = append(work, item{
			Section: "Work", Title: w.Org, Lead: w.About,
			Facts: []fact{{K: "Role", V: w.Role}, {K: "When", V: w.Years}},
		})
	}
	var posts []item
	for _, p := range s.Posts {
		body, err := os.ReadFile(filepath.Join("content/writing", p.Slug+".html"))
		if err != nil {
			return err
		}
		posts = append(posts, item{
			Section: "Writing", Title: p.Title, Lead: p.Description,
			Facts: []fact{{K: "Published", V: p.Date}}, Body: template.HTML(body),
		})
	}

	pages = append(pages, section(s.Name, "/projects/", slugs(s.Projects, func(i int) string { return s.Projects[i].Slug }), projects)...)
	pages = append(pages, section(s.Name, "/research/", slugs(s.Research, func(i int) string { return s.Research[i].Slug }), research)...)
	pages = append(pages, section(s.Name, "/work/", slugs(s.Work, func(i int) string { return s.Work[i].Slug }), work)...)
	pages = append(pages, section(s.Name, "/writing/", slugs(s.Posts, func(i int) string { return s.Posts[i].Slug }), posts)...)

	if err := os.RemoveAll(outDir); err != nil {
		return err
	}

	funcs := template.FuncMap{
		"bare": func(url string) string { return strings.TrimPrefix(url, "https://") },
		"year": func(date string) string { return date[:4] },
	}
	layout := template.Must(template.New("layout.html").Funcs(funcs).ParseFiles("templates/layout.html"))

	var oversized []string
	var indexable []string
	var styleHashes []string
	for _, p := range pages {
		css, err := stylesheet(p.style)
		if err != nil {
			return err
		}
		sum := sha256.Sum256([]byte(css))
		if hash := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"; !slices.Contains(styleHashes, hash) {
			styleHashes = append(styleHashes, hash)
		}
		p.Site = &s
		p.URL = s.URL + p.Path
		p.CSS = template.CSS(css)
		t := template.Must(template.Must(layout.Clone()).ParseFiles("templates/" + p.template + ".html"))

		var buf bytes.Buffer
		if err := t.ExecuteTemplate(&buf, "layout.html", p); err != nil {
			return fmt.Errorf("%s: %w", p.Path, err)
		}
		html := newlineBetweenTags.ReplaceAll(buf.Bytes(), []byte("><"))
		html = newlineInText.ReplaceAll(html, []byte(" "))
		html = append(bytes.TrimSpace(html), '\n')

		file := p.file
		if file == "" {
			file = filepath.Join(strings.Trim(p.Path, "/"), "index.html")
		}
		if err := write(file, html); err != nil {
			return err
		}
		fmt.Printf("%6d  %s\n", len(html), p.Path)
		if len(html) > maxPageBytes {
			oversized = append(oversized, p.Path)
		}
		if !p.NoIndex {
			indexable = append(indexable, p.URL)
		}
	}

	var sitemap strings.Builder
	sitemap.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` + "\n")
	for _, u := range indexable {
		sitemap.WriteString("<url><loc>" + u + "</loc></url>\n")
	}
	sitemap.WriteString("</urlset>\n")
	if err := write("sitemap.xml", []byte(sitemap.String())); err != nil {
		return err
	}
	if err := write("robots.txt", []byte("User-agent: *\nAllow: /\nSitemap: "+s.URL+"/sitemap.xml\n")); err != nil {
		return err
	}

	fmt.Println("csp-style-src:", strings.Join(styleHashes, " "))
	if len(oversized) > 0 {
		return fmt.Errorf("over %d bytes: %s", maxPageBytes, strings.Join(oversized, ", "))
	}
	return nil
}

func stylesheet(part string) (string, error) {
	files := []string{"templates/style.css"}
	if part != "" {
		files = append(files, "templates/style-"+part+".css")
	}
	var css strings.Builder
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			return "", err
		}
		css.WriteString(strings.ReplaceAll(strings.TrimSpace(string(raw)), "\n", ""))
	}
	return css.String(), nil
}

func slugs[T any](entries []T, slugOf func(int) string) []string {
	out := make([]string, len(entries))
	for i := range entries {
		out[i] = slugOf(i)
	}
	return out
}

func section(siteName, base string, slugs []string, items []item) []page {
	n := len(items)
	pages := make([]page, n)
	for i := range items {
		it := items[i]
		if n > 1 {
			j := (i + 1) % n
			it.Next = &link{Title: items[j].Title, Href: base + slugs[j] + "/"}
		}
		if n > 2 {
			j := (i - 1 + n) % n
			it.Prev = &link{Title: items[j].Title, Href: base + slugs[j] + "/"}
		}
		pages[i] = page{
			Path: base + slugs[i] + "/", template: "item", style: "item", Item: &it,
			Title: it.Title + " · " + siteName, Description: it.Lead,
		}
	}
	return pages
}

func paragraph(text string) template.HTML {
	if text == "" {
		return ""
	}
	return template.HTML("<p>" + template.HTMLEscapeString(text) + "</p>")
}

func write(name string, data []byte) error {
	path := filepath.Join(outDir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}
