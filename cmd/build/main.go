package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"html"
	"html/template"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	maxPageBytes = 5000
	// homeMaxBytes is the home page's own budget: it carries the whole
	// resume, so it may use up to 8,500 bytes; every other page keeps 5,000.
	homeMaxBytes = 8500
	// courseMaxBytes is the budget of every page in the Linux course: a
	// lesson carries its explanations, commands with real output, practice
	// and answers, about 10 KB over the wire with Brotli.
	courseMaxBytes = 40000
	outDir         = "public"
	proofsFile     = "proofs.json"
	dictionaryFile = "dictionary"
	colophonPath   = "/colophon/"
	// resumePrintFile is the full resume that deploy.sh prints to
	// public/resume.pdf. It is never served, so the page budget, CSP and
	// proof of work do not apply to it.
	resumePrintFile = "bin/resume.html"
	askPath         = "/ask/"
	askAssetsDir    = "assets/ask"
)

type site struct {
	Name        string
	URL         string
	Headline    string
	Description string // the home page's meta description; it names the person
	X           string
	IndexNow    string // IndexNow key, served at /<key>.txt (public by design)
	Summary     string
	Email       string
	GitHub      string
	Projects    []struct{ Slug, Name, URL, Live, Demo, Lang, Summary, Started, Updated, About, Notes string }
	OpenSource  []struct{ Repo, URL, Stars, What string }
	Research    []struct{ Slug, Title, About string }
	Work        []struct{ Slug, Role, Org, Years, About string }
	Interests   []struct{ Name, Note string }
	Education   []struct{ What, Where, Years string }
	Posts       []struct{ Slug, Title, Date, Description string }
	Resume      resume
}

type resume struct {
	Title, Location, LinkedIn, Summary string
	Skills                             []struct{ K, V string }
	Experience                         []struct {
		Role, Org, Where, When string
		URL                    string // the organisation's own site, shown on the PDF
		Stack                  string // tools used there, shown on the PDF
		Blurb                  string // the home page's one-sentence description
		Page                   string // this site's page for it, e.g. /work/hirecreative/
		Points                 []string
	}
	Hackathons []struct {
		Result, Event, Project, Page, When, Link string
	}
	Projects []struct {
		Name, What, Stack, When string
		Page                    string // this site's page for it, e.g. /projects/helm/
		Live                    string // the running app, linked as "Live site" on the home page
		Blurb                   string // the home page's one-sentence description
		Links                   []struct{ Text, Href string }
		Points                  []string
	}
	OpenSource []struct {
		Repo, What, Stars string
		Points            []string
	}
	Education []struct{ Degree, School, Where, When, Note string }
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
	LD          template.JS // schema.org structured data; the home page's Person
	CSS         template.CSS
	Item        *item
	Lesson      *lesson
	Course      *courseIndex
	Stats       *wireStats
	Suggestions []string // /ask/'s starter questions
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
	rePR               = regexp.MustCompile(`#(\d+)`)
)

func main() {
	drafts := flag.Bool("drafts", false, "build the Linux course even though it is not live, to preview it")
	flag.Parse()
	if err := build(*drafts); err != nil {
		fmt.Fprintln(os.Stderr, "build:", err)
		os.Exit(1)
	}
}

func build(drafts bool) error {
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
		"bare":     func(url string) string { return strings.TrimPrefix(url, "https://") },
		"year":     func(date string) string { return date[:4] },
		"num":      thousands,
		"linkedin": func(url string) string { return strings.TrimPrefix(url, "www.") },
		// text escapes like html/template but leaves "+" alone: the template
		// escaper writes it as &#43;, five bytes, and the home page has
		// almost no room under the 5,000-byte budget.
		"text": func(s string) template.HTML { return template.HTML(html.EscapeString(s)) },
		// prs is text, with each "#123" linked to that pull request in repo,
		// so a reader can open the diff and its review.
		"prs": func(repo, s string) template.HTML {
			return template.HTML(rePR.ReplaceAllString(html.EscapeString(s), `<a href="https://github.com/`+repo+`/pull/$1">#$1</a>`))
		},
	}
	b.layout = template.Must(template.New("layout.html").Funcs(funcs).ParseFiles("templates/layout.html"))
	if err := b.printResume(funcs); err != nil {
		return err
	}

	pages, err := b.pages(drafts)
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

	dictionary := buildDictionary(site, "/", "/projects/"+b.site.Projects[0].Slug+"/", "/contact/")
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
		if limit := budget(s.Path); len(s.html) > limit {
			oversized = append(oversized, fmt.Sprintf("%s (%s of %s)", s.Path, thousands(len(s.html)), thousands(limit)))
		}
		if !s.NoIndex {
			indexable = append(indexable, b.site.URL+s.Path)
		}
	}

	if err := copyAssets(askAssetsDir, strings.Trim(askPath, "/"), dictHash); err != nil {
		return err
	}

	// The writing section is rendered by cmd/blog, which lists its own pages
	// in /writing/sitemap.xml; sitemap.xml is the index of both.
	if err := writeSitemap(b.site.URL, indexable); err != nil {
		return err
	}
	if b.site.IndexNow != "" {
		if err := write(b.site.IndexNow+".txt", []byte(b.site.IndexNow)); err != nil {
			return err
		}
	}
	if err := b.proofs.save(proofsFile); err != nil {
		return err
	}

	fmt.Printf("dictionary: %d bytes, %d compressed, sha256 %s\n", len(dictionary), len(dictionaryCompressed.br), dictName)
	fmt.Printf("proof of work: every page's sha256 starts with %d zero bits\n", proofBits)
	fmt.Println("csp-style-src:", strings.Join(b.styleHashes, " "))
	if len(oversized) > 0 {
		return fmt.Errorf("over budget: %s", strings.Join(oversized, ", "))
	}
	return nil
}

