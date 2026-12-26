package scoreboard

import (
	"testing"
	"time"
)

func TestClock_CountsDownAndEnds(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) time.Time { return t0.Add(d) }
	c := Clock{Length: 90 * time.Second}

	if c.Running(t0) || c.Ended(t0) || c.Text(t0) != "01:30" {
		t.Fatalf("a new clock: running %v, ended %v, text %q", c.Running(t0), c.Ended(t0), c.Text(t0))
	}

	c = c.Started(t0)
	for _, tc := range []struct {
		after time.Duration
		text  string
	}{
		{0, "01:30"},
		{time.Millisecond, "01:30"},
		{time.Second, "01:29"},
		{29500 * time.Millisecond, "01:01"},
		{89 * time.Second, "00:01"},
		{89999 * time.Millisecond, "00:01"},
		{90 * time.Second, "00:00"},
		{5 * time.Minute, "00:00"},
	} {
		if got := c.Text(at(tc.after)); got != tc.text {
			t.Errorf("after %v the clock reads %q, want %q", tc.after, got, tc.text)
		}
	}
	if left, ok := c.UntilEnd(at(30 * time.Second)); !ok || left != time.Minute {
		t.Errorf("30 s in: %v left, %v; want 1m0s, true", left, ok)
	}
	if !c.Running(at(89*time.Second)) || c.Ended(at(89*time.Second)) {
		t.Error("the clock is not running one second before its end")
	}
	if c.Running(at(90*time.Second)) || !c.Ended(at(90*time.Second)) {
		t.Error("the clock has not ended at its length")
	}
	if _, ok := c.UntilEnd(at(90 * time.Second)); ok {
		t.Error("an ended clock still has time until its end")
	}

	ended := c.Started(at(2 * time.Minute))
	if ended.Running(at(2*time.Minute)) || ended.Text(at(3*time.Minute)) != "00:00" {
		t.Error("starting an ended clock made it run")
	}
	if again := ended.Reset().Started(at(2 * time.Minute)); again.Text(at(2*time.Minute+10*time.Second)) != "01:20" {
		t.Errorf("after a reset and a start the clock reads %q, want 01:20", again.Text(at(2*time.Minute+10*time.Second)))
	}
}

func TestClock_StopsAndResumes(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	c := Clock{Length: 10 * time.Minute}.Started(t0)
	c = c.Stopped(t0.Add(4 * time.Minute))

	later := t0.Add(time.Hour)
	if c.Running(later) || c.Text(later) != "06:00" {
		t.Fatalf("a stopped clock: running %v, text %q; want false, 06:00", c.Running(later), c.Text(later))
	}
	c = c.Started(later)
	if again := c.Started(later.Add(time.Minute)); again != c {
		t.Error("starting a running clock changed it")
	}
	if got := c.Text(later.Add(90 * time.Second)); got != "04:30" {
		t.Errorf("resumed clock reads %q, want 04:30", got)
	}
}

func TestClock_CountsUpPastItsLength(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	c := Clock{Length: 45 * time.Minute, CountUp: true}.Started(t0)
	for _, tc := range []struct {
		after time.Duration
		text  string
	}{
		{0, "00:00"},
		{999 * time.Millisecond, "00:00"},
		{time.Second, "00:01"},
		{45 * time.Minute, "45:00"},
		{47*time.Minute + 12*time.Second, "47:12"},
		{125 * time.Minute, "125:00"},
	} {
		if got := c.Text(t0.Add(tc.after)); got != tc.text {
			t.Errorf("after %v the clock reads %q, want %q", tc.after, got, tc.text)
		}
	}
	if c.Ended(t0.Add(time.Hour)) || !c.Running(t0.Add(time.Hour)) {
		t.Error("a clock that counts up ended")
	}
	if _, ok := c.UntilEnd(t0.Add(time.Minute)); ok {
		t.Error("a clock that counts up has an end")
	}
}

func TestClockView_IsStableWhileTheClockRuns(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	stopped := clockView(Clock{Length: 7*time.Minute + 30*time.Second}, t0)
	if stopped.StartMS != 0 || stopped.NowMS != 0 || stopped.Minutes != 7 || stopped.Seconds != 30 || stopped.Text != "07:30" {
		t.Errorf("stopped clock view: %+v", stopped)
	}

	c := Clock{Length: 10 * time.Minute, Elapsed: 4 * time.Minute}.Started(t0)
	first, second := clockView(c, t0.Add(time.Second)), clockView(c, t0.Add(time.Minute))
	wantStart := t0.Add(-4 * time.Minute).UnixMilli()
	if first.StartMS != wantStart || second.StartMS != wantStart {
		t.Errorf("start is %d then %d, want %d both times", first.StartMS, second.StartMS, wantStart)
	}
	if !first.Running || first.NowMS != t0.Add(time.Second).UnixMilli() || second.Text != "05:00" {
		t.Errorf("running clock views: %+v then %+v", first, second)
	}
	if ended := clockView(c, t0.Add(time.Hour)); ended.Running || !ended.Ended || ended.StartMS != 0 || ended.Text != "00:00" {
		t.Errorf("ended clock view: %+v", ended)
	}
}
