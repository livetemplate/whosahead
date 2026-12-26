package scoreboard

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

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
