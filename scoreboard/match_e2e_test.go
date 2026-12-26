package scoreboard

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	e2etest "github.com/livetemplate/lvt/testing"
)

func clockText(text *string) chromedp.Action {
	return chromedp.Evaluate(`document.querySelector('#clock').textContent`, text)
}

// setClock fills in the clock settings form and submits it.
func setClock(minutes, seconds int, direction string) []chromedp.Action {
	return []chromedp.Action{
		e2etest.WaitForWebSocketReady(wait),
		chromedp.SetValue(`#minutes`, fmt.Sprint(minutes), chromedp.ByQuery),
		chromedp.SetValue(`#seconds`, fmt.Sprint(seconds), chromedp.ByQuery),
		chromedp.SetValue(`#direction`, direction, chromedp.ByQuery),
		click(`button[name="set-clock"]`),
	}
}

func press(button string) []chromedp.Action {
	return []chromedp.Action{
		e2etest.WaitForWebSocketReady(wait),
		e2etest.WaitFor(fmt.Sprintf(`!!document.querySelector('button[name=%q]')`, button), wait),
		click(fmt.Sprintf(`button[name=%q]`, button)),
	}
}

func pressIn(scope, button string) []chromedp.Action {
	return []chromedp.Action{
		e2etest.WaitForWebSocketReady(wait),
		click(fmt.Sprintf(`%s button[name=%q]`, scope, button)),
	}
}

