package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	e2etest "github.com/livetemplate/lvt/testing"
)

// recorder saves what a phone and a big screen show, as pairs of frames.
type recorder struct {
	dir           string
	phone, screen *page
	frames        int
}

const frameTime = 200 * time.Millisecond

// shoot saves n frames of both pages, one every frameTime.
func (r *recorder) shoot(t *testing.T, n int) {
	t.Helper()
	for range n {
		started := time.Now()
		for name, p := range map[string]*page{"phone": r.phone, "screen": r.screen} {
			var png []byte
			p.run(t, "capture a frame", chromedp.CaptureScreenshot(&png))
			file := filepath.Join(r.dir, fmt.Sprintf("%03d-%s.png", r.frames, name))
			if err := os.WriteFile(file, png, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		r.frames++
		time.Sleep(time.Until(started.Add(frameTime)))
	}
}

// tap marks a button on the phone, as a screen recording shows a touch,
// and presses it a quarter of a second later, so that one frame shows the
// touch before its effect.
func (r *recorder) tap(t *testing.T, selector string) {
	t.Helper()
	r.phone.run(t, "tap "+selector, e2etest.WaitForWebSocketReady(wait), chromedp.Evaluate(fmt.Sprintf(`(() => {
		const button = document.querySelector(%q);
		const box = button.getBoundingClientRect();
		const mark = document.createElement('div');
		mark.style.cssText = 'position:fixed;width:52px;height:52px;border-radius:50%%;pointer-events:none;z-index:99999;' +
			'background:rgba(255,196,0,.45);border:2px solid rgba(255,170,0,.95);' +
			'left:' + (box.left + box.width / 2 - 26) + 'px;top:' + (box.top + box.height / 2 - 26) + 'px';
		document.documentElement.appendChild(mark);
		setTimeout(() => button.click(), 250);
		setTimeout(() => mark.remove(), 700);
	})()`, selector), nil))
}

// TestRecordDemo records the frames of the README's picture: an operator
// on a phone and a display on a big screen, first a leaderboard and then a
// two-team game. It runs when SCOREBOARD_DEMO_FRAMES names a directory;
// scripts/record-demo.sh runs it and joins the frames into docs/demo.gif.
func TestRecordDemo(t *testing.T) {
	dir := os.Getenv("SCOREBOARD_DEMO_FRAMES")
	if dir == "" {
		t.Skip("SCOREBOARD_DEMO_FRAMES is not set")
	}
	h := newHarness(t)
	rec := &recorder{dir: dir, phone: h.device("phone"), screen: h.device("screen")}
	rec.phone.run(t, "size the phone", chromedp.EmulateViewport(340, 770))
	rec.screen.run(t, "size the screen", chromedp.EmulateViewport(1280, 720))
	scrollTo := func(selector string) chromedp.Action {
		return chromedp.Evaluate(fmt.Sprintf(`document.querySelector(%q).scrollIntoView()`, selector), nil)
	}

	_, publicPath, _ := h.createBoard(t, rec.phone, KindLeaderboard, "Quiz night")
	rec.screen.open(t, h.base+publicPath)
	for i, entry := range []struct {
		name  string
		score int
	}{{"Blues", 5}, {"Reds", 4}, {"Greens", 3}} {
		rec.phone.run(t, "add "+entry.name,
			chromedp.SetValue(`#name`, entry.name, chromedp.ByQuery),
			click(`#add button[name="add"]`),
			rowCountIs(i+1),
		)
		for score := 1; score <= entry.score; score++ {
			rec.phone.run(t, "give "+entry.name+" a point",
				e2etest.WaitForWebSocketReady(wait),
				click(fmt.Sprintf(`li[data-key="%d"] button[name="inc"]`, i+1)),
				e2etest.WaitFor(fmt.Sprintf(`document.querySelector('li[data-key="%d"] .score').textContent === "%d"`, i+1, score), wait),
			)
		}
	}
	rec.screen.run(t, "show the standings", rowIs(0, 1, "Blues", 5), rowIs(1, 2, "Reds", 4), rowIs(2, 3, "Greens", 3))
	rec.phone.run(t, "scroll to the entries", scrollTo(`#add`))
	rec.shoot(t, 5)
	for range 3 {
		rec.tap(t, `li[data-key="3"] button[name="inc"]`)
		rec.shoot(t, 4)
	}
	rec.screen.run(t, "show the new leader", rowIs(0, 1, "Greens", 6), rowIs(1, 2, "Blues", 5), rowIs(2, 3, "Reds", 4))
	rec.shoot(t, 6)
	logLastFrame(t, "a point that changes the order", rec.screen)

	_, publicPath, _ = h.createBoard(t, rec.phone, KindMatch, "Friday final")
	rec.screen.open(t, h.base+publicPath)
	rec.phone.run(t, "name the teams",
		chromedp.SetValue(`#home-name`, "Lions", chromedp.ByQuery),
		chromedp.SetValue(`#away-name`, "Tigers", chromedp.ByQuery),
		click(`button[name="rename"]`),
		textIs(`#home .name`, "Lions"),
	)
	for _, goal := range []struct{ team, score string }{{"home", "1"}, {"away", "1"}, {"home", "2"}} {
		rec.phone.run(t, "score for "+goal.team, append(pressIn("#"+goal.team, "inc"), textIs("#"+goal.team+" .score", goal.score))...)
	}
	rec.phone.run(t, "start the clock", press("start-clock")...)
	rec.screen.run(t, "show the game", textIs(`#home .score`, "2"), textIs(`#away .score`, "1"))
	rec.phone.run(t, "scroll to the clock", scrollTo(`.timing`))
	rec.shoot(t, 7)
	rec.tap(t, `#away button[name="inc"]`)
	rec.shoot(t, 8)
	rec.screen.run(t, "show the equaliser", textIs(`#away .score`, "2"))
	logLastFrame(t, "a goal", rec.screen)
	rec.tap(t, `button[name="stop-clock"]`)
	rec.shoot(t, 7)
}

// logLastFrame prints the last WebSocket frame a page received, which the
// README quotes.
func logLastFrame(t *testing.T, what string, p *page) {
	t.Helper()
	frames := p.ws.GetReceived()
	if len(frames) == 0 {
		t.Fatalf("%s received no frame", p.name)
	}
	last := frames[len(frames)-1].Data
	t.Logf("%s reached the %s as %d bytes: %s", what, p.name, len(last), last)
}
