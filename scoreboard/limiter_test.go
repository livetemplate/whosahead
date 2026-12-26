package scoreboard

import (
	"strconv"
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
