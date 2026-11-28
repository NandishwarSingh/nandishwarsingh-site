// Command blog runs the site's writing section: a private /admin page to
// write and publish posts, and the static /writing/ pages it renders after
// every change, in the same layout, styles and budgets as the rest of the
// site.
//
//	blog serve -addr 10.89.0.1:8084 -data /var/lib/nandishwarsingh-blog -out /srv/nandishwarsingh-blog-web
//	blog hash            reads a code on stdin, prints the ADMIN_CODE_HASH value
package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "hash" {
		code, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		code = strings.TrimRight(code, "\r\n")
		if code == "" {
			log.Fatal("give the code on stdin")
		}
		h, err := hashCode(code)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(h)
		return
	}
	if len(os.Args) < 2 || os.Args[1] != "serve" {
		fmt.Fprintln(os.Stderr, "usage: blog serve [flags] | blog hash")
		os.Exit(2)
	}
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	addr := fs.String("addr", "10.89.0.1:8084", "listen address (Caddy proxies /admin here)")
	data := fs.String("data", "/var/lib/nandishwarsingh-blog", "posts, trash and the proof cache")
	out := fs.String("out", "/srv/nandishwarsingh-blog-web", "web root; /writing/ is written here")
	bits := fs.Int("bits", 20, "proof-of-work leading zero bits for each page")
	fs.Parse(os.Args[2:])

	hash := os.Getenv("ADMIN_CODE_HASH")
	if _, _, _, err := parseHash(hash); err != nil {
		log.Fatal(err)
	}
	st, err := newStore(*data + "/posts")
	if err != nil {
		log.Fatal(err)
	}
	r, err := newRenderer(*out, *data, *bits)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("style hashes the CSP must allow: item %s, form %s, post %s", r.hashes["item"], r.hashes["form"], r.hashes["post"])
	a := newAdmin(st, r, hash, r.site.URL)
	if key := os.Getenv("INDEXNOW_KEY"); key != "" {
		a.indexNow = func(urls []string) { pingIndexNow(r.site.URL, key, urls) }
	}
	// A failed first render keeps the last release live and the editor up,
	// so a post pushed over the budget by a layout change can be fixed.
	if _, err := a.publish(); err != nil {
		log.Printf("first render failed, the last release stays live: %v", err)
	}

	mux := http.NewServeMux()
	a.routes(mux)
	srv := &http.Server{
		Addr:              *addr,
		Handler:           http.MaxBytesHandler(mux, 64<<10),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       20 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	log.Printf("listening on %s", *addr)
	log.Fatal(srv.ListenAndServe())
}

// pingIndexNow tells Bing and the other IndexNow engines about new pages.
// The key file is served by the main site at /<key>.txt.
func pingIndexNow(siteURL, key string, urls []string) {
	u, err := url.Parse(siteURL)
	if err != nil {
		return
	}
	body, _ := json.Marshal(map[string]any{"host": u.Host, "key": key, "keyLocation": siteURL + "/" + key + ".txt", "urlList": urls})
	c := &http.Client{Timeout: 20 * time.Second}
	resp, err := c.Post("https://api.indexnow.org/indexnow", "application/json; charset=utf-8", bytes.NewReader(body))
	if err != nil {
		log.Printf("indexnow: %v", err)
		return
	}
	resp.Body.Close()
	log.Printf("indexnow: %d urls, HTTP %d", len(urls), resp.StatusCode)
}

func base64Std(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