// TestMatch_E2E covers a two-team board: names, scores, the period and the
// game clock. The clock is the part that differs from every other change:
// the server says once that it started, and each page then counts by itself.
// The test checks that a running clock moves with no frames arriving, that
// it is right on a device whose own clock is an hour wrong, that every page
// hears once when it ends, and that a stopped clock reads the same
// everywhere.
func TestMatch_E2E(t *testing.T) {
	h := newHarness(t)
	operator := h.device("operator")
	viewer1 := h.device("viewer1")
	viewer2 := h.device("viewer with a wrong device clock")
	noJS := h.device("operator without JavaScript")
	noJSViewer := h.device("viewer without JavaScript")
	viewers := []*page{viewer1, viewer2}
	live := []*page{operator, viewer1, viewer2}

	controlPath, publicPath, key := h.createBoard(t, operator, KindMatch, "Cup final")
	for _, v := range viewers {
		v.open(t, h.base+publicPath)
	}
	viewer2.run(t, "put the device clock an hour ahead",
		chromedp.Evaluate(`(() => { const real = Date.now; Date.now = () => real() + 3600000; })()`, nil))
	noJSViewer.openWithoutJS(t, h.base+publicPath, `#clock`)

	for _, p := range live {
		p.run(t, "see a new match",
			textIs(`#clock`, "10:00"), textIs(`#period`, "1"),
			textIs(`#home .name`, "Home"), textIs(`#home .score`, "0"),
			textIs(`#away .name`, "Away"), textIs(`#away .score`, "0"))
	}

	// Names. A blank name is refused beside its field and changes nothing.
	operator.run(t, "name the teams",
		chromedp.SetValue(`#home-name`, "Lions", chromedp.ByQuery),
		chromedp.SetValue(`#away-name`, "Tigers", chromedp.ByQuery),
		click(`button[name="rename"]`),
		textIs(`#away .name`, "Tigers"),
		e2etest.WaitForWebSocketReady(wait),
		chromedp.SetValue(`#home-name`, "Bears", chromedp.ByQuery),
		chromedp.SetValue(`#away-name`, "   ", chromedp.ByQuery),
		click(`button[name="rename"]`),
		e2etest.WaitFor(`document.querySelector('#names small')?.textContent.includes('1 to 40 characters')`, wait),
	)
	for _, p := range live {
		p.run(t, "see the team names", textIs(`#home .name`, "Lions"), textIs(`#away .name`, "Tigers"))
	}

	// Scores. A score does not go below zero.
	operator.run(t, "score", pressIn(`#home`, "inc")...)
	operator.run(t, "score", append(pressIn(`#home`, "inc"), textIs(`#home .score`, "2"))...)
	operator.run(t, "score", append(pressIn(`#away`, "inc"), textIs(`#away .score`, "1"))...)
	operator.run(t, "take a point back", append(pressIn(`#away`, "dec"), textIs(`#away .score`, "0"))...)
	operator.run(t, "take a point too many back", pressIn(`#away`, "dec")...)
	operator.run(t, "next period", append(press("period-up"), textIs(`#period`, "2"))...)
	operator.run(t, "next period", append(press("period-up"), textIs(`#period`, "3"))...)
	operator.run(t, "previous period", append(press("period-down"), textIs(`#period`, "2"))...)
	for _, p := range live {
		p.run(t, "see the score and the period",
			textIs(`#home .score`, "2"), textIs(`#away .score`, "0"), textIs(`#period`, "2"))
	}

	// Undo takes back the last change, here the step back to period 2.
	operator.run(t, "undo", append(press("undo"), textIs(`#period`, "3"))...)
	for _, v := range viewers {
		v.run(t, "see the undone period", textIs(`#period`, "3"))
	}
	operator.run(t, "previous period", append(press("period-down"), textIs(`#period`, "2"))...)

	// A clock setting that cannot be is refused beside the form.
	operator.run(t, "set a clock of no length", append(setClock(0, 0, "down"),
		e2etest.WaitFor(`document.querySelector('#clock-settings small')?.textContent.includes('at least one second')`, wait))...)

	// The clock counts down. After the frame that says it started, the pages
	// count by themselves: the clock moves and no frame arrives. The page
	// whose device clock is an hour ahead shows the same time.
	operator.run(t, "set a five-second clock", append(setClock(0, 5, "down"), textIs(`#clock`, "00:05"))...)
	for _, v := range viewers {
		v.run(t, "see the five-second clock", textIs(`#clock`, "00:05"))
	}
	before := len(viewer1.ws.GetReceived())
	operator.run(t, "start the clock", press("start-clock")...)
	for _, p := range live {
		p.run(t, "see the clock count down", textIs(`#clock`, "00:03"))
	}
	if got := len(viewer1.ws.GetReceived()) - before; got != 1 {
		t.Errorf("viewer1 received %d frames while the clock ran from 5 to 3, want 1: the start", got)
	}

	// At zero the server tells every page once. The clock shows that it
	// ended, and the operator can only reset it.
	for _, p := range live {
		p.run(t, "see the clock end",
			e2etest.WaitFor(`document.querySelector('#clock').classList.contains('ended')`, wait),
			textIs(`#clock`, "00:00"))
	}
	if got := len(viewer1.ws.GetReceived()) - before; got != 2 {
		t.Errorf("viewer1 received %d frames from the start of the clock to its end, want 2", got)
	}
	var startOrStop int
	operator.run(t, "look for start and stop buttons",
		chromedp.Evaluate(`document.querySelectorAll('button[name="start-clock"], button[name="stop-clock"]').length`, &startOrStop))
	if startOrStop != 0 {
		t.Errorf("an ended clock offers %d start or stop buttons, want 0", startOrStop)
	}

	// A stopped clock reads the same on every page, and stays.
	operator.run(t, "reset the clock", append(press("reset-clock"), textIs(`#clock`, "00:05"))...)
	operator.run(t, "start the clock", append(press("start-clock"), textIs(`#clock`, "00:04"))...)
	var stoppedAt string
	operator.run(t, "stop the clock", append(press("stop-clock"),
		e2etest.WaitFor(`document.querySelector('#clock').dataset.start === '0'`, wait), clockText(&stoppedAt))...)
	if stoppedAt != "00:04" && stoppedAt != "00:03" {
		t.Errorf("the clock stopped at %q, want 00:04 or 00:03", stoppedAt)
	}
	time.Sleep(1200 * time.Millisecond)
	for _, p := range live {
		p.run(t, "see the stopped clock",
			e2etest.WaitFor(`document.querySelector('#clock').dataset.start === '0'`, wait), textIs(`#clock`, stoppedAt))
	}

	// The clock counts up, past any length.
	operator.run(t, "set a clock that counts up", append(setClock(0, 1, "up"), textIs(`#clock`, "00:00"))...)
	operator.run(t, "start the clock", press("start-clock")...)
	for _, p := range live {
		p.run(t, "see the clock count up", textIs(`#clock`, "00:02"))
	}
	var scrolls bool
	viewer1.run(t, "measure the display",
		chromedp.Evaluate(`document.documentElement.scrollHeight > window.innerHeight || document.documentElement.scrollWidth > window.innerWidth`, &scrolls))
	if scrolls {
		t.Error("the display page is larger than its screen")
	}
	operator.screenshot(t, "match-control.png", 390, 844)
	viewer1.screenshot(t, "match-display.png", 1280, 720)
	operator.run(t, "stop the clock", press("stop-clock")...)

	// A viewer posts an action as a form and changes nothing; the operator's
	// identical post counts.
	var viewerStatus, operatorStatus int
	viewer1.run(t, "post inc as a viewer",
		chromedp.Evaluate(postAction("lvt-action=inc&team=home"), &viewerStatus, awaitPromise))
	operator.run(t, "post inc as the operator",
		chromedp.Evaluate(postAction("lvt-action=inc&team=home"), &operatorStatus, awaitPromise))
	t.Logf("form post of inc: viewer got HTTP %d, operator got HTTP %d", viewerStatus, operatorStatus)
	for _, p := range live {
		p.run(t, "see only the operator's post counted", textIs(`#home .score`, "3"))
	}

	// An operator without JavaScript moves the period with a plain form post.
	noJS.openWithoutJS(t, h.base+controlPath, `button[name="period-up"]`)
	noJS.run(t, "next period without JavaScript", chromedp.Click(`button[name="period-up"]`, chromedp.ByQuery))
	for _, p := range live {
		p.run(t, "see the period set without JavaScript", textIs(`#period`, "3"))
	}

	// A declined new game changes nothing. An accepted one clears the scores,
	// the period and the clock, and keeps the names and the clock's setting.
	operator.run(t, "decline a new game", append([]chromedp.Action{answerConfirm(false)}, press("new-game")...)...)
	operator.run(t, "score", append(pressIn(`#away`, "inc"), textIs(`#away .score`, "1"))...)
	for _, p := range live {
		p.run(t, "see the game go on", textIs(`#home .score`, "3"), textIs(`#away .score`, "1"), textIs(`#period`, "3"))
	}
	operator.run(t, "start a new game", append([]chromedp.Action{answerConfirm(true)}, press("new-game")...)...)
	for _, p := range live {
		p.run(t, "see a new game",
			textIs(`#home .score`, "0"), textIs(`#away .score`, "0"), textIs(`#period`, "1"), textIs(`#clock`, "00:00"),
			textIs(`#home .name`, "Lions"), textIs(`#away .name`, "Tigers"))
	}

	// The server restarts while a clock runs. The board, its control link
	// and the running clock are still there, and the clock still ends on
	// every page, though the timer that would have said so died with the
	// old process.
	operator.run(t, "set an eight-second clock", append(setClock(0, 8, "down"), textIs(`#clock`, "00:08"))...)
	operator.run(t, "start the clock", append(press("start-clock"), textIs(`#clock`, "00:07"))...)
	h.restart(t)
	operator.open(t, h.base+controlPath)
	for _, v := range viewers {
		v.open(t, h.base+publicPath)
	}
	// A page that reloaded itself while the server was down shows the
	// browser's error page, which reloads no more.
	noJSViewer.openWithoutJS(t, h.base+publicPath, `#title`)
	for _, p := range live {
		p.run(t, "see the board after the restart",
			textIs(`#home .name`, "Lions"), textIs(`#away .name`, "Tigers"),
			e2etest.WaitFor(`document.querySelector('#clock').dataset.start !== '0'`, wait))
	}
	for _, p := range live {
		p.run(t, "see the clock end after the restart",
			e2etest.WaitFor(`document.querySelector('#clock').classList.contains('ended')`, wait),
			textIs(`#clock`, "00:00"))
	}
	operator.run(t, "reset the clock after the restart", append(press("reset-clock"), textIs(`#clock`, "00:08"))...)
	for _, v := range viewers {
		v.run(t, "see the clock reset after the restart", textIs(`#clock`, "00:08"))
	}

	// The viewer without JavaScript comes to the same board by reloading.
	noJSViewer.eventually(t, "the current board by reloading", func(html string) bool {
		return strings.Contains(html, "Lions") && strings.Contains(html, `id="period">1<`) && strings.Contains(html, ">00:08<")
	})

	operator.assertOnlyClientFromCDN(t)
	viewer1.assertOnlyClientFromCDN(t)
	h.assertNoControl(t, key, append(viewers, noJSViewer)...)
}
