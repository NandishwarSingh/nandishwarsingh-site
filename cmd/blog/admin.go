package main

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	sessionCookie = "__Host-blog"
	sessionTTL    = 12 * time.Hour

	// A wrong code from one address locks that address out for a while;
	// the global cap stops a spread-out guessing run.
	perIPFailures  = 5
	perIPWindow    = 15 * time.Minute
	globalFailures = 30
	globalWindow   = time.Hour

	pbkdf2Iterations = 600_000
)

type adminView struct {
	Mode, Heading, Error, Message, CSRF, Old string
	LoggedIn, Hidden                         bool
	Posts                                    []Post
	Trash                                    []trashed
	Post                                     Post
}

type session struct {
	expires          time.Time
	csrf             string
	flash, flashFail string // shown once on the next list page
}

type admin struct {
	store    *store
	render   *renderer
	hash     string // pbkdf2-sha256$iterations$salt$key
	siteURL  string
	indexNow func(urls []string)
	// hiddenFile exists while the writing section is hidden (see visibility).
	hiddenFile string

	mu       sync.Mutex
	sessions map[string]*session
	failures map[string][]time.Time // client address -> failed logins
	global   []time.Time
	verify   chan struct{} // at most two PBKDF2 runs at once
	now      func() time.Time
}

func newAdmin(st *store, r *renderer, hash, siteURL string) *admin {
	return &admin{store: st, render: r, hash: hash, siteURL: siteURL, hiddenFile: filepath.Join(r.state, "hidden"),
		sessions: map[string]*session{}, failures: map[string][]time.Time{}, verify: make(chan struct{}, 2), now: time.Now}
}

func (a *admin) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /admin", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/admin/", http.StatusMovedPermanently)
	})
	mux.HandleFunc("GET /admin/{$}", a.home)
	mux.HandleFunc("POST /admin/login", a.login)
	mux.HandleFunc("POST /admin/logout", a.authed(a.logout))
	mux.HandleFunc("GET /admin/new", a.authed(a.newPost))
	mux.HandleFunc("GET /admin/edit/{slug}/", a.authed(a.edit))
	mux.HandleFunc("POST /admin/save", a.authed(a.save))
	mux.HandleFunc("POST /admin/delete", a.authed(a.delete))
	mux.HandleFunc("POST /admin/restore", a.authed(a.restore))
	mux.HandleFunc("POST /admin/visibility", a.authed(a.visibility))
}

// ---- pages --------------------------------------------------------------------

