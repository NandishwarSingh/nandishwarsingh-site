package main

import (
	"encoding/json"
	"errors"
	"flag"
	"log"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	maxBodyBytes      = 8 << 10
	maxNameRunes      = 100
	maxEmailBytes     = 254
	maxMessageRunes   = 4000
	messagesPerIP     = 3
	perIPWindow       = time.Hour
	messagesPerDay    = 30
	maxStoreBytes     = 10 << 20
	sentPage          = "/contact/sent/"
	errorPage         = "/contact/error/"
	formContentType   = "application/x-www-form-urlencoded"
	honeypotFieldName = "website"
)

var (
	errStoreFull   = errors.New("message store is full")
	errRateLimited = errors.New("rate limited")
)

type message struct {
	Time    time.Time `json:"time"`
	IP      string    `json:"ip"`
	Name    string    `json:"name"`
	Email   string    `json:"email"`
	Message string    `json:"message"`
}

type server struct {
	origin string
	store  string
	now    func() time.Time

	mu       sync.Mutex
	recentBy map[string][]time.Time
	day      string
	dayCount int
}

func newServer(origin, store string) *server {
	return &server{origin: origin, store: store, now: time.Now, recentBy: map[string][]time.Time{}}
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/contact/send" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mediaType != formContentType {
		http.Error(w, "unsupported media type", http.StatusUnsupportedMediaType)
		return
	}
	if r.Header.Get("Origin") != s.origin {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	if err := r.ParseForm(); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
			return
		}
		redirect(w, r, errorPage)
		return
	}

	if r.PostForm.Get(honeypotFieldName) != "" {
		redirect(w, r, sentPage)
		return
	}

	m := message{
		IP:      clientIP(r),
		Name:    strings.TrimSpace(r.PostForm.Get("name")),
		Email:   strings.TrimSpace(r.PostForm.Get("email")),
		Message: strings.TrimSpace(r.PostForm.Get("message")),
	}
	if !valid(m) {
		redirect(w, r, errorPage)
		return
	}

	if err := s.accept(m); err != nil {
		if !errors.Is(err, errRateLimited) {
			log.Print("store: ", err)
		}
		redirect(w, r, errorPage)
		return
	}
	redirect(w, r, sentPage)
}

func (s *server) accept(m message) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	m.Time = now.UTC()

	today := m.Time.Format(time.DateOnly)
	if s.day != today {
		s.day, s.dayCount = today, 0
	}
	if s.dayCount >= messagesPerDay {
		return errRateLimited
	}

	for ip, times := range s.recentBy {
		kept := times[:0]
		for _, t := range times {
			if now.Sub(t) < perIPWindow {
				kept = append(kept, t)
			}
		}
		if len(kept) == 0 {
			delete(s.recentBy, ip)
		} else {
			s.recentBy[ip] = kept
		}
	}
	if len(s.recentBy[m.IP]) >= messagesPerIP {
		return errRateLimited
	}

	if err := s.append(m); err != nil {
		return err
	}
	s.recentBy[m.IP] = append(s.recentBy[m.IP], now)
	s.dayCount++
	return nil
}

func (s *server) append(m message) error {
	f, err := os.OpenFile(s.store, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() >= maxStoreBytes {
		return errStoreFull
	}

	line, err := json.Marshal(m)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	return err
}

func valid(m message) bool {
	nameRunes := utf8.RuneCountInString(m.Name)
	messageRunes := utf8.RuneCountInString(m.Message)
	if nameRunes == 0 || nameRunes > maxNameRunes || messageRunes == 0 || messageRunes > maxMessageRunes {
		return false
	}
	if len(m.Email) > maxEmailBytes {
		return false
	}
	addr, err := mail.ParseAddress(m.Email)
	return err == nil && addr.Address == m.Email
}

func clientIP(r *http.Request) string {
	if forwarded := r.Header.Get("X-Forwarded-For"); forwarded != "" {
		hops := strings.Split(forwarded, ",")
		return strings.TrimSpace(hops[len(hops)-1])
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func redirect(w http.ResponseWriter, r *http.Request, path string) {
	http.Redirect(w, r, path, http.StatusSeeOther)
}

func main() {
	addr := flag.String("addr", "10.89.0.1:8083", "listen address")
	origin := flag.String("origin", "https://nandishwarsingh.com", "allowed Origin header")
	store := flag.String("store", "/var/lib/nandishwarsingh-contact/messages.jsonl", "message store")
	flag.Parse()

	srv := &http.Server{
		Addr:              *addr,
		Handler:           newServer(*origin, *store),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    8 << 10,
	}
	log.Fatal(srv.ListenAndServe())
}
