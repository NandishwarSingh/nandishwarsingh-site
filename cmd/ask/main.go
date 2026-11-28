// Command ask answers the chat on /ask/: it takes a visitor's question and the
// last few turns, asks the MorphScreen API with the site's own facts as the
// system prompt, and streams the answer back as server-sent events. Nothing a
// visitor types is stored or logged; only a count per day is kept, for the cap.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"site"
)

const (
	askPath        = "/api/ask"
	maxBodyBytes   = 32 << 10
	maxQuestion    = 500  // runes in a visitor's question
	maxAnswer      = 8000 // runes in an earlier answer sent back as history
	maxMessages    = 6    // the last three questions and answers
	questionsPerIP = 10
	perIPWindow    = time.Hour
	answerTimeout  = 2 * time.Minute
	maxTokens      = 3000
)

// Messages a visitor may see. They name no internals.
const (
	msgInvalid = "Ask a question of up to 500 characters."
	msgPerIP   = "That's 10 questions this hour. Try again later, or use the contact page."
	msgDaily   = "The chat has given all its answers for today. It's back tomorrow; the resume and the contact page are always here."
	msgBusy    = "The chat is answering someone else. Try again in a few seconds."
	msgFailed  = "The answer couldn't be made just now. Try again in a minute."
)

// ist is the day the daily cap counts in: it resets at midnight in India.
var ist = time.FixedZone("IST", 5*3600+1800)

var errPerIP, errDaily = errors.New("per-IP limit"), errors.New("daily limit")

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type server struct {
	origin, api, model string
	morphscreenKey     string
	openRouterKey      string
	prompt             string
	images             []map[string]string
	perDay             int
	state              string
	client             *http.Client
	slots              chan struct{}
	now                func() time.Time

	mu       sync.Mutex
	recentBy map[string][]time.Time
	day      string
	dayCount int
}

