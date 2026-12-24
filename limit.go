package main

import (
	"net"
	"net/http"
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
}

type bucket struct {
	tokens float64
	at     time.Time
}

// maxLimiterKeys is how many keys a limiter remembers before it forgets
// the ones that are back to a full burst.
const maxLimiterKeys = 10000

func newLimiter(burst int, refill time.Duration) *limiter {
	return &limiter{burst: float64(burst), refill: refill, now: time.Now, buckets: map[string]bucket{}}
}

func (l *limiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if len(l.buckets) >= maxLimiterKeys {
		for k, b := range l.buckets {
			if l.tokensAt(b, now) >= l.burst {
				delete(l.buckets, k)
			}
		}
	}
	tokens := l.burst
	if b, ok := l.buckets[key]; ok {
		tokens = l.tokensAt(b, now)
	}
	if tokens < 1 {
		return false
	}
	l.buckets[key] = bucket{tokens: tokens - 1, at: now}
	return true
}

func (l *limiter) tokensAt(b bucket, now time.Time) float64 {
	return min(l.burst, b.tokens+float64(now.Sub(b.at))/float64(l.refill))
}

// clientIP is the address a request came from. In order: the header the
// host's proxy is known to set, if one is configured; behind a trusted
// reverse proxy, the last address in X-Forwarded-For, the one that proxy
// added; otherwise the address of the connection.
func clientIP(r *http.Request, cfg Config) string {
	if cfg.ClientIPHeader != "" {
		if ip := strings.TrimSpace(r.Header.Get(cfg.ClientIPHeader)); ip != "" {
			return ip
		}
	}
	if cfg.TrustForwardedHeaders {
		forwarded := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
		if last := strings.TrimSpace(forwarded[len(forwarded)-1]); last != "" {
			return last
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
