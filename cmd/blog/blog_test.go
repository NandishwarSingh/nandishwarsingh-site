package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestMarkdown(t *testing.T) {
	got := string(markdown("## Day one\n\nI went to **Pondicherry** and *swam*.\nIt was <b>fun</b>.\n\n- tea\n- dosa\n\n> be kind\n\n[site](https://example.com) [bad](javascript:alert(1)) [rel](/writing/x/)"))
	for _, want := range []string{
		"<h2>Day one</h2>", "<p>I went to <b>Pondicherry</b> and <i>swam</i>. It was &lt;b&gt;fun&lt;/b&gt;.</p>",
		"<ul><li>tea</li><li>dosa</li></ul>", "<blockquote><p>be kind</p></blockquote>",
		`<a href="https://example.com">site</a>`, ` bad`, `<a href="/writing/x/">rel</a>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("markdown lacks %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "javascript:") {
		t.Error("a javascript: link survived")
	}
}

func TestStore(t *testing.T) {
	st, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := Post{Slug: "first-day", Title: "First day", Date: "2026-10-14", Status: "published", Body: "Hello."}
	b := Post{Slug: "second-day", Title: "Second day", Date: "2026-10-15", Status: "draft", Body: "More."}
	for _, p := range []Post{a, b} {
		if err := st.Save(p, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Save(Post{Slug: "first-day", Title: "Again", Date: "2026-10-15", Status: "draft"}, ""); err != errTaken {
		t.Errorf("a second post at the same address: err %v", err)
	}
	posts, _ := st.List()
	if len(posts) != 2 || posts[0].Slug != "second-day" {
		t.Fatalf("list, newest first: %+v", posts)
	}
	// Rename keeps one file.
	b.Slug = "day-two"
	if err := st.Save(b, "second-day"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Get("second-day"); err != errNotFound {
		t.Error("the old address still exists after a rename")
	}
	if err := st.Trash("day-two"); err != nil {
		t.Fatal(err)
	}
	tr, _ := st.Trashed()
	if len(tr) != 1 || tr[0].Post.Title != "Second day" {
		t.Fatalf("trash: %+v", tr)
	}
	if slug, err := st.Restore(tr[0].Name); err != nil || slug != "day-two" {
		t.Fatalf("restore: %s %v", slug, err)
	}
	if got, _ := st.Get("day-two"); got.Body != "More." {
		t.Errorf("restored post: %+v", got)
	}
	if _, err := st.Restore("../../etc/passwd"); err != errNotFound {
		t.Error("restore took a path outside the trash")
	}
	if slugify("My first day in Vellore!") != "my-first-day-in-vellore" {
		t.Error(slugify("My first day in Vellore!"))
	}
}

// The blog's pages must hash to styles the live CSP already allows.
func TestStyleHashes(t *testing.T) {
	r, err := newRenderer(t.TempDir(), t.TempDir(), 8)
	if err != nil {
		t.Fatal(err)
	}
	// board is the writing list's style (style-board.css).
	allowed := "'sha256-8jsC37x8bGyXkTMRK3KXV1v2UPLvUGhRAippFhq1s04=' 'sha256-WWqsG6aC7wn0a2dk4pNdsraojaV1HFNFhL6IlP6XWnE=' 'sha256-gSxDK1C64hc2zlkCNmfKlZpNBwoJ/ZVqwmUShsdxZvM=' 'sha256-406TsNn48h93F/CEsMrnkRE9TnltqZcz4MXH/HQyH5E='"
	for part, h := range r.hashes {
		if part == "post" {
			continue // new with the blog: added to the CSP when it was deployed
		}
		if !strings.Contains(allowed, h) {
			t.Errorf("%s style hash %s is not in the live CSP", part, h)
		}
	}
}

func testAdmin(t *testing.T) (*admin, string, *httptest.Server) {
	t.Helper()
	hash, err := hashCode("Doraemon-test")
	if err != nil {
		t.Fatal(err)
	}
	data, out := t.TempDir(), t.TempDir()
	st, _ := newStore(filepath.Join(data, "posts"))
	r, err := newRenderer(out, data, 8)
	if err != nil {
		t.Fatal(err)
	}
	a := newAdmin(st, r, hash, "https://nandishwarsingh.com")
	mux := http.NewServeMux()
	a.routes(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return a, out, srv
}

func post(t *testing.T, c *http.Client, u string, form url.Values) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, u, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://nandishwarsingh.com")
	req.Header.Set("X-Forwarded-For", "203.0.113.7")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestLoginLockout(t *testing.T) {
	_, _, srv := testAdmin(t)
	c := srv.Client()
	for i := 0; i < perIPFailures; i++ {
		if resp := post(t, c, srv.URL+"/admin/login", url.Values{"code": {"wrong"}}); resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("try %d: HTTP %d", i, resp.StatusCode)
		}
	}
	if resp := post(t, c, srv.URL+"/admin/login", url.Values{"code": {"Doraemon-test"}}); resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("after %d wrong codes the right one should wait: HTTP %d", perIPFailures, resp.StatusCode)
	}
}

func TestWriteAndPublish(t *testing.T) {
	a, out, srv := testAdmin(t)
	c := srv.Client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp := post(t, c, srv.URL+"/admin/login", url.Values{"code": {"Doraemon-test"}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login: HTTP %d", resp.StatusCode)
	}
	var cookie *http.Cookie
	for _, ck := range resp.Cookies() {
		if ck.Name == sessionCookie {
			cookie = ck
		}
	}
	if cookie == nil || !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("session cookie: %+v", cookie)
	}
	var csrf string
	a.mu.Lock()
	for _, s := range a.sessions {
		csrf = s.csrf
	}
	a.mu.Unlock()
	authed := func(path string, form url.Values) *http.Response {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "https://nandishwarsingh.com")
		req.AddCookie(cookie)
		r, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	form := url.Values{"title": {"A walk in Vellore"}, "date": {"2026-10-15"}, "body": {"It rained.\n\n- chai\n- rain"}, "action": {"publish"}}
	if r := authed("/admin/save", form); r.StatusCode != http.StatusForbidden {
		t.Fatalf("a save without the CSRF token: HTTP %d", r.StatusCode)
	}
	form.Set("csrf", csrf)
	if r := authed("/admin/save", form); r.StatusCode != http.StatusSeeOther {
		t.Fatalf("publish: HTTP %d, want a redirect", r.StatusCode)
	}
	page, err := os.ReadFile(filepath.Join(out, "writing", "a-walk-in-vellore", "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	if len(page) > maxPageBytes || !strings.Contains(string(page), "<li>chai</li>") || !strings.Contains(string(page), "15 October 2026") {
		t.Errorf("post page (%d bytes): %s", len(page), page)
	}
	list, _ := os.ReadFile(filepath.Join(out, "writing", "index.html"))
	if !regexp.MustCompile(`<span class="i">1</span><a href="/writing/a-walk-in-vellore/">A walk in Vellore</a><b>15 Oct 2026</b>`).Match(list) {
		t.Errorf("list page: %s", list)
	}
	if _, err := os.Stat(filepath.Join(out, "writing", "feed.xml.br")); err != nil {
		t.Error("feed has no Brotli copy")
	}

	// A post too long for one page is refused, not saved.
	long := form
	long.Set("title", "Long")
	long.Set("body", strings.Repeat("A long day of walking around the town. ", 200))
	if r := authed("/admin/save", long); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("an over-budget post: HTTP %d", r.StatusCode)
	}
	if _, err := a.store.Get("long"); err != errNotFound {
		t.Error("the over-budget post was saved")
	}

	// Delete, then restore.
	if r := authed("/admin/delete", url.Values{"csrf": {csrf}, "slug": {"a-walk-in-vellore"}}); r.StatusCode != http.StatusSeeOther {
		t.Fatalf("delete: HTTP %d", r.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(out, "writing", "a-walk-in-vellore", "index.html")); !os.IsNotExist(err) {
		t.Error("a deleted post is still published")
	}
	tr, _ := a.store.Trashed()
	if r := authed("/admin/restore", url.Values{"csrf": {csrf}, "name": {tr[0].Name}}); r.StatusCode != http.StatusSeeOther {
		t.Fatalf("restore: HTTP %d", r.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(out, "writing", "a-walk-in-vellore", "index.html")); err != nil {
		t.Error("the restored post is not published again")
	}
	_ = time.Now
}

// The editor must give the post back exactly, line breaks included.
func TestEditorKeepsLineBreaks(t *testing.T) {
	r, err := newRenderer(t.TempDir(), t.TempDir(), 8)
	if err != nil {
		t.Fatal(err)
	}
	body := "First line.\n\n## Heading\n\n- one\n- two"
	html, err := r.html("admin", "form", &page{Path: "/admin/", Title: "Edit", NoIndex: true,
		Admin: &adminView{Mode: "edit", Heading: "Edit post", LoggedIn: true, Post: Post{Title: "T", Date: "2026-10-15", Body: body}}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(html), ">First line.\n\n## Heading\n\n- one\n- two</textarea>") {
		t.Errorf("textarea lost the line breaks:\n%s", html)
	}
}

// A typed address is cleaned, a non-Latin title falls back to the date, and
// a taken address gets a number, instead of the save being refused.
func TestSaveFixesAddresses(t *testing.T) {
	a, out, srv := testAdmin(t)
	c := srv.Client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp := post(t, c, srv.URL+"/admin/login", url.Values{"code": {"Doraemon-test"}})
	var cookie *http.Cookie
	for _, ck := range resp.Cookies() {
		if ck.Name == sessionCookie {
			cookie = ck
		}
	}
	var csrf string
	a.mu.Lock()
	for _, s := range a.sessions {
		csrf = s.csrf
	}
	a.mu.Unlock()
	save := func(title, slug, body string) int {
		form := url.Values{"csrf": {csrf}, "title": {title}, "slug": {slug}, "date": {"2026-10-15"}, "body": {body}, "action": {"publish"}}
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/admin/save", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "https://nandishwarsingh.com")
		req.AddCookie(cookie)
		r, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return r.StatusCode
	}
	for _, c := range []struct{ title, slug, body, want string }{
		{"My First Post", "My First Post", "Hello.", "my-first-post"},
		{"पहला दिन", "", "Hello.", "2026-10-15"},
		{"My First Post", "", "A different day.", "my-first-post-2"},
	} {
		if code := save(c.title, c.slug, c.body); code != http.StatusSeeOther {
			t.Fatalf("%q: HTTP %d", c.title, code)
		}
		if _, err := os.Stat(filepath.Join(out, "writing", c.want, "index.html")); err != nil {
			t.Errorf("%q: no page at /writing/%s/", c.title, c.want)
		}
	}
}

// Publishing redirects (so a reload cannot resubmit), and the same new post
// sent twice stays one post.
func TestDoubleSubmitMakesOnePost(t *testing.T) {
	a, out, srv := testAdmin(t)
	c := srv.Client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp := post(t, c, srv.URL+"/admin/login", url.Values{"code": {"Doraemon-test"}})
	var cookie *http.Cookie
	for _, ck := range resp.Cookies() {
		if ck.Name == sessionCookie {
			cookie = ck
		}
	}
	var csrf string
	a.mu.Lock()
	for _, s := range a.sessions {
		csrf = s.csrf
	}
	a.mu.Unlock()
	form := url.Values{"csrf": {csrf}, "title": {"Drama"}, "slug": {"drama"}, "date": {"2026-10-15"}, "body": {"Missed class."}, "action": {"publish"}}
	for i := 0; i < 2; i++ {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/admin/save", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "https://nandishwarsingh.com")
		req.AddCookie(cookie)
		r, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if r.StatusCode != http.StatusSeeOther {
			t.Fatalf("submit %d: HTTP %d, want a redirect", i+1, r.StatusCode)
		}
	}
	posts, _ := a.store.List()
	if len(posts) != 1 {
		t.Fatalf("two submits made %d posts", len(posts))
	}
	if _, err := os.Stat(filepath.Join(out, "writing", "drama-2")); !os.IsNotExist(err) {
		t.Error("a duplicate page was published")
	}
	// The list page shows the outcome once.
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/admin/", nil)
	req.AddCookie(cookie)
	r, _ := c.Do(req)
	b := new(strings.Builder)
	io.Copy(b, r.Body)
	if !strings.Contains(b.String(), "Published") {
		t.Error("the list page does not show what happened")
	}
}

func TestOpeningHeadingThatRepeatsTheTitle(t *testing.T) {
	p := Post{Title: "Missed my first 2 classes!", Body: "# Missed my first  2 classes!\n\nSo today was..."}
	if got := postBody(p); got != "So today was..." {
		t.Errorf("got %q", got)
	}
	p.Body = "## Morning\n\nTea."
	if got := postBody(p); got != p.Body {
		t.Errorf("a heading that is not the title was dropped: %q", got)
	}
}

func TestDescriptionArticleDataAndSitemapDates(t *testing.T) {
	st, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := Post{Slug: "day-one", Title: "Day one", Date: "2026-10-16", Status: "published", Description: "A short summary.", Body: "Opening words of the post."}
	if err := st.Save(p, ""); err != nil {
		t.Fatal(err)
	}
	got, err := st.Get("day-one")
	if err != nil || got.Description != p.Description {
		t.Fatalf("description did not round-trip: %+v, %v", got, err)
	}
	bad := p
	bad.Description = "two\nlines"
	if validate(bad) == nil {
		t.Error("a description with a line break was accepted")
	}

	out := t.TempDir()
	r, err := newRenderer(out, t.TempDir(), 8)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Publish([]Post{got}, false); err != nil {
		t.Fatal(err)
	}
	page, err := os.ReadFile(filepath.Join(out, "writing", "day-one", "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`<meta name="description" content="A short summary.">`, `"@type":"BlogPosting"`,
		`"headline":"Day one"`, `"datePublished":"2026-10-16"`, `"name":"Nandishwar Singh"`} {
		if !strings.Contains(string(page), want) {
			t.Errorf("post page lacks %s", want)
		}
	}
	sm, err := os.ReadFile(filepath.Join(out, "writing", "sitemap.xml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"<loc>https://nandishwarsingh.com/writing/day-one/</loc><lastmod>2026-10-16</lastmod>",
		"<loc>https://nandishwarsingh.com/writing/</loc><lastmod>2026-10-16</lastmod>"} {
		if !strings.Contains(string(sm), want) {
			t.Errorf("sitemap lacks %s in:\n%s", want, sm)
		}
	}
}

func TestHideWriting(t *testing.T) {
	a, out, srv := testAdmin(t)
	if err := a.store.Save(Post{Slug: "secret-day", Title: "Secret day", Date: "2026-10-20", Status: "published", Body: "Shh."}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := a.publish(); err != nil {
		t.Fatal(err)
	}
	c := srv.Client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp := post(t, c, srv.URL+"/admin/login", url.Values{"code": {"Doraemon-test"}})
	var cookie *http.Cookie
	for _, ck := range resp.Cookies() {
		if ck.Name == sessionCookie {
			cookie = ck
		}
	}
	var csrf string
	a.mu.Lock()
	for _, s := range a.sessions {
		csrf = s.csrf
	}
	a.mu.Unlock()
	authed := func(path string, form url.Values) {
		t.Helper()
		form.Set("csrf", csrf)
		req, _ := http.NewRequest(http.MethodPost, srv.URL+path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "https://nandishwarsingh.com")
		req.AddCookie(cookie)
		r, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if r.StatusCode != http.StatusSeeOther {
			t.Fatalf("POST %s: HTTP %d", path, r.StatusCode)
		}
	}
	read := func(rel string) string {
		b, _ := os.ReadFile(filepath.Join(out, "writing", rel))
		return string(b)
	}

	authed("/admin/visibility", url.Values{"hide": {"1"}})
	if !a.hidden() {
		t.Fatal("not hidden after hiding")
	}
	if list := read("index.html"); !strings.Contains(list, "it's hidden") || !strings.Contains(list, "noindex") || strings.Contains(list, "Secret day") {
		t.Errorf("hidden /writing/ should show only the note, noindexed:\n%s", list)
	}
	if read("secret-day/index.html") != "" {
		t.Error("a post page is still public while hidden")
	}
	if feed := read("feed.xml"); strings.Contains(feed, "Secret day") {
		t.Error("the feed still lists a post while hidden")
	}

	// Publishing still works while hidden, and stays out of sight.
	authed("/admin/save", url.Values{"title": {"Written while hidden"}, "date": {"2026-10-22"}, "body": {"Still here."}, "action": {"publish"}})
	if p, err := a.store.Get("written-while-hidden"); err != nil || !p.Published() {
		t.Fatalf("post saved while hidden: %+v, %v", p, err)
	}
	if read("written-while-hidden/index.html") != "" {
		t.Error("a post published while hidden went public")
	}

	authed("/admin/visibility", url.Values{"hide": {"0"}})
	if a.hidden() {
		t.Fatal("still hidden after showing")
	}
	if list := read("index.html"); !strings.Contains(list, "Secret day") || !strings.Contains(list, "Written while hidden") {
		t.Errorf("showing again should list every post:\n%s", list)
	}
	if read("written-while-hidden/index.html") == "" {
		t.Error("the post published while hidden did not come back")
	}
}
