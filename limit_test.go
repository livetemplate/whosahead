package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestLimiter_AllowsABurstThenRefills(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	l := newLimiter(3, time.Minute)
	l.now = func() time.Time { return now }

	for i := range 3 {
		if !l.allow("a") {
			t.Fatalf("event %d of the burst was refused", i+1)
		}
	}
	if l.allow("a") {
		t.Error("a fourth event at once was allowed")
	}
	if !l.allow("b") {
		t.Error("another key was refused")
	}
	now = now.Add(59 * time.Second)
	if l.allow("a") {
		t.Error("an event was allowed before the refill interval passed")
	}
	now = now.Add(time.Second)
	if !l.allow("a") || l.allow("a") {
		t.Error("after one interval exactly one more event should be allowed")
	}
	now = now.Add(time.Hour)
	for i := range 3 {
		if !l.allow("a") {
			t.Fatalf("after a long wait, event %d of a new burst was refused", i+1)
		}
	}
	if l.allow("a") {
		t.Error("a long wait gave more than one burst")
	}
}

func TestClientIP(t *testing.T) {
	for _, tc := range []struct {
		name      string
		forwarded string
		flyHeader string
		cfg       Config
		want      string
	}{
		{"no proxy", "", "", Config{}, "192.0.2.7"},
		{"forged header without a proxy", "203.0.113.9", "", Config{}, "192.0.2.7"},
		{"behind a proxy", "203.0.113.9", "", Config{TrustForwardedHeaders: true}, "203.0.113.9"},
		{"forged entry before the proxy's own", "10.0.0.1, 203.0.113.9", "", Config{TrustForwardedHeaders: true}, "203.0.113.9"},
		{"proxy that sent no header", "", "", Config{TrustForwardedHeaders: true}, "192.0.2.7"},
		{"host that names the visitor in its own header", "203.0.113.9, 198.51.100.1", "203.0.113.9",
			Config{TrustForwardedHeaders: true, ClientIPHeader: "Fly-Client-IP"}, "203.0.113.9"},
		{"that header missing", "203.0.113.9, 198.51.100.1", "",
			Config{TrustForwardedHeaders: true, ClientIPHeader: "Fly-Client-IP"}, "198.51.100.1"},
		{"that header sent by a visitor when none is configured", "", "203.0.113.9", Config{}, "192.0.2.7"},
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "192.0.2.7:4711"
		if tc.forwarded != "" {
			r.Header.Set("X-Forwarded-For", tc.forwarded)
		}
		if tc.flyHeader != "" {
			r.Header.Set("Fly-Client-IP", tc.flyHeader)
		}
		if got := clientIP(r, tc.cfg); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func postNew(handler http.Handler, remoteAddr string, form url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/new", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.RemoteAddr = remoteAddr
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func TestNewBoard_IsLimitedPerAddress(t *testing.T) {
	handler := Handler(newTestStore(t), Config{})
	form := url.Values{"title": {"League"}, "kind": {"match"}}

	for i := range newBoardBurst {
		if w := postNew(handler, "192.0.2.7:1000", form); w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/c/") {
			t.Fatalf("board %d: got HTTP %d to %q, want a redirect to the control page", i+1, w.Code, w.Header().Get("Location"))
		}
	}
	w := postNew(handler, "192.0.2.7:2000", form)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Errorf("one board too many: got HTTP %d, Retry-After %q; want 429 with Retry-After", w.Code, w.Header().Get("Retry-After"))
	}
	if w := postNew(handler, "192.0.2.8:1000", form); w.Code != http.StatusSeeOther {
		t.Errorf("another address: got HTTP %d, want a redirect", w.Code)
	}
}

func TestNewBoard_RefusesBadForms(t *testing.T) {
	handler := Handler(newTestStore(t), Config{})
	for _, tc := range []struct {
		name string
		form url.Values
		want int
	}{
		{"unknown kind", url.Values{"kind": {"tournament"}}, http.StatusBadRequest},
		{"long title", url.Values{"title": {strings.Repeat("x", maxTitleLen+1)}}, http.StatusBadRequest},
		{"no fields", url.Values{}, http.StatusSeeOther},
		{"oversized body", url.Values{"title": {"x"}, "junk": {strings.Repeat("x", 2*maxFormBytes)}}, http.StatusBadRequest},
	} {
		if w := postNew(handler, "192.0.2.7:1000", tc.form); w.Code != tc.want {
			t.Errorf("%s: got HTTP %d, want %d", tc.name, w.Code, tc.want)
		}
	}
}
