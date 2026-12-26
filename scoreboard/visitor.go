package scoreboard

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// visitorKey names the visitor a request came from, for limits per
// visitor. In order: the header the host's proxy is known to set, if one is
// configured; behind a reverse proxy that is known to add it, the last
// address in X-Forwarded-For; otherwise the address of the connection. A
// header that does not hold an address is not used.
//
// A visitor can send lines of either header themselves. A proxy that adds
// a line of its own puts it after them, so the last line is the one read.
func visitorKey(r *http.Request, cfg Config) string {
	if cfg.ClientIPHeader != "" {
		if key, ok := addressKey(lastLine(r.Header, cfg.ClientIPHeader)); ok {
			return key
		}
	}
	if cfg.TrustForwardedFor {
		forwarded := strings.Split(lastLine(r.Header, "X-Forwarded-For"), ",")
		if key, ok := addressKey(forwarded[len(forwarded)-1]); ok {
			return key
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if key, ok := addressKey(host); ok {
		return key
	}
	return host
}

// lastLine is the last line of a header that a request can carry several
// times, or "" when it has none.
func lastLine(h http.Header, name string) string {
	lines := h.Values(name)
	if len(lines) == 0 {
		return ""
	}
	return lines[len(lines)-1]
}

// addressKey is the key under which an address is limited: an IPv4 address
// is its own key, and an IPv6 address shares one with its /64 network,
// because one visitor is usually given that whole network.
func addressKey(address string) (string, bool) {
	addr, err := netip.ParseAddr(strings.TrimSpace(address))
	if err != nil {
		return "", false
	}
	addr = addr.Unmap().WithZone("")
	if addr.Is4() {
		return addr.String(), true
	}
	network, _ := addr.Prefix(64)
	return network.String(), true
}

// networkKey is the wider network that a visitor's key lies in: the /48 of
// an IPv6 visitor, which a provider often gives to one customer and which
// holds 65,536 of the /64 networks that each count as a visitor. An IPv4
// visitor has none.
func networkKey(visitor string) (string, bool) {
	prefix, err := netip.ParsePrefix(visitor)
	if err != nil || !prefix.Addr().Is6() {
		return "", false
	}
	network, _ := prefix.Addr().Prefix(48)
	return network.String(), true
}