func (a *admin) page(w http.ResponseWriter, status int, v *adminView) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	html, err := a.render.html("admin", "form", &page{Path: "/admin/", Title: v.Heading + " · " + a.render.site.Name,
		Description: "Admin", NoIndex: true, Admin: v})
	if err != nil {
		log.Printf("admin page: %v", err)
		http.Error(w, "page error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	w.Write(html)
}

func (a *admin) home(w http.ResponseWriter, r *http.Request) {
	s := a.session(r)
	if s == nil {
		a.page(w, http.StatusOK, &adminView{Mode: "login", Heading: "Admin"})
		return
	}
	a.list(w, r, s, "", "")
}

// done ends a POST: it keeps the outcome for the list page and redirects
// there, so reloading the page cannot submit the form a second time.
func (a *admin) done(w http.ResponseWriter, r *http.Request, s *session, msg, problem string) {
	a.mu.Lock()
	s.flash, s.flashFail = msg, problem
	a.mu.Unlock()
	http.Redirect(w, r, "/admin/", http.StatusSeeOther)
}

func (a *admin) list(w http.ResponseWriter, r *http.Request, s *session, msg, problem string) {
	a.mu.Lock()
	if msg == "" && problem == "" {
		msg, problem = s.flash, s.flashFail
	}
	s.flash, s.flashFail = "", ""
	a.mu.Unlock()
	posts, err := a.store.List()
	if err != nil {
		problem = err.Error()
	}
	trash, _ := a.store.Trashed()
	a.page(w, http.StatusOK, &adminView{Mode: "list", Heading: "Writing", LoggedIn: true, CSRF: s.csrf,
		Posts: posts, Trash: trash, Message: msg, Error: problem, Hidden: a.hidden()})
}

func (a *admin) newPost(w http.ResponseWriter, r *http.Request, s *session) {
	a.page(w, http.StatusOK, &adminView{Mode: "edit", Heading: "New post", LoggedIn: true, CSRF: s.csrf,
		Post: Post{Date: a.now().In(ist).Format("2006-01-02")}})
}

func (a *admin) edit(w http.ResponseWriter, r *http.Request, s *session) {
	p, err := a.store.Get(r.PathValue("slug"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	a.page(w, http.StatusOK, &adminView{Mode: "edit", Heading: "Edit post", LoggedIn: true, CSRF: s.csrf, Post: p, Old: p.Slug})
}

func (a *admin) save(w http.ResponseWriter, r *http.Request, s *session) {
	p := Post{
		Title: strings.TrimSpace(r.FormValue("title")), Date: r.FormValue("date"),
		Slug: strings.TrimSpace(r.FormValue("slug")), Description: strings.TrimSpace(r.FormValue("description")),
		Body: r.FormValue("body"), Status: "draft",
	}
	old := r.FormValue("old")
	// The address is cleaned, not refused: "My First Post" becomes
	// my-first-post, and a title with no Latin letters falls back to the
	// date. A new post whose address is taken gets -2, -3...
	p.Slug = slugify(p.Slug)
	if p.Slug == "" {
		p.Slug = slugify(p.Title)
	}
	if p.Slug == "" {
		p.Slug = p.Date
	}
	if old == "" {
		// The same new post sent twice (a double click) updates the first
		// copy instead of making a second one.
		if posts, err := a.store.List(); err == nil {
			for _, q := range posts {
				if q.Title == p.Title && strings.TrimSpace(q.Body) == strings.TrimSpace(p.Body) {
					old, p.Slug = q.Slug, q.Slug
					break
				}
			}
		}
	}
	if old == "" {
		p.Slug = a.store.FreeSlug(p.Slug)
	}
	if r.FormValue("action") == "publish" {
		p.Status = "published"
	}
	retry := func(problem string) {
		log.Printf("admin: save refused: %s", problem)
		heading := "New post"
		if old != "" {
			heading = "Edit post"
		}
		a.page(w, http.StatusUnprocessableEntity, &adminView{Mode: "edit", Heading: heading, LoggedIn: true, CSRF: s.csrf,
			Post: p, Old: old, Error: problem})
	}
	if err := validate(p); err != nil {
		retry(err.Error())
		return
	}
	if p.Published() {
		size, err := a.render.PostSize(p)
		if err != nil {
			retry(err.Error())
			return
		}
		if size > maxPageBytes {
			over := size - maxPageBytes
			retry(fmt.Sprintf("Too long to publish: the page would be %d bytes, %d over the %d-byte limit (about %d words too many). Shorten it or split it into two posts; it was not saved.",
				size, over, maxPageBytes, over/6+1))
			return
		}
	}
	if err := a.store.Save(p, old); err != nil {
		retry(err.Error())
		return
	}
	msg := "Saved “" + p.Title + "” as a draft."
	if urls, err := a.publish(); err != nil {
		retry("Saved, but the blog could not be rebuilt: " + err.Error())
		return
	} else if p.Published() && a.hidden() {
		msg = "Published “" + p.Title + "”. Writing is hidden, so it shows up when you make writing visible again."
	} else if p.Published() {
		msg = "Published “" + p.Title + "” at " + a.siteURL + "/writing/" + p.Slug + "/"
		if a.indexNow != nil {
			go a.indexNow(urls)
		}
	}
	a.done(w, r, s, msg, "")
}

func (a *admin) delete(w http.ResponseWriter, r *http.Request, s *session) {
	slug := r.FormValue("slug")
	if err := a.store.Trash(slug); err != nil {
		a.done(w, r, s, "", err.Error())
		return
	}
	if _, err := a.publish(); err != nil {
		a.done(w, r, s, "", "Deleted, but the blog could not be rebuilt: "+err.Error())
		return
	}
	a.done(w, r, s, "Deleted. It is under Deleted below if you want it back.", "")
}

func (a *admin) restore(w http.ResponseWriter, r *http.Request, s *session) {
	slug, err := a.store.Restore(r.FormValue("name"))
	if err != nil {
		a.done(w, r, s, "", err.Error())
		return
	}
	if _, err := a.publish(); err != nil {
		a.done(w, r, s, "", "Restored, but the blog could not be rebuilt: "+err.Error())
		return
	}
	a.done(w, r, s, "Restored /writing/"+slug+"/.", "")
}

func (a *admin) publish() ([]string, error) {
	posts, err := a.store.List()
	if err != nil {
		return nil, err
	}
	return a.render.Publish(posts, a.hidden())
}

// visibility hides or shows the whole writing section. While hidden,
// /writing/ shows only a short note, and posts can still be written and
// published; they all come back when it's shown again. The setting is a
// file in the data directory, so it survives restarts and deploys.
func (a *admin) visibility(w http.ResponseWriter, r *http.Request, s *session) {
	hide := r.FormValue("hide") == "1"
	var err error
	if hide {
		err = os.WriteFile(a.hiddenFile, nil, 0o600)
	} else if err = os.Remove(a.hiddenFile); errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if err != nil {
		a.done(w, r, s, "", "Could not change it: "+err.Error())
		return
	}
	urls, err := a.publish()
	if err != nil {
		a.done(w, r, s, "", "Changed, but the blog could not be rebuilt: "+err.Error())
		return
	}
	if hide {
		a.done(w, r, s, "Writing is hidden. /writing/ shows only the note, and you can keep writing and publishing.", "")
		return
	}
	if a.indexNow != nil && len(urls) > 0 {
		go a.indexNow(urls)
	}
	a.done(w, r, s, "Writing is visible again.", "")
}

func (a *admin) hidden() bool {
	_, err := os.Stat(a.hiddenFile)
	return err == nil
}

// ---- auth ---------------------------------------------------------------------

func (a *admin) login(w http.ResponseWriter, r *http.Request) {
	if !a.sameOrigin(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	ip := clientIP(r)
	if wait := a.lockedOut(ip); wait > 0 {
		a.page(w, http.StatusTooManyRequests, &adminView{Mode: "login", Heading: "Admin",
			Error: fmt.Sprintf("Too many wrong codes. Try again in %d minutes.", int(wait.Minutes())+1)})
		return
	}
	a.verify <- struct{}{}
	ok := checkCode(a.hash, r.FormValue("code"))
	<-a.verify
	if !ok {
		a.failed(ip)
		log.Printf("admin: wrong code from %s", ip)
		a.page(w, http.StatusUnauthorized, &adminView{Mode: "login", Heading: "Admin", Error: "Wrong code."})
		return
	}
	a.mu.Lock()
	delete(a.failures, ip)
	token, csrf := randomToken(), randomToken()
	a.sessions[token] = &session{expires: a.now().Add(sessionTTL), csrf: csrf}
	a.mu.Unlock()
	log.Printf("admin: login from %s", ip)
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: token, Path: "/", MaxAge: int(sessionTTL.Seconds()),
		Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	http.Redirect(w, r, "/admin/", http.StatusSeeOther)
}

func (a *admin) logout(w http.ResponseWriter, r *http.Request, s *session) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		a.mu.Lock()
		delete(a.sessions, c.Value)
		a.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, Secure: true, HttpOnly: true,
		SameSite: http.SameSiteStrictMode})
	http.Redirect(w, r, "/admin/", http.StatusSeeOther)
}

// authed wraps a handler that needs a session; POSTs also need the
// session's CSRF token and a same-origin request.
func (a *admin) authed(h func(http.ResponseWriter, *http.Request, *session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s := a.session(r)
		if s == nil {
			if r.Method == http.MethodGet {
				http.Redirect(w, r, "/admin/", http.StatusSeeOther)
				return
			}
			http.Error(w, "log in first", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodPost {
			if !a.sameOrigin(r) || subtle.ConstantTimeCompare([]byte(r.FormValue("csrf")), []byte(s.csrf)) != 1 {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
		}
		h(w, r, s)
	}
}

func (a *admin) session(r *http.Request) *session {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.sessions[c.Value]
	if !ok {
		return nil
	}
	if a.now().After(s.expires) {
		delete(a.sessions, c.Value)
		return nil
	}
	return s
}

// sameOrigin rejects cross-site POSTs. Browsers send Origin on form POSTs
// (the site's Referrer-Policy is same-origin, not no-referrer).
func (a *admin) sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	return o == "" || o == a.siteURL
}

func (a *admin) lockedOut(ip string) time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	a.failures[ip] = recent(a.failures[ip], now.Add(-perIPWindow))
	a.global = recent(a.global, now.Add(-globalWindow))
	if f := a.failures[ip]; len(f) >= perIPFailures {
		return f[0].Add(perIPWindow).Sub(now)
	}
	if len(a.global) >= globalFailures {
		return a.global[0].Add(globalWindow).Sub(now)
	}
	return 0
}

func (a *admin) failed(ip string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.failures[ip] = append(a.failures[ip], a.now())
	a.global = append(a.global, a.now())
}

func recent(ts []time.Time, since time.Time) []time.Time {
	i := 0
	for i < len(ts) && ts[i].Before(since) {
		i++
	}
	return ts[i:]
}

func clientIP(r *http.Request) string {
	if f := r.Header.Get("X-Forwarded-For"); f != "" {
		return strings.TrimSpace(strings.Split(f, ",")[0])
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// hashCode derives the stored form of the admin code.
func hashCode(code string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, err := pbkdf2.Key(sha256.New, code, salt, pbkdf2Iterations, 32)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", pbkdf2Iterations, base64.RawURLEncoding.EncodeToString(salt),
		base64.RawURLEncoding.EncodeToString(key)), nil
}

var errBadHash = errors.New("ADMIN_CODE_HASH is not a pbkdf2-sha256 hash")

func parseHash(h string) (iter int, salt, key []byte, err error) {
	parts := strings.Split(h, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" {
		return 0, nil, nil, errBadHash
	}
	if iter, err = strconv.Atoi(parts[1]); err != nil || iter < 100_000 {
		return 0, nil, nil, errBadHash
	}
	if salt, err = base64.RawURLEncoding.DecodeString(parts[2]); err != nil {
		return 0, nil, nil, errBadHash
	}
	if key, err = base64.RawURLEncoding.DecodeString(parts[3]); err != nil || len(key) != 32 {
		return 0, nil, nil, errBadHash
	}
	return iter, salt, key, nil
}

func checkCode(hash, code string) bool {
	iter, salt, key, err := parseHash(hash)
	if err != nil || code == "" || len(code) > 200 {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, code, salt, iter, len(key))
	return err == nil && subtle.ConstantTimeCompare(got, key) == 1
}