type dayCount struct {
	Day   string `json:"day"`
	Count int    `json:"count"`
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != askPath {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mediaType != "application/json" {
		fail(w, http.StatusUnsupportedMediaType, "unsupported media type")
		return
	}
	if r.Header.Get("Origin") != s.origin {
		fail(w, http.StatusForbidden, "forbidden")
		return
	}

	var req struct {
		Messages []message `json:"messages"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !valid(req.Messages) {
		fail(w, http.StatusBadRequest, msgInvalid)
		return
	}

	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		w.Header().Set("Retry-After", "10")
		fail(w, http.StatusServiceUnavailable, msgBusy)
		return
	}
	switch err := s.admit(clientIP(r)); {
	case errors.Is(err, errPerIP):
		w.Header().Set("Retry-After", "3600")
		fail(w, http.StatusTooManyRequests, msgPerIP)
		return
	case errors.Is(err, errDaily):
		fail(w, http.StatusTooManyRequests, msgDaily)
		return
	case err != nil:
		log.Print("count: ", err)
		fail(w, http.StatusInternalServerError, msgFailed)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), answerTimeout)
	defer cancel()
	s.answer(ctx, w, req.Messages)
}

// valid accepts a short conversation that alternates and ends with a question.
func valid(msgs []message) bool {
	if len(msgs) == 0 || len(msgs) > maxMessages || len(msgs)%2 == 0 {
		return false
	}
	for i, m := range msgs {
		want, limit := "user", maxQuestion
		if i%2 == 1 {
			want, limit = "assistant", maxAnswer
		}
		n := utf8.RuneCountInString(strings.TrimSpace(m.Content))
		if m.Role != want || n == 0 || n > limit || !utf8.ValidString(m.Content) {
			return false
		}
	}
	return true
}

// admit counts one answer against the visitor's hour and the day.
func (s *server) admit(ip string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	if today := now.In(ist).Format(time.DateOnly); s.day != today {
		s.day, s.dayCount = today, 0
	}
	if s.dayCount >= s.perDay {
		return errDaily
	}
	for addr, times := range s.recentBy {
		kept := times[:0]
		for _, t := range times {
			if now.Sub(t) < perIPWindow {
				kept = append(kept, t)
			}
		}
		if len(kept) == 0 {
			delete(s.recentBy, addr)
		} else {
			s.recentBy[addr] = kept
		}
	}
	if len(s.recentBy[ip]) >= questionsPerIP {
		return errPerIP
	}
	s.recentBy[ip] = append(s.recentBy[ip], now)
	s.dayCount++
	return s.save()
}

// save keeps today's count, so a restart doesn't hand out a fresh day.
func (s *server) save() error {
	raw, err := json.Marshal(dayCount{Day: s.day, Count: s.dayCount})
	if err != nil {
		return err
	}
	tmp := s.state + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.state)
}

func (s *server) load() error {
	raw, err := os.ReadFile(s.state)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var d dayCount
	if err := json.Unmarshal(raw, &d); err != nil {
		return err
	}
	s.day, s.dayCount = d.Day, d.Count
	return nil
}

// chunk is the part of a streamed chat completion chunk the chat reads.
type chunk struct {
	Choices []struct {
		Delta struct {
			Content string `json:"content"`
		} `json:"delta"`
	} `json:"choices"`
	MorphScreen *struct {
		Repair *struct {
			Repaired bool   `json:"repaired"`
			Text     string `json:"text"`
		} `json:"repair"`
	} `json:"morphscreen"`
	Error *struct {
		Type string `json:"type"`
	} `json:"error"`
}

// answer asks the API and streams what comes back to the visitor as events:
// {"text"} for each piece, {"repaired"} when the API fixed the answer and it
// should be drawn again, {"error"} if it failed, and {"done"} at the end.
func (s *server) answer(ctx context.Context, w http.ResponseWriter, msgs []message) {
	body, err := json.Marshal(map[string]any{
		"model":       s.model,
		"stream":      true,
		"max_tokens":  maxTokens,
		"temperature": 0.3,
		"messages":    append([]message{{Role: "system", Content: s.prompt}}, msgs...),
		// Packs for showing and teaching, not for collecting: no device, inputs,
		// commerce or scheduling. Pictures are his own, served from this site.
		"morphscreen": map[string]any{"packs": []string{"data", "media", "interactive", "docs"}, "images": s.images, "repair": true},
	})
	if err != nil {
		fail(w, http.StatusInternalServerError, msgFailed)
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.api+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		fail(w, http.StatusInternalServerError, msgFailed)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("X-MorphScreen-Key", s.morphscreenKey)
	if s.openRouterKey != "" {
		req.Header.Set("Authorization", "Bearer "+s.openRouterKey)
	}

	res, err := s.client.Do(req)
	if err != nil {
		log.Print("api: ", err)
		fail(w, http.StatusBadGateway, msgFailed)
		return
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		var e struct {
			Error struct{ Type string } `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&e)
		log.Printf("api: %d %s", res.StatusCode, e.Error.Type)
		switch {
		case res.StatusCode == http.StatusPaymentRequired || e.Error.Type == "daily_limit_reached":
			fail(w, http.StatusTooManyRequests, msgDaily)
			return
		case res.StatusCode == http.StatusTooManyRequests:
			w.Header().Set("Retry-After", "30")
			fail(w, http.StatusServiceUnavailable, msgBusy)
			return
		}
		fail(w, http.StatusBadGateway, msgFailed)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	send := func(v any) {
		raw, _ := json.Marshal(v)
		fmt.Fprintf(w, "data: %s\n\n", raw)
		if flusher != nil {
			flusher.Flush()
		}
	}

	lines := bufio.NewScanner(res.Body)
	lines.Buffer(make([]byte, 64<<10), 2<<20)
	for lines.Scan() {
		data, ok := strings.CutPrefix(lines.Text(), "data: ")
		if !ok {
			continue
		}
		if data == "[DONE]" {
			break
		}
		var c chunk
		if err := json.Unmarshal([]byte(data), &c); err != nil {
			continue
		}
		if c.Error != nil {
			log.Print("api stream: ", c.Error.Type)
			send(map[string]string{"error": msgFailed})
			return
		}
		for _, ch := range c.Choices {
			if ch.Delta.Content != "" {
				send(map[string]string{"text": ch.Delta.Content})
			}
		}
		if m := c.MorphScreen; m != nil && m.Repair != nil && m.Repair.Repaired && m.Repair.Text != "" {
			send(map[string]string{"repaired": m.Repair.Text})
		}
	}
	if err := lines.Err(); err != nil {
		log.Print("api stream: ", err)
		send(map[string]string{"error": msgFailed})
		return
	}
	send(map[string]bool{"done": true})
}

func fail(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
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

func main() {
	addr := flag.String("addr", "10.89.0.1:8085", "listen address")
	origin := flag.String("origin", "https://nandishwarsingh.com", "allowed Origin header")
	api := flag.String("api", "https://api.morphscreen.com", "MorphScreen API base URL")
	model := flag.String("model", "deepseek/deepseek-v4.1-flash", "OpenRouter model")
	perDay := flag.Int("per-day", 100, "answers a day, counted in IST")
	atOnce := flag.Int("at-once", 2, "answers streaming at once")
	state := flag.String("state", "/var/lib/nandishwarsingh-ask/today.json", "where today's count is kept")
	flag.Parse()

	s := &server{
		origin: *origin, api: strings.TrimRight(*api, "/"), model: *model,
		morphscreenKey: os.Getenv("MORPHSCREEN_KEY"),
		openRouterKey:  os.Getenv("OPENROUTER_KEY"),
		perDay:         *perDay,
		state:          *state,
		client:         &http.Client{Timeout: answerTimeout},
		slots:          make(chan struct{}, *atOnce),
		now:            time.Now,
		recentBy:       map[string][]time.Time{},
	}
	if s.morphscreenKey == "" {
		log.Fatal("MORPHSCREEN_KEY is not set")
	}
	var err error
	if s.prompt, err = systemPrompt(site.Files); err != nil {
		log.Fatal(err)
	}
	if s.images, err = appImages(site.Files); err != nil {
		log.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(s.state), 0o700); err != nil {
		log.Fatal(err)
	}
	if err := s.load(); err != nil {
		log.Fatal(err)
	}

	srv := &http.Server{
		Addr:              *addr,
		Handler:           s,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      answerTimeout + 30*time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    8 << 10,
	}
	log.Fatal(srv.ListenAndServe())
}
