package scoreboard

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func postNew(handler http.Handler, remoteAddr string, form url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/new", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.RemoteAddr = remoteAddr
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func TestNewBoard_IsLimitedPerAddress(t *testing.T) {
	handler, _ := newTestHandler(t, Config{})
	form := url.Values{"title": {"League"}, "kind": {"match"}}

	for i := range visitorBurst {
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

func TestNewBoard_IsLimitedPerIPv6Network(t *testing.T) {
	handler, _ := newTestHandler(t, Config{})
	form := url.Values{"title": {"League"}}

	for i := range visitorBurst {
		addr := fmt.Sprintf("[2001:db8:1:2::%x]:1000", i+1)
		if w := postNew(handler, addr, form); w.Code != http.StatusSeeOther {
			t.Fatalf("board %d: got HTTP %d, want a redirect", i+1, w.Code)
		}
	}
	if w := postNew(handler, "[2001:db8:1:2:ffff::1]:1000", form); w.Code != http.StatusTooManyRequests {
		t.Errorf("a new address of the same network: got HTTP %d, want 429", w.Code)
	}
	if w := postNew(handler, "[2001:db8:1:3::1]:1000", form); w.Code != http.StatusSeeOther {
		t.Errorf("another network: got HTTP %d, want a redirect", w.Code)
	}
}

// A provider often gives one customer a /48 network, which holds 65,536 of
// the /64 networks that each count as a visitor. Together they get one
// allowance, and a visitor who is refused for it is not remembered.
func TestNewBoard_IsLimitedPerWiderIPv6Network(t *testing.T) {
	handler, a := newTestHandler(t, Config{})
	form := url.Values{"title": {"League"}}

	for i := range networkBurst {
		addr := fmt.Sprintf("[2001:db8:1:%x::1]:1000", i+1)
		if w := postNew(handler, addr, form); w.Code != http.StatusSeeOther {
			t.Fatalf("board %d: got HTTP %d, want a redirect", i+1, w.Code)
		}
	}
	for i := range 50 {
		addr := fmt.Sprintf("[2001:db8:1:f%03x::1]:1000", i)
		if w := postNew(handler, addr, form); w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
			t.Fatalf("a new /64 of the same /48: got HTTP %d, Retry-After %q; want 429 with Retry-After", w.Code, w.Header().Get("Retry-After"))
		}
	}
	if n := len(a.limits.visitor.buckets); n != networkBurst {
		t.Errorf("the limiter remembers %d visitors, want the %d that created a board", n, networkBurst)
	}
	if w := postNew(handler, "[2001:db8:2:1::1]:1000", form); w.Code != http.StatusSeeOther {
		t.Errorf("another /48: got HTTP %d, want a redirect", w.Code)
	}
	if w := postNew(handler, "192.0.2.7:1000", form); w.Code != http.StatusSeeOther {
		t.Errorf("an IPv4 address: got HTTP %d, want a redirect", w.Code)
	}
}

func TestNewBoard_IsLimitedOverall(t *testing.T) {
	handler, a := newTestHandler(t, Config{})
	form := url.Values{"title": {"League"}}

	for i := range everyoneBurst {
		addr := fmt.Sprintf("198.51.%d.%d:1000", i/250, i%250+1)
		if w := postNew(handler, addr, form); w.Code != http.StatusSeeOther {
			t.Fatalf("board %d: got HTTP %d, want a redirect", i+1, w.Code)
		}
	}
	w := postNew(handler, "203.0.113.200:1000", form)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Errorf("one board too many overall, from a new address: got HTTP %d, Retry-After %q; want 429 with Retry-After", w.Code, w.Header().Get("Retry-After"))
	}
	if w := postNew(handler, "[2001:db8:9:1::1]:1000", form); w.Code != http.StatusTooManyRequests {
		t.Errorf("one board too many overall, from an IPv6 address: got HTTP %d, want 429", w.Code)
	}
	// The refusals were not those visitors' doing: they cost them nothing
	// of their own allowance, and the limiters do not remember them.
	if n := len(a.limits.visitor.buckets); n != everyoneBurst {
		t.Errorf("the limiter remembers %d visitors, want the %d that created a board", n, everyoneBurst)
	}
	if n := len(a.limits.network.buckets); n != 0 {
		t.Errorf("the limiter remembers %d networks, want none: no IPv6 visitor created a board", n)
	}
}

func TestNewBoard_RefusesBadForms(t *testing.T) {
	handler, _ := newTestHandler(t, Config{})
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
