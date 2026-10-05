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
	"strconv"
	"strings"
)

const (
	maxPageBytes   = 5000
	outDir         = "public"
	proofsFile     = "proofs.json"
	dictionaryFile = "dictionary"
	colophonPath   = "/colophon/"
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

type wireStats struct {
	DictionaryBytes int
	SmallestDiff    int
	LargestDiff     int
	AverageDiff     int
	AverageBrotli   int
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
	Stats       *wireStats
	template    string
	style       string
	file        string
}

type built struct {
	page
	html       []byte
	compressed compressed
}

type builder struct {
	site        site
	layout      *template.Template
	styleHashes []string
	proofs      proofs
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
	b := &builder{}
	raw, err := os.ReadFile("content/site.json")
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, &b.site); err != nil {
		return err
	}
	if b.proofs, err = loadProofs(proofsFile); err != nil {
		return err
	}
	funcs := template.FuncMap{
		"bare": func(url string) string { return strings.TrimPrefix(url, "https://") },
		"year": func(date string) string { return date[:4] },
		"num":  thousands,
	}
	b.layout = template.Must(template.New("layout.html").Funcs(funcs).ParseFiles("templates/layout.html"))

	pages, err := b.pages()
	if err != nil {
		return err
	}

	if err := os.RemoveAll(outDir); err != nil {
		return err
	}

	var site []built
	for _, p := range pages {
		html, err := b.renderAndProve(p)
		if err != nil {
			return err
		}
		site = append(site, built{page: p, html: html})
	}

	dictionary := buildDictionary(site, "/", "/projects/"+b.site.Projects[0].Slug+"/", "/resume/", "/contact/")
	if err := write(dictionaryFile, dictionary); err != nil {
		return err
	}
	dict := filepath.Join(outDir, dictionaryFile)
	dictHash := sha256.Sum256(dictionary)

	for i := range site {
		if site[i].compressed, err = compress(site[i].html, dict, dictHash); err != nil {
			return fmt.Errorf("%s: %w", site[i].Path, err)
		}
	}

	dictionaryCompressed, err := compress(dictionary, "", dictHash)
	if err != nil {
		return err
	}
	stats := measure(site, len(dictionaryCompressed.br))

	colophon := page{
		Path: colophonPath, template: "colophon", style: "item", Stats: &stats,
		Title: "How this site works · " + b.site.Name, Description: "How this site is built and served.",
	}
	html, err := b.renderAndProve(colophon)
	if err != nil {
		return err
	}
	c, err := compress(html, dict, dictHash)
	if err != nil {
		return err
	}
	site = append(site, built{page: colophon, html: html, compressed: c})

	if err := writeCompressed(dictionaryFile, dictionaryCompressed, ""); err != nil {
		return err
	}
	dictName := base64.StdEncoding.EncodeToString(dictHash[:])
	var oversized, indexable []string
	fmt.Printf("%6s %6s %6s  %s\n", "html", "br", "diff", "page")
	for _, s := range site {
		file := s.outputFile()
		if err := write(file, s.html); err != nil {
			return err
		}
		diffName := ""
		if strings.HasSuffix(file, "index.html") {
			diffName = dictName
		}
		if err := writeCompressed(file, s.compressed, diffName); err != nil {
			return err
		}
		fmt.Printf("%6d %6d %6d  %s\n", len(s.html), len(s.compressed.br), len(s.compressed.dcb), s.Path)
		if len(s.html) > maxPageBytes {
			oversized = append(oversized, s.Path)
		}
		if !s.NoIndex {
			indexable = append(indexable, b.site.URL+s.Path)
		}
	}

	if err := writeSitemap(b.site.URL, indexable); err != nil {
		return err
	}
	if err := b.proofs.save(proofsFile); err != nil {
		return err
	}

	fmt.Printf("dictionary: %d bytes, %d compressed, sha256 %s\n", len(dictionary), len(dictionaryCompressed.br), dictName)
	fmt.Printf("proof of work: every page's sha256 starts with %d zero bits\n", proofBits)
	fmt.Println("csp-style-src:", strings.Join(b.styleHashes, " "))
	if len(oversized) > 0 {
		return fmt.Errorf("over %d bytes: %s", maxPageBytes, strings.Join(oversized, ", "))
	}
	return nil
}

func (b *builder) pages() ([]page, error) {
	s := &b.site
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
			return nil, err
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
	return pages, nil
}

func (b *builder) renderAndProve(p page) ([]byte, error) {
	css, err := stylesheet(p.style)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(css))
	if hash := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"; !slices.Contains(b.styleHashes, hash) {
		b.styleHashes = append(b.styleHashes, hash)
	}
	p.Site = &b.site
	p.URL = b.site.URL + p.Path
	p.CSS = template.CSS(css)
	t := template.Must(template.Must(b.layout.Clone()).ParseFiles("templates/" + p.template + ".html"))

	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, "layout.html", p); err != nil {
		return nil, fmt.Errorf("%s: %w", p.Path, err)
	}
	html := newlineBetweenTags.ReplaceAll(buf.Bytes(), []byte("><"))
	html = newlineInText.ReplaceAll(html, []byte(" "))
	return b.proofs.prove(p.Path, bytes.TrimSpace(html))
}

func (p page) outputFile() string {
	if p.file != "" {
		return p.file
	}
	return filepath.Join(strings.Trim(p.Path, "/"), "index.html")
}

func buildDictionary(site []built, paths ...string) []byte {
	var dictionary []byte
	for _, path := range paths {
		for _, s := range site {
			if s.Path == path {
				dictionary = append(dictionary, s.html...)
			}
		}
	}
	return dictionary
}

func measure(site []built, dictionaryBytes int) wireStats {
	stats := wireStats{DictionaryBytes: dictionaryBytes, SmallestDiff: maxPageBytes}
	var diffTotal, brotliTotal, count int
	for _, s := range site {
		if !strings.HasSuffix(s.outputFile(), "index.html") {
			continue
		}
		diff := len(s.compressed.dcb)
		stats.SmallestDiff = min(stats.SmallestDiff, diff)
		stats.LargestDiff = max(stats.LargestDiff, diff)
		diffTotal += diff
		brotliTotal += len(s.compressed.br)
		count++
	}
	stats.AverageDiff = diffTotal / count
	stats.AverageBrotli = brotliTotal / count
	return stats
}

func writeSitemap(siteURL string, urls []string) error {
	var sitemap strings.Builder
	sitemap.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` + "\n")
	for _, u := range urls {
		sitemap.WriteString("<url><loc>" + u + "</loc></url>\n")
	}
	sitemap.WriteString("</urlset>\n")
	if err := write("sitemap.xml", []byte(sitemap.String())); err != nil {
		return err
	}
	return write("robots.txt", []byte("User-agent: *\nAllow: /\nSitemap: "+siteURL+"/sitemap.xml\n"))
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

func thousands(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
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
