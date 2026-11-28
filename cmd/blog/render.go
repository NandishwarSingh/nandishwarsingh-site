package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html/template"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"site"
	"site/internal/pagekit"
)

// maxPageBytes is the site-wide page budget; budget leaves room for the
// proof-of-work comment.
const (
	maxPageBytes = 5000
	budget       = maxPageBytes - 24
)

// siteInfo is what the shared layout needs from content/site.json.
type siteInfo struct {
	Name, URL, GitHub, Email string
}

// page is the data the site's layout.html renders; it mirrors cmd/build.
type page struct {
	Site        *siteInfo
	Path, URL   string
	Title       string
	Description string
	NoIndex     bool
	LD          template.JS // schema.org structured data for the page
	CSS         template.CSS
	Item        *item
	List        *listView
	Admin       *adminView
}

type item struct {
	Section, Title, Lead string
	Facts                []struct{ K, V, Href string }
	Body                 template.HTML
	Prev, Next           *link
}

type link struct{ Title, Href string }

type listView struct {
	Hidden     bool // the section is hidden: show only the note, no posts
	Lead       template.HTML
	Rows       []listRow
	Prev, Next string
}

// listRow is one post in the list, laid out as a board row (style-board.css):
// number, title and date, then the opening words and the reading time.
type listRow struct {
	N                                int
	Slug, Title, Date, Excerpt, Read string
}

func rowsFor(posts []Post, offset int) []listRow {
	out := make([]listRow, len(posts))
	for i, p := range posts {
		text := plain(postBody(p))
		excerpt := text
		if len(excerpt) > 90 {
			excerpt = strings.TrimSpace(excerpt[:strings.LastIndex(excerpt[:90], " ")]) + "…"
		}
		minutes := max(1, (len(strings.Fields(text))+199)/200)
		out[i] = listRow{N: offset + i + 1, Slug: p.Slug, Title: p.Title, Date: shortDate(p.Date), Excerpt: excerpt,
			Read: fmt.Sprintf("%d min read", minutes)}
	}
	return out
}

func shortDate(d string) string {
	t, err := time.Parse("2006-01-02", d)
	if err != nil {
		return d
	}
	return t.Format("2 Jan 2006")
}

type renderer struct {
	out    string // web root; the section is out/writing, a symlink to a release
	state  string // proof-of-work cache lives here
	bits   int
	site   siteInfo
	layout *template.Template
	css    map[string]string
	hashes map[string]string // style part -> CSP hash

	mu     sync.Mutex
	proofs map[string]proof
}

type proof struct{ Page, Nonce string }

var ist = func() *time.Location {
	if loc, err := time.LoadLocation("Asia/Kolkata"); err == nil {
		return loc
	}
	return time.FixedZone("IST", 5*3600+1800)
}()

func newRenderer(out, state string, bits int) (*renderer, error) {
	raw, err := site.Files.ReadFile("content/site.json")
	if err != nil {
		return nil, err
	}
	r := &renderer{out: out, state: state, bits: bits, css: map[string]string{}, hashes: map[string]string{}, proofs: map[string]proof{}}
	if err := json.Unmarshal(raw, &r.site); err != nil {
		return nil, err
	}
	if r.layout, err = template.ParseFS(site.Files, "templates/layout.html"); err != nil {
		return nil, err
	}
	for _, part := range []string{"item", "form", "post", "board"} {
		css, err := stylesheet(part)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256([]byte(css))
		r.css[part] = css
		r.hashes[part] = "'sha256-" + base64Std(sum[:]) + "'"
	}
	if raw, err := os.ReadFile(filepath.Join(state, "proofs.json")); err == nil {
		json.Unmarshal(raw, &r.proofs)
	}
	return r, nil
}

// stylesheet joins the site's stylesheets exactly as cmd/build does, so the
// item and form hashes are ones the live CSP already allows. Posts add
// style-post.css (italics, quotes, spacing after lists) to the item styles.
func stylesheet(part string) (string, error) {
	files := []string{"templates/style.css", "templates/style-" + part + ".css"}
	if part == "post" {
		files = []string{"templates/style.css", "templates/style-item.css", "templates/style-post.css"}
	}
	var css strings.Builder
	for _, f := range files {
		raw, err := site.Files.ReadFile(f)
		if err != nil {
			return "", err
		}
		css.WriteString(strings.ReplaceAll(strings.TrimSpace(string(raw)), "\n", ""))
	}
	return css.String(), nil
}

