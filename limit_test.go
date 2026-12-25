package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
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

func TestLimiter_RefusesNewKeysWhenFull(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	l := newLimiter(2, time.Minute)
	l.now = func() time.Time { return now }

	for i := range maxLimiterKeys {
		if !l.allow(strconv.Itoa(i)) {
			t.Fatalf("key %d was refused before the limiter was full", i)
		}
	}
	if l.allow("one more") {
		t.Error("a new key was allowed when the limiter was full of keys still in use")
	}
	if !l.allow("0") {
		t.Error("a key the limiter already knows was refused")
	}
	if len(l.buckets) > maxLimiterKeys {
		t.Errorf("the limiter holds %d keys, more than its bound of %d", len(l.buckets), maxLimiterKeys)
	}
	now = now.Add(time.Hour)
	if !l.allow("one more") {
		t.Error("a new key was refused after the old ones had refilled")
	}
	if len(l.buckets) != 1 {
		t.Errorf("the limiter kept %d keys after they refilled, want only the new one", len(l.buckets))
	}
}

func TestVisitorKey(t *testing.T) {
	for _, tc := range []struct {
		name      string
		remote    string
		forwarded string
		flyHeader string
		cfg       Config
		want      string
	}{
		{"no proxy", "192.0.2.7:4711", "", "", Config{}, "192.0.2.7"},
		{"forged header without a proxy", "192.0.2.7:4711", "203.0.113.9", "", Config{}, "192.0.2.7"},
		{"forged header when only the links trust the proxy", "192.0.2.7:4711", "203.0.113.9", "", Config{TrustForwardedHeaders: true}, "192.0.2.7"},
		{"behind a proxy", "192.0.2.7:4711", "203.0.113.9", "", Config{TrustForwardedFor: true}, "203.0.113.9"},
		{"forged entry before the proxy's own", "192.0.2.7:4711", "10.0.0.1, 203.0.113.9", "", Config{TrustForwardedFor: true}, "203.0.113.9"},
		{"proxy that sent no header", "192.0.2.7:4711", "", "", Config{TrustForwardedFor: true}, "192.0.2.7"},
		{"header that holds no address", "192.0.2.7:4711", "anything-i-like", "", Config{TrustForwardedFor: true}, "192.0.2.7"},
		{"host that names the visitor in its own header", "192.0.2.7:4711", "203.0.113.9, 198.51.100.1", "203.0.113.9",
			Config{TrustForwardedFor: true, ClientIPHeader: "Fly-Client-IP"}, "203.0.113.9"},
		{"that header missing", "192.0.2.7:4711", "203.0.113.9, 198.51.100.1", "",
			Config{TrustForwardedFor: true, ClientIPHeader: "Fly-Client-IP"}, "198.51.100.1"},
		{"that header holding no address", "192.0.2.7:4711", "", "anything-i-like",
			Config{ClientIPHeader: "Fly-Client-IP"}, "192.0.2.7"},
		{"that header sent by a visitor when none is configured", "192.0.2.7:4711", "", "203.0.113.9", Config{}, "192.0.2.7"},
		{"IPv6 visitor", "[2001:db8:1:2:aaaa:bbbb:cccc:dddd]:4711", "", "", Config{}, "2001:db8:1:2::/64"},
		{"another address of the same IPv6 network", "[2001:db8:1:2::1]:4711", "", "", Config{}, "2001:db8:1:2::/64"},
		{"another IPv6 network", "[2001:db8:1:3::1]:4711", "", "", Config{}, "2001:db8:1:3::/64"},
		{"IPv6 visitor named by the host's header", "192.0.2.7:4711", "", "2001:db8:1:2::99",
			Config{ClientIPHeader: "Fly-Client-IP"}, "2001:db8:1:2::/64"},
		{"IPv4 address written as IPv6", "[::ffff:192.0.2.7]:4711", "", "", Config{}, "192.0.2.7"},
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = tc.remote
		if tc.forwarded != "" {
			r.Header.Set("X-Forwarded-For", tc.forwarded)
		}
		if tc.flyHeader != "" {
			r.Header.Set("Fly-Client-IP", tc.flyHeader)
		}
		if got := visitorKey(r, tc.cfg); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}

	// A visitor can send lines of a header themselves. A proxy that adds a
	// line of its own puts it after them.
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "192.0.2.7:4711"
	for _, header := range []string{"X-Forwarded-For", "Fly-Client-IP"} {
		r.Header.Add(header, "10.0.0.1")
		r.Header.Add(header, "203.0.113.9")
	}
	for name, cfg := range map[string]Config{
		"forged X-Forwarded-For line before the proxy's own":  {TrustForwardedFor: true},
		"forged line of the host's header before the proxy's": {ClientIPHeader: "Fly-Client-IP"},
	} {
		if got := visitorKey(r, cfg); got != "203.0.113.9" {
			t.Errorf("%s: got %q, want %q", name, got, "203.0.113.9")
		}
	}
}

func TestLimiter_RefundGivesTheEventBack(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	l := newLimiter(2, time.Minute)
	l.now = func() time.Time { return now }

	l.refund("never seen")
	if !l.allow("a") {
		t.Fatal("the first event was refused")
	}
	l.refund("a")
	if len(l.buckets) != 0 {
		t.Errorf("the limiter remembers %d keys after the only event was given back, want none", len(l.buckets))
	}
	if !l.allow("a") || !l.allow("a") {
		t.Fatal("an event of the burst was refused")
	}
	l.refund("a")
	if !l.allow("a") || l.allow("a") {
		t.Error("after one event was given back, exactly one more should be allowed")
	}
}

func TestNetworkKey(t *testing.T) {
	for visitor, want := range map[string]string{
		"2001:db8:1:2::/64": "2001:db8:1::/48",
		"2001:db8:1::/64":   "2001:db8:1::/48",
		"192.0.2.7":         "",
		"not an address":    "",
	} {
		if got, ok := networkKey(visitor); got != want || ok != (want != "") {
			t.Errorf("networkKey(%q) = %q, %v; want %q", visitor, got, ok, want)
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
	handler, _ := newTestHandler(t, Config{})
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

func TestNewBoard_IsLimitedPerIPv6Network(t *testing.T) {
	handler, _ := newTestHandler(t, Config{})
	form := url.Values{"title": {"League"}}

	for i := range newBoardBurst {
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

	for i := range networkBoardBurst {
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
	if n := len(a.newBoards.buckets); n != networkBoardBurst {
		t.Errorf("the limiter remembers %d visitors, want the %d that created a board", n, networkBoardBurst)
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

	for i := range allBoardsBurst {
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
	if n := len(a.newBoards.buckets); n != allBoardsBurst {
		t.Errorf("the limiter remembers %d visitors, want the %d that created a board", n, allBoardsBurst)
	}
	if n := len(a.networkBoards.buckets); n != 0 {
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