func (b *builder) pages(drafts bool) ([]page, error) {
	s := &b.site
	pages := []page{
		// The home page is the resume; /resume/ redirects here.
		{Path: "/", template: "resume", style: "resume", Title: s.Name + " · AI Engineer", Description: s.Description, LD: person(s)},
		{Path: "/contact/", template: "contact", style: "form", Title: "Contact · " + s.Name, Description: "Send " + s.Name + " a message."},
		// The chat: the one page with JavaScript, which loads MorphScreen's web
		// SDK from assets/ask; cmd/ask answers its questions.
		{Path: askPath, template: "ask", style: "item", Title: "Ask · " + s.Name,
			Description: "Ask about " + s.Name + "'s work, projects and this site. Answers are drawn by MorphScreen as they stream.",
			Suggestions: []string{"What is MorphScreen?", "What has he built with Rust?", "Show his projects on a timeline", "What did he do at HireCreatives?"}},
		{Path: "/contact/sent/", template: "sent", Title: "Message sent · " + s.Name, Description: "Your message was sent.", NoIndex: true},
		{Path: "/contact/error/", template: "error", Title: "Not sent · " + s.Name, Description: "Your message was not sent.", NoIndex: true},
		{Path: "/404.html", template: "notfound", Title: "Not found · " + s.Name, Description: "Page not found.", NoIndex: true, file: "404.html"},
	}
	course, err := b.coursePages(drafts)
	if err != nil {
		return nil, err
	}
	pages = append(pages, course...)

	var projects []item
	for _, p := range s.Projects {
		projects = append(projects, item{
			Section: "Projects", Title: p.Name, Lead: p.About,
			Facts: append(projectFacts(p.Lang, p.Started, p.Updated, p.URL, p.Live, p.Demo), awards(s, "/projects/"+p.Slug+"/")...),
			Body:  paragraph(p.Notes),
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

	// The resume on the home page links its entries to their pages here; a
	// link to a page that is not built is a mistake in site.json.
	built := map[string]bool{}
	for _, p := range pages {
		built[p.Path] = true
	}
	var links []string
	for _, e := range s.Resume.Experience {
		links = append(links, e.Page)
	}
	for _, p := range s.Resume.Projects {
		links = append(links, p.Page)
	}
	for _, h := range s.Resume.Hackathons {
		links = append(links, h.Page)
	}
	for _, l := range links {
		if l != "" && !built[l] {
			return nil, fmt.Errorf("resume links to %s, which is not a page on this site", l)
		}
	}
	return pages, nil
}

// person is the schema.org Person that tells search engines who the site
// is about and which profiles are his.
func person(s *site) template.JS {
	same := []string{s.GitHub}
	for _, u := range []string{s.Resume.LinkedIn, s.X} {
		if u != "" {
			same = append(same, u)
		}
	}
	b, err := json.Marshal(map[string]any{
		"@context": "https://schema.org", "@type": "Person", "name": s.Name, "url": s.URL + "/",
		"jobTitle": "AI Engineer", "sameAs": same,
	})
	if err != nil {
		panic(err)
	}
	return template.JS(b)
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
	return b.proofs.prove(p.Path, bytes.TrimSpace(minify(buf.Bytes())))
}

// minify drops the template's line breaks, except inside <pre>, where they
// are part of the content.
func minify(page []byte) []byte {
	collapse := func(b []byte) []byte {
		return newlineInText.ReplaceAll(newlineBetweenTags.ReplaceAll(b, []byte("><")), []byte(" "))
	}
	var out []byte
	for {
		start := bytes.Index(page, []byte("<pre>"))
		end := bytes.Index(page, []byte("</pre>"))
		if start < 0 || end < start {
			return append(out, collapse(page)...)
		}
		end += len("</pre>")
		// Collapse up to and including the tags' angle brackets, so line
		// breaks around a <pre> go just as they do between other tags.
		before := collapse(page[:start+1])
		out = append(append(out, before[:len(before)-1]...), page[start:end-1]...)
		page = page[end-1:]
	}
}

// budget is the most bytes the page at path may have.
func budget(path string) int {
	switch {
	case path == "/":
		return homeMaxBytes
	case strings.HasPrefix(path, coursePath):
		return courseMaxBytes
	}
	return maxPageBytes
}

func (b *builder) printResume(funcs template.FuncMap) error {
	t, err := template.New("resume-print.html").Funcs(funcs).ParseFiles("templates/resume-print.html")
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, &b.site); err != nil {
		return fmt.Errorf("resume: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(resumePrintFile), 0o755); err != nil {
		return err
	}
	return os.WriteFile(resumePrintFile, buf.Bytes(), 0o644)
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

// writeSitemap writes this site's pages to sitemap-pages.xml and makes
// sitemap.xml an index of it and the writing section's sitemap, so one
// submitted sitemap covers every page, posts included.
func writeSitemap(siteURL string, urls []string) error {
	var pages strings.Builder
	pages.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` + "\n")
	for _, u := range urls {
		pages.WriteString("<url><loc>" + u + "</loc></url>\n")
	}
	pages.WriteString("</urlset>\n")
	if err := write("sitemap-pages.xml", []byte(pages.String())); err != nil {
		return err
	}
	index := `<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` + "\n" +
		"<sitemap><loc>" + siteURL + "/sitemap-pages.xml</loc></sitemap>\n" +
		"<sitemap><loc>" + siteURL + "/writing/sitemap.xml</loc></sitemap>\n" +
		"</sitemapindex>\n"
	if err := write("sitemap.xml", []byte(index)); err != nil {
		return err
	}
	return write("robots.txt", []byte("User-agent: *\nAllow: /\nDisallow: /admin\nSitemap: "+siteURL+"/sitemap.xml\n"))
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

// projectFacts lists a project's details; a project without a public repo
// says so instead of linking nowhere.
func projectFacts(lang, started, updated, source, live, demo string) []fact {
	facts := []fact{{K: "Language", V: lang}, {K: "Started", V: started}, {K: "Updated", V: updated}}
	if live != "" {
		facts = append(facts, fact{K: "Live", V: strings.TrimPrefix(live, "https://"), Href: live})
	}
	if demo != "" {
		facts = append(facts, fact{K: "Demo", V: "Video", Href: demo})
	}
	if source == "" {
		return append(facts, fact{K: "Source", V: "Private for now"})
	}
	return append(facts, fact{K: "Source", V: strings.TrimPrefix(source, "https://"), Href: source})
}

// awards lists the hackathon results the resume credits to a page.
func awards(s *site, page string) []fact {
	var out []fact
	for _, h := range s.Resume.Hackathons {
		if h.Page == page {
			out = append(out, fact{K: "Award", V: h.Result + ", " + h.Event + ", " + h.When, Href: h.Link})
		}
	}
	return out
}

// paragraph renders text as paragraphs, one per blank-line-separated block.
func paragraph(text string) template.HTML {
	var b strings.Builder
	for _, p := range strings.Split(text, "\n\n") {
		if p = strings.TrimSpace(p); p != "" {
			b.WriteString("<p>" + template.HTMLEscapeString(p) + "</p>")
		}
	}
	return template.HTML(b.String())
}

func write(name string, data []byte) error {
	path := filepath.Join(outDir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// copyAssets writes every file under dir to the site under prefix. Text gets
// the Brotli and gzip copies the server prefers, checked like the pages' own;
// pictures and video are already compressed, so they go as they are.
func copyAssets(dir, prefix string, dictionaryHash [sha256.Size]byte) error {
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		file := filepath.Join(prefix, rel)
		if err := write(file, data); err != nil {
			return err
		}
		switch strings.ToLower(filepath.Ext(path)) {
		case ".webp", ".jpg", ".jpeg", ".png", ".gif", ".mp4", ".webm", ".woff2":
			fmt.Printf("%6d %6s %6s  /%s\n", len(data), "-", "-", file)
			return nil
		}
		c, err := compress(data, "", dictionaryHash)
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		if err := writeCompressed(file, c, ""); err != nil {
			return err
		}
		fmt.Printf("%6d %6d %6s  /%s\n", len(data), len(c.br), "-", file)
		return nil
	})
}