var (
	newlineBetweenTags = regexp.MustCompile(`>\s*\n\s*<`)
	newlineInText      = regexp.MustCompile(`\s*\n\s*`)
)

// html renders one page with the layout, minified like cmd/build's pages.
// Admin pages are not minified: that would flatten the textarea.
func (r *renderer) html(name, style string, p *page) ([]byte, error) {
	t, err := template.Must(r.layout.Clone()).ParseFS(site.Files, "templates/"+name+".html")
	if err != nil {
		return nil, err
	}
	p.Site, p.CSS = &r.site, template.CSS(r.css[style])
	p.URL = r.site.URL + p.Path
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, "layout.html", p); err != nil {
		return nil, err
	}
	if name == "admin" {
		return buf.Bytes(), nil
	}
	out := newlineBetweenTags.ReplaceAll(buf.Bytes(), []byte("><"))
	out = newlineInText.ReplaceAll(out, []byte(" "))
	return bytes.TrimSpace(out), nil
}

// postBody is the post text without an opening heading that repeats the title
// ("# Day one" under the title "Day one"); the page shows the title already.
func postBody(p Post) string {
	first, rest, _ := strings.Cut(strings.TrimLeft(p.Body, "\n"), "\n")
	if h := strings.TrimSpace(strings.TrimLeft(first, "#")); strings.HasPrefix(first, "#") &&
		strings.EqualFold(strings.Join(strings.Fields(h), " "), strings.Join(strings.Fields(p.Title), " ")) {
		return strings.TrimLeft(rest, "\n")
	}
	return p.Body
}

// summary is the post's description, or else its opening words cut to n.
func summary(p Post, n int) string {
	if p.Description != "" {
		return p.Description
	}
	text := plain(postBody(p))
	if len(text) > n {
		text = strings.TrimSpace(text[:strings.LastIndex(text[:n], " ")]) + "…"
	}
	return text
}

// postPage renders a post's page (without its proof of work). The
// BlogPosting data tells search engines it is an article, when it was
// published and who wrote it. It is extra, so a post already at the page
// budget goes out without it rather than not at all.
func (r *renderer) postPage(p Post, newer, older *link) ([]byte, error) {
	pg := page{
		Path: "/writing/" + p.Slug + "/", Title: p.Title + " · " + r.site.Name, Description: summary(p, 155),
		Item: &item{Section: "Writing", Title: p.Title, Lead: longDate(p.Date), Body: markdown(postBody(p)), Prev: newer, Next: older},
	}
	plainPage := pg
	html, err := r.html("item", "post", &plainPage)
	if err != nil {
		return nil, err
	}
	ld, err := json.Marshal(map[string]any{
		"@context": "https://schema.org", "@type": "BlogPosting",
		"headline": p.Title, "datePublished": p.Date,
		"author": map[string]string{"@type": "Person", "name": r.site.Name},
	})
	if err != nil {
		return nil, err
	}
	pg.LD = template.JS(ld)
	withLD, err := r.html("item", "post", &pg)
	if err != nil || len(withLD) > budget {
		return html, nil
	}
	return withLD, nil
}

// PostSize is how many bytes a post's page would take, proof included.
func (r *renderer) PostSize(p Post) (int, error) {
	html, err := r.postPage(p, &link{Title: strings.Repeat("x", 60), Href: "/writing/" + strings.Repeat("x", 60) + "/"}, nil)
	return len(html) + 24, err
}

func longDate(d string) string {
	t, err := time.Parse("2006-01-02", d)
	if err != nil {
		return d
	}
	return t.Format("2 January 2006")
}

type built struct {
	path string // section-relative file, e.g. "my-post/index.html"
	data []byte
	html bool
}

