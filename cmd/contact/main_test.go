package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testOrigin = "https://nandishwarsingh.com"

func newTestServer(t *testing.T) *server {
	t.Helper()
	s := newServer(testOrigin, filepath.Join(t.TempDir(), "messages.jsonl"))
	s.now = func() time.Time { return time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC) }
	return s
}

func validForm() url.Values {
	return url.Values{"name": {"Ada"}, "email": {"ada@example.com"}, "message": {"Hello there"}}
}

func post(s *server, ip string, body string, edit func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/contact/send", strings.NewReader(body))
	r.Header.Set("Content-Type", formContentType)
	r.Header.Set("Origin", testOrigin)
	r.Header.Set("X-Forwarded-For", ip)
	if edit != nil {
		edit(r)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func storedMessages(t *testing.T, s *server) []message {
	t.Helper()
	f, err := os.Open(s.store)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []message
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var m message
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
}

func TestRequests(t *testing.T) {
	withField := func(key, value string) string {
		f := validForm()
		f.Set(key, value)
		return f.Encode()
	}
	cases := []struct {
		name       string
		body       string
		edit       func(*http.Request)
		wantStatus int
		wantTo     string
		wantStored int
	}{
		{name: "valid", body: validForm().Encode(), wantStatus: 303, wantTo: sentPage, wantStored: 1},
		{name: "wrong method", body: validForm().Encode(), edit: func(r *http.Request) { r.Method = http.MethodGet }, wantStatus: 405},
		{name: "wrong path", body: validForm().Encode(), edit: func(r *http.Request) { r.URL.Path = "/contact/other" }, wantStatus: 404},
		{name: "json content type", body: `{"name":"Ada"}`, edit: func(r *http.Request) { r.Header.Set("Content-Type", "application/json") }, wantStatus: 415},
		{name: "missing origin", body: validForm().Encode(), edit: func(r *http.Request) { r.Header.Del("Origin") }, wantStatus: 403},
		{name: "foreign origin", body: validForm().Encode(), edit: func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }, wantStatus: 403},
		{name: "oversized body", body: withField("message", strings.Repeat("a", maxBodyBytes)), wantStatus: 413},
		{name: "honeypot filled", body: withField(honeypotFieldName, "http://spam.example"), wantStatus: 303, wantTo: sentPage},
		{name: "empty name", body: withField("name", "   "), wantStatus: 303, wantTo: errorPage},
		{name: "name too long", body: withField("name", strings.Repeat("a", maxNameRunes+1)), wantStatus: 303, wantTo: errorPage},
		{name: "name at limit", body: withField("name", strings.Repeat("é", maxNameRunes)), wantStatus: 303, wantTo: sentPage, wantStored: 1},
		{name: "empty message", body: withField("message", ""), wantStatus: 303, wantTo: errorPage},
		{name: "message too long", body: withField("message", strings.Repeat("a", maxMessageRunes+1)), wantStatus: 303, wantTo: errorPage},
		{name: "bad email", body: withField("email", "not-an-email"), wantStatus: 303, wantTo: errorPage},
		{name: "email with display name", body: withField("email", "Ada <ada@example.com>"), wantStatus: 303, wantTo: errorPage},
		{name: "email too long", body: withField("email", strings.Repeat("a", 250)+"@example.com"), wantStatus: 303, wantTo: errorPage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestServer(t)
			w := post(s, "203.0.113.7", tc.body, tc.edit)
			if w.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", w.Code, tc.wantStatus)
			}
			if got := w.Header().Get("Location"); got != tc.wantTo {
				t.Fatalf("Location = %q, want %q", got, tc.wantTo)
			}
			if got := len(storedMessages(t, s)); got != tc.wantStored {
				t.Fatalf("stored = %d, want %d", got, tc.wantStored)
			}
		})
	}
}

func TestStoredMessage(t *testing.T) {
	s := newTestServer(t)
	post(s, "203.0.113.7", validForm().Encode(), nil)
	got := storedMessages(t, s)
	want := message{Time: s.now(), IP: "203.0.113.7", Name: "Ada", Email: "ada@example.com", Message: "Hello there"}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("stored %+v, want %+v", got, want)
	}
	info, err := os.Stat(s.store)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("store permissions = %o, want 600", perm)
	}
}

func TestPerIPLimit(t *testing.T) {
	s := newTestServer(t)
	for i := range messagesPerIP {
		if w := post(s, "203.0.113.7", validForm().Encode(), nil); w.Header().Get("Location") != sentPage {
			t.Fatalf("message %d rejected", i+1)
		}
	}
	if w := post(s, "203.0.113.7", validForm().Encode(), nil); w.Header().Get("Location") != errorPage {
		t.Fatal("message over the per-IP limit was accepted")
	}
	if w := post(s, "198.51.100.9", validForm().Encode(), nil); w.Header().Get("Location") != sentPage {
		t.Fatal("another IP was blocked by the first IP's limit")
	}

	later := s.now().Add(perIPWindow)
	s.now = func() time.Time { return later }
	if w := post(s, "203.0.113.7", validForm().Encode(), nil); w.Header().Get("Location") != sentPage {
		t.Fatal("IP still blocked after the window passed")
	}
}

func TestLastForwardedHopIsTheClient(t *testing.T) {
	s := newTestServer(t)
	for range messagesPerIP {
		post(s, "1.1.1.1, 203.0.113.7", validForm().Encode(), nil)
	}
	if w := post(s, "2.2.2.2, 203.0.113.7", validForm().Encode(), nil); w.Header().Get("Location") != errorPage {
		t.Fatal("a spoofed first hop bypassed the per-IP limit")
	}
}

func TestDailyLimit(t *testing.T) {
	s := newTestServer(t)
	for i := range messagesPerDay {
		ip := fmt.Sprintf("198.51.100.%d", i)
		if w := post(s, ip, validForm().Encode(), nil); w.Header().Get("Location") != sentPage {
			t.Fatalf("message %d rejected", i+1)
		}
	}
	if w := post(s, "203.0.113.200", validForm().Encode(), nil); w.Header().Get("Location") != errorPage {
		t.Fatal("message over the daily limit was accepted")
	}

	tomorrow := s.now().Add(24 * time.Hour)
	s.now = func() time.Time { return tomorrow }
	if w := post(s, "203.0.113.200", validForm().Encode(), nil); w.Header().Get("Location") != sentPage {
		t.Fatal("daily limit did not reset the next day")
	}
}

func TestFullStore(t *testing.T) {
	s := newTestServer(t)
	if err := os.WriteFile(s.store, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(s.store, maxStoreBytes); err != nil {
		t.Fatal(err)
	}
	if w := post(s, "203.0.113.7", validForm().Encode(), nil); w.Header().Get("Location") != errorPage {
		t.Fatal("message accepted into a full store")
	}
	if info, _ := os.Stat(s.store); info.Size() != maxStoreBytes {
		t.Fatalf("store grew to %d bytes", info.Size())
	}

	if err := os.Truncate(s.store, 0); err != nil {
		t.Fatal(err)
	}
	for i := range messagesPerIP {
		if w := post(s, "203.0.113.7", validForm().Encode(), nil); w.Header().Get("Location") != sentPage {
			t.Fatalf("message %d rejected: a failed write used up the per-IP quota", i+1)
		}
	}
}
