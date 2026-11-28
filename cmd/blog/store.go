package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Post is one blog post. Status is "draft" or "published". Description is
// optional: the summary search engines show instead of the opening words.
type Post struct {
	Slug, Title, Date, Status, Description, Body string
}

func (p Post) Published() bool { return p.Status == "published" }

// store keeps posts as text files: a short header, a blank line, then the
// Markdown body. Deleted posts move to trash/ and can be restored.
type store struct {
	dir string
	mu  sync.Mutex
}

var (
	reSlug = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	reDate = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

	errNotFound = errors.New("no such post")
	errTaken    = errors.New("another post already uses that address")
)

func newStore(dir string) (*store, error) {
	for _, d := range []string{dir, filepath.Join(dir, "trash")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	return &store{dir: dir}, nil
}

func (s *store) path(slug string) string { return filepath.Join(s.dir, slug+".md") }

// List returns every post, newest first.
func (s *store) List() ([]Post, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	names, err := filepath.Glob(filepath.Join(s.dir, "*.md"))
	if err != nil {
		return nil, err
	}
	var out []Post
	for _, n := range names {
		p, err := readPost(n)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b Post) int {
		if c := strings.Compare(b.Date, a.Date); c != 0 {
			return c
		}
		return strings.Compare(a.Slug, b.Slug)
	})
	return out, nil
}

func (s *store) Get(slug string) (Post, error) {
	if !reSlug.MatchString(slug) {
		return Post{}, errNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := readPost(s.path(slug))
	if errors.Is(err, os.ErrNotExist) {
		return Post{}, errNotFound
	}
	return p, err
}

// Save writes a post. oldSlug is the address it had before ("" for a new
// post); renaming checks that the new address is free.
func (s *store) Save(p Post, oldSlug string) error {
	if err := validate(p); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.Slug != oldSlug {
		if _, err := os.Stat(s.path(p.Slug)); err == nil {
			return errTaken
		}
	}
	if err := writeAtomic(s.path(p.Slug), formatPost(p)); err != nil {
		return err
	}
	if oldSlug != "" && oldSlug != p.Slug {
		return os.Remove(s.path(oldSlug))
	}
	return nil
}

// FreeSlug returns slug, or slug-2, slug-3... if a post already has it.
func (s *store) FreeSlug(slug string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	try := slug
	for n := 2; n < 100; n++ {
		if _, err := os.Stat(s.path(try)); errors.Is(err, os.ErrNotExist) {
			return try
		}
		try = fmt.Sprintf("%s-%d", slug, n)
	}
	return try
}

// Trash moves a post out of the blog; Restore brings it back.
func (s *store) Trash(slug string) error {
	if !reSlug.MatchString(slug) {
		return errNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	dst := filepath.Join(s.dir, "trash", fmt.Sprintf("%s.%d.md", slug, time.Now().Unix()))
	if err := os.Rename(s.path(slug), dst); errors.Is(err, os.ErrNotExist) {
		return errNotFound
	} else {
		return err
	}
}

// Trashed lists deleted posts, newest deletion first: file name -> post.
func (s *store) Trashed() ([]trashed, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	names, err := filepath.Glob(filepath.Join(s.dir, "trash", "*.md"))
	if err != nil {
		return nil, err
	}
	var out []trashed
	for _, n := range names {
		p, err := readPost(n)
		if err != nil {
			continue
		}
		out = append(out, trashed{Name: filepath.Base(n), Post: p})
	}
	slices.SortFunc(out, func(a, b trashed) int { return strings.Compare(b.Name, a.Name) })
	return out, nil
}

type trashed struct {
	Name string
	Post Post
}

var reTrashName = regexp.MustCompile(`^([a-z0-9]+(?:-[a-z0-9]+)*)\.\d+\.md$`)

func (s *store) Restore(name string) (string, error) {
	m := reTrashName.FindStringSubmatch(name)
	if m == nil {
		return "", errNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := os.Stat(s.path(m[1])); err == nil {
		return "", errTaken
	}
	if err := os.Rename(filepath.Join(s.dir, "trash", name), s.path(m[1])); errors.Is(err, os.ErrNotExist) {
		return "", errNotFound
	} else if err != nil {
		return "", err
	}
	return m[1], nil
}

func validate(p Post) error {
	switch {
	case !reSlug.MatchString(p.Slug) || len(p.Slug) > 80:
		return errors.New("the address may use lowercase letters, digits and single dashes, up to 80 characters")
	case strings.TrimSpace(p.Title) == "" || len(p.Title) > 120 || strings.ContainsAny(p.Title, "\n\r"):
		return errors.New("the title must be one line of up to 120 characters")
	case !reDate.MatchString(p.Date):
		return errors.New("the date must look like 2026-10-15")
	case p.Status != "draft" && p.Status != "published":
		return errors.New("unknown status")
	case len(p.Description) > 200 || strings.ContainsAny(p.Description, "\n\r"):
		return errors.New("the description must be one line of up to 200 characters")
	case len(p.Body) > 20000:
		return errors.New("the post is longer than 20,000 characters")
	}
	if _, err := time.Parse("2006-01-02", p.Date); err != nil {
		return errors.New("that date does not exist")
	}
	return nil
}

func formatPost(p Post) []byte {
	head := "title: " + p.Title + "\ndate: " + p.Date + "\nstatus: " + p.Status + "\n"
	if p.Description != "" {
		head += "description: " + p.Description + "\n"
	}
	return []byte(head + "\n" + strings.TrimRight(strings.ReplaceAll(p.Body, "\r\n", "\n"), "\n") + "\n")
}

func readPost(path string) (Post, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Post{}, err
	}
	head, body, _ := strings.Cut(string(raw), "\n\n")
	p := Post{Slug: strings.TrimSuffix(filepath.Base(path), ".md"), Body: strings.TrimRight(body, "\n")}
	if m := reTrashName.FindStringSubmatch(filepath.Base(path)); m != nil {
		p.Slug = m[1]
	}
	for _, line := range strings.Split(head, "\n") {
		k, v, _ := strings.Cut(line, ": ")
		switch k {
		case "title":
			p.Title = v
		case "date":
			p.Date = v
		case "status":
			p.Status = v
		case "description":
			p.Description = v
		}
	}
	return p, nil
}

func writeAtomic(path string, data []byte) error {
	tmp := path + ".tmp." + strconv.Itoa(os.Getpid())
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// slugify turns a title into an address: "My first day!" -> "my-first-day".
func slugify(title string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(title) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		case !dash && b.Len() > 0:
			b.WriteByte('-')
			dash = true
		}
	}
	s := strings.TrimSuffix(b.String(), "-")
	if len(s) > 60 {
		s = strings.TrimSuffix(s[:60], "-")
	}
	return s
}