// Publish renders the whole section from the published posts and swaps it
// in. It returns the public URLs of the pages written. When hidden, the
// section is only a note at /writing/ (kept out of search engines), with an
// empty feed and sitemap, and no URLs are returned.
func (r *renderer) Publish(all []Post, hidden bool) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var posts []Post
	for _, p := range all {
		if p.Published() {
			posts = append(posts, p)
		}
	}
	var files []built
	var urls []string
	if hidden {
		html, err := r.html("writing", "board", &page{Path: "/writing/", Title: "Writing · " + r.site.Name,
			Description: "Notes and posts by " + r.site.Name + ".", NoIndex: true, List: &listView{Hidden: true}})
		if err != nil {
			return nil, err
		}
		files = []built{{"index.html", html, true}, {"feed.xml", r.feed(nil), false}, {"sitemap.xml", sitemap(nil), false}}
		return nil, r.release(files)
	}
	var entries []sitemapEntry
	for i, p := range posts {
		var newer, older *link
		if i > 0 {
			newer = &link{Title: posts[i-1].Title, Href: "/writing/" + posts[i-1].Slug + "/"}
		}
		if i+1 < len(posts) {
			older = &link{Title: posts[i+1].Title, Href: "/writing/" + posts[i+1].Slug + "/"}
		}
		html, err := r.postPage(p, newer, older)
		if err != nil {
			return nil, err
		}
		files = append(files, built{p.Slug + "/index.html", html, true})
		urls = append(urls, r.site.URL+"/writing/"+p.Slug+"/")
		entries = append(entries, sitemapEntry{urls[len(urls)-1], p.Date})
	}
	lists, err := r.listPages(posts)
	if err != nil {
		return nil, err
	}
	for n, html := range lists {
		file := "index.html"
		if n > 0 {
			file = fmt.Sprintf("page/%d/index.html", n+1)
		}
		files = append(files, built{file, html, true})
		urls = append(urls, r.site.URL+"/writing/"+strings.TrimSuffix(file, "index.html"))
		// A list page changes when a post is published, so it carries the
		// newest post's date.
		newest := ""
		if len(posts) > 0 {
			newest = posts[0].Date
		}
		entries = append(entries, sitemapEntry{urls[len(urls)-1], newest})
	}
	files = append(files, built{"feed.xml", r.feed(posts), false}, built{"sitemap.xml", sitemap(entries), false})
	return urls, r.release(files)
}

// release proves, checks the budget of, and compresses the files, writes
// them as a new release and swaps it in.
func (r *renderer) release(files []built) error {
	var err error
	name := time.Now().UTC().Format("20060102T150405.000000000")
	rel := filepath.Join(r.out, ".releases", name)
	for _, f := range files {
		data := f.data
		if f.html {
			if data, err = r.prove(f.path, data); err != nil {
				return err
			}
			if len(data) > maxPageBytes {
				return fmt.Errorf("/writing/%s is %d bytes, over %d", strings.TrimSuffix(f.path, "index.html"), len(data), maxPageBytes)
			}
		}
		c, err := pagekit.Compress(data, "", [sha256.Size]byte{})
		if err != nil {
			return err
		}
		dst := filepath.Join(rel, f.path)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		for suffix, b := range map[string][]byte{"": data, ".br": c.Br, ".gz": c.Gz} {
			if err := os.WriteFile(dst+suffix, b, 0o644); err != nil {
				return err
			}
		}
	}
	if err := r.saveProofs(); err != nil {
		return err
	}
	if err := swapSymlink(filepath.Join(r.out, "writing"), filepath.Join(".releases", name)); err != nil {
		return err
	}
	pruneReleases(filepath.Join(r.out, ".releases"), name, 3)
	return nil
}

