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
	"strings"
)

const (
	maxPageBytes = 5000
	outDir       = "public"
)

type site struct {
	Name       string
	URL        string
	Headline   string
	Summary    string
	Email      string
	GitHub     string
	Interests  []string
	Research   []string
	Projects   []struct{ Name, URL, Lang, About string }
	Experience []struct{ Role, Org, Years, About string }
	Education  []struct{ What, Where, Years string }
	Posts      []post
}

type post struct {
	Slug, Title, Date, Description string
}

type page struct {
	Site        *site
	Path        string
	URL         string
	Title       string
	Description string
	NoIndex     bool
	CSS         template.CSS
	Post        *post
	Body        template.HTML
	Person      map[string]any
	template    string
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

	cssRaw, err := os.ReadFile("templates/style.css")
	if err != nil {
		return err
	}
	css := strings.ReplaceAll(strings.TrimSpace(string(cssRaw)), "\n", "")
	sum := sha256.Sum256([]byte(css))
	cssHash := "sha256-" + base64.StdEncoding.EncodeToString(sum[:])

	pages := []page{
		{Path: "/", template: "home", Title: s.Name, Description: s.Headline, Person: map[string]any{
			"@context": "https://schema.org", "@type": "Person", "name": s.Name, "url": s.URL, "sameAs": []string{s.GitHub},
		}},
		{Path: "/writing/", template: "writing", Title: "Writing · " + s.Name, Description: "Writing by " + s.Name + "."},
		{Path: "/resume/", template: "resume", Title: "Resume · " + s.Name, Description: "Resume of " + s.Name + "."},
		{Path: "/contact/", template: "contact", Title: "Contact · " + s.Name, Description: "Send " + s.Name + " a message."},
		{Path: "/contact/sent/", template: "sent", Title: "Message sent · " + s.Name, Description: "Your message was sent.", NoIndex: true},
		{Path: "/contact/error/", template: "error", Title: "Not sent · " + s.Name, Description: "Your message was not sent.", NoIndex: true},
		{Path: "/404.html", template: "notfound", Title: "Not found · " + s.Name, Description: "Page not found.", NoIndex: true, file: "404.html"},
	}
	for i := range s.Posts {
		p := &s.Posts[i]
		body, err := os.ReadFile(filepath.Join("content/writing", p.Slug+".html"))
		if err != nil {
			return err
		}
		pages = append(pages, page{
			Path: "/writing/" + p.Slug + "/", template: "post", Title: p.Title + " · " + s.Name,
			Description: p.Description, Post: p, Body: template.HTML(body),
		})
	}

	if err := os.RemoveAll(outDir); err != nil {
		return err
	}

	funcs := template.FuncMap{
		"join": func(items []string) string { return strings.Join(items, " · ") },
		"bare": func(url string) string { return strings.TrimPrefix(url, "https://") },
	}
	layout := template.Must(template.New("layout.html").Funcs(funcs).ParseFiles("templates/layout.html"))

	var oversized []string
	var indexable []string
	for _, p := range pages {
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

	fmt.Println("csp-style-hash:", cssHash)
	if len(oversized) > 0 {
		return fmt.Errorf("over %d bytes: %s", maxPageBytes, strings.Join(oversized, ", "))
	}
	return nil
}

func write(name string, data []byte) error {
	path := filepath.Join(outDir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}
