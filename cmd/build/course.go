package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
)

const (
	courseFile = "content/linux.json"
	courseDir  = "content/linux"
	coursePath = "/linux/"
)

// course is the Linux course at /linux/: modules of lessons in reading
// order, each module optionally ending in a guided project. Every lesson
// and project is written in content/linux/<slug>.md.
type course struct {
	Lead string
	// Live puts the course on the site, with lessons not written yet
	// listed as coming soon. Until then a normal build keeps /linux/ a
	// "coming soon" page, and only `go run ./cmd/build -drafts` builds the
	// course, for previewing it locally.
	Live    bool
	Modules []struct {
		Title   string
		Lessons []courseEntry
		Project *courseEntry
	}
}

type courseEntry struct {
	Slug, Title, Summary string
	Minutes              int
	Reel                 string // the Instagram reel for this lesson, once it is posted
}

// lesson is one lesson or project page.
type lesson struct {
	Label    string // "Lesson 4" or "Project 1"
	Title    string
	Summary  string
	Facts    []fact
	Contents []link
	Body     template.HTML
	Prev     *link
	Next     *link
}

// courseIndex is the /linux/ page: every module with its lessons and
// project, linked once they are written.
type courseIndex struct {
	Lead    string
	Modules []courseModule
}

type courseModule struct {
	Title   string
	Start   int // the number of its first lesson
	Lessons []courseRow
	Project *courseRow
}

type courseRow struct {
	Label, Title, Summary, Href string // Href is empty until the page is written
	Minutes                     int
}

func (b *builder) coursePages(drafts bool) ([]page, error) {
	s := &b.site
	raw, err := os.ReadFile(courseFile)
	if err != nil {
		return nil, err
	}
	var c course
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", courseFile, err)
	}
	if !c.Live && !drafts {
		return []page{{Path: coursePath, template: "linux", style: "item", Title: "Learn Linux · " + s.Name, Description: "Linux lessons by " + s.Name + ".", NoIndex: true}}, nil
	}

	type written struct {
		entry  courseEntry
		kind   string // "Lesson" or "Project"
		number int
		uses   string // for a project, the lessons it practises
		body   string
	}
	var pages []written
	index := &courseIndex{Lead: c.Lead}
	lessons, projects := 0, 0
	for _, mod := range c.Modules {
		m := courseModule{Title: mod.Title, Start: lessons + 1}
		for _, e := range mod.Lessons {
			lessons++
			row, body, err := courseRowFor(e, "Lesson", lessons)
			if err != nil {
				return nil, err
			}
			m.Lessons = append(m.Lessons, row)
			if body != "" {
				pages = append(pages, written{entry: e, kind: "Lesson", number: lessons, body: body})
			}
		}
		if e := mod.Project; e != nil {
			projects++
			row, body, err := courseRowFor(*e, "Project", projects)
			if err != nil {
				return nil, err
			}
			m.Project = &row
			if body != "" {
				pages = append(pages, written{entry: *e, kind: "Project", number: projects, uses: fmt.Sprintf("Lessons %d to %d", m.Start, lessons), body: body})
			}
		}
		index.Modules = append(index.Modules, m)
	}

	out := []page{{
		Path: coursePath, template: "course", style: "lesson", Course: index, NoIndex: !c.Live,
		Title: "Learn Linux · " + s.Name, Description: c.Lead,
	}}
	for n, w := range pages {
		l := &lesson{Label: w.kind + " " + strconv.Itoa(w.number), Title: w.entry.Title, Summary: w.entry.Summary}
		l.Body, l.Contents = markdown(w.body)
		of := lessons
		if w.kind == "Project" {
			of = projects
		}
		l.Facts = append(l.Facts, fact{K: w.kind, V: strconv.Itoa(w.number) + " of " + strconv.Itoa(of)})
		if w.entry.Minutes > 0 {
			l.Facts = append(l.Facts, fact{K: "Time", V: "About " + strconv.Itoa(w.entry.Minutes) + " minutes"})
		}
		if w.uses != "" {
			l.Facts = append(l.Facts, fact{K: "Uses", V: w.uses})
		}
		if w.entry.Reel != "" {
			l.Facts = append(l.Facts, fact{K: "Reel", V: "Watch on Instagram", Href: w.entry.Reel})
		}
		if n > 0 {
			l.Prev = &link{Title: pages[n-1].entry.Title, Href: coursePath + pages[n-1].entry.Slug + "/"}
		}
		if n+1 < len(pages) {
			l.Next = &link{Title: pages[n+1].entry.Title, Href: coursePath + pages[n+1].entry.Slug + "/"}
		}
		out = append(out, page{
			Path: coursePath + w.entry.Slug + "/", template: "lesson", style: "lesson", Lesson: l, NoIndex: !c.Live,
			Title: w.entry.Title + " · " + s.Name, Description: w.entry.Summary,
		})
	}
	return out, nil
}

// courseRowFor reads an entry's page. A page not written yet stays out of
// the build, and the index lists it as coming soon.
func courseRowFor(e courseEntry, kind string, number int) (courseRow, string, error) {
	row := courseRow{Label: kind + " " + strconv.Itoa(number), Title: e.Title, Summary: e.Summary, Minutes: e.Minutes}
	raw, err := os.ReadFile(filepath.Join(courseDir, e.Slug+".md"))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return row, "", nil
	case err != nil:
		return row, "", fmt.Errorf("%s (%s): %w", row.Label, e.Title, err)
	}
	row.Href = coursePath + e.Slug + "/"
	return row, string(raw), nil
}