// listPages paginates the post list, as many rows per page as fit.
func (r *renderer) listPages(posts []Post) ([][]byte, error) {
	lead := template.HTML(`Notes from my days, written as they happen. <a href="/writing/feed.xml">Feed</a>`)
	var pages [][]byte
	rest := posts
	shown := 0 // rows on earlier pages, so numbering continues
	for n := 1; ; n++ {
		path := "/writing/"
		if n > 1 {
			path = fmt.Sprintf("/writing/page/%d/", n)
		}
		lv := &listView{Lead: lead}
		if n > 1 {
			lv.Prev = "/writing/"
			if n > 2 {
				lv.Prev = fmt.Sprintf("/writing/page/%d/", n-1)
			}
		}
		k := min(len(rest), 60)
		var html []byte
		for ; ; k-- {
			lv.Rows, lv.Next = rowsFor(rest[:k], shown), ""
			if k < len(rest) {
				lv.Next = fmt.Sprintf("/writing/page/%d/", n+1)
			}
			title := "Writing · " + r.site.Name
			if n > 1 {
				title = fmt.Sprintf("Writing, page %d · %s", n, r.site.Name)
			}
			var err error
			html, err = r.html("writing", "board", &page{Path: path, Title: title,
				Description: "Notes and posts by " + r.site.Name + ".", List: lv})
			if err != nil {
				return nil, err
			}
			if len(html) <= budget || k == 0 {
				break
			}
		}
		if k == 0 && len(rest) > 0 {
			return nil, fmt.Errorf("%s: one row does not fit the page budget", path)
		}
		pages = append(pages, html)
		shown += k
		rest = rest[k:]
		if len(rest) == 0 {
			return pages, nil
		}
	}
}

// feed is an Atom feed of the newest posts, trimmed to the page budget.
func (r *renderer) feed(posts []Post) []byte {
	esc := func(s string) string {
		var b bytes.Buffer
		xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	base := r.site.URL + "/writing/"
	updated := "2026-10-15T00:00:00Z"
	if len(posts) > 0 {
		updated = posts[0].Date + "T00:00:00Z"
	}
	head := fmt.Sprintf("<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<feed xmlns=\"http://www.w3.org/2005/Atom\">\n<title>Writing · %s</title>\n<link href=\"%s\"/>\n<link rel=\"self\" href=\"%sfeed.xml\"/>\n<id>%s</id>\n<updated>%s</updated>\n<author><name>%s</name></author>\n",
		esc(r.site.Name), base, base, base, updated, esc(r.site.Name))
	tail := "</feed>\n"
	var body strings.Builder
	for _, p := range posts {
		text := summary(p, 200)
		link := base + p.Slug + "/"
		entry := fmt.Sprintf("<entry><title>%s</title><link href=\"%s\"/><id>%s</id><updated>%sT00:00:00Z</updated><summary>%s</summary></entry>\n",
			esc(p.Title), link, link, p.Date, esc(text))
		if len(head)+body.Len()+len(entry)+len(tail) > maxPageBytes {
			break
		}
		body.WriteString(entry)
	}
	return []byte(head + body.String() + tail)
}

type sitemapEntry struct{ URL, Modified string }

func sitemap(entries []sitemapEntry) []byte {
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<urlset xmlns=\"http://www.sitemaps.org/schemas/sitemap/0.9\">\n")
	for _, e := range entries {
		b.WriteString("<url><loc>" + e.URL + "</loc>")
		if e.Modified != "" {
			b.WriteString("<lastmod>" + e.Modified + "</lastmod>")
		}
		b.WriteString("</url>\n")
	}
	b.WriteString("</urlset>\n")
	return []byte(b.String())
}

// prove appends the proof of work, reusing the nonce of an unchanged page.
func (r *renderer) prove(path string, body []byte) ([]byte, error) {
	sum := sha256.Sum256(body)
	id := hex.EncodeToString(sum[:])
	if c, ok := r.proofs[path]; ok && c.Page == id {
		if html := pagekit.WithNonce(body, c.Nonce); pagekit.ZeroBits(sha256.Sum256(html)) >= r.bits {
			return html, nil
		}
	}
	nonce, err := pagekit.Mine(body, r.bits)
	if err != nil {
		return nil, err
	}
	r.proofs[path] = proof{Page: id, Nonce: nonce}
	return pagekit.WithNonce(body, nonce), nil
}

func (r *renderer) saveProofs() error {
	raw, err := json.Marshal(r.proofs)
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(r.state, "proofs.json"), raw)
}

func swapSymlink(link, target string) error {
	tmp := link + ".next"
	os.Remove(tmp)
	if err := os.Symlink(target, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, link)
}

func pruneReleases(dir, live string, keep int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	slices.Sort(names)
	for i := 0; i < len(names)-keep; i++ {
		if names[i] != live {
			os.RemoveAll(filepath.Join(dir, names[i]))
		}
	}
}
