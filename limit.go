package main

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// limiter allows each key a burst of events, and after that one event per
// refill interval.
type limiter struct {
	burst  float64
	refill time.Duration
	now    func() time.Time

	mu      sync.Mutex
	buckets map[string]bucket
	sweptAt time.Time
}

type bucket struct {
	tokens float64
	at     time.Time
}

// maxLimiterKeys is how many keys a limiter remembers. When it holds that
// many, it forgets the ones that are back to a full burst, and refuses new
// keys while none are: forgetting others would let a client with many
// addresses start over.
const maxLimiterKeys = 10000

func newLimiter(burst int, refill time.Duration) *limiter {
	return &limiter{burst: float64(burst), refill: refill, now: time.Now, buckets: map[string]bucket{}}
}

func (l *limiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	tokens := l.burst
	b, known := l.buckets[key]
	if known {
		tokens = l.tokensAt(b, now)
	}
	if tokens < 1 {
		return false
	}
	if !known && len(l.buckets) >= maxLimiterKeys && !l.makeRoom(now) {
		return false
	}
	l.buckets[key] = bucket{tokens: tokens - 1, at: now}
	return true
}

// refund gives back an event that allow took, when what it was taken for
// did not happen after all. A key that is back to a full burst is
// forgotten.
func (l *limiter) refund(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, known := l.buckets[key]
	if !known {
		return
	}
	now := l.now()
	tokens := l.tokensAt(b, now) + 1
	if tokens >= l.burst {
		delete(l.buckets, key)
		return
	}
	l.buckets[key] = bucket{tokens: tokens, at: now}
}

// makeRoom forgets the keys that are back to a full burst, at most once a
// second, and reports whether there is room for a new key.
func (l *limiter) makeRoom(now time.Time) bool {
	if now.Sub(l.sweptAt) >= time.Second {
		l.sweptAt = now
		for k, b := range l.buckets {
			if l.tokensAt(b, now) >= l.burst {
				delete(l.buckets, k)
			}
		}
	}
	return len(l.buckets) < maxLimiterKeys
}

func (l *limiter) tokensAt(b bucket, now time.Time) float64 {
	return min(l.burst, b.tokens+float64(now.Sub(b.at))/float64(l.refill))
}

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
