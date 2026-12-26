package scoreboard

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	e2etest "github.com/livetemplate/lvt/testing"
)

// TestLeaderboard_E2E covers a leaderboard from creation to the last removal.
// One operator and several viewers open the same board. Every change the
// operator makes reaches every viewer without a reload, over the WebSocket
// and as a plain form post, with places and order kept right; a viewer
// without JavaScript catches up by reloading; no viewer gets a control or
// the control key; and a viewer that sends the operator's own messages
// changes nothing.
func TestLeaderboard_E2E(t *testing.T) {
	h := newHarness(t)
	base := h.base
	operator := h.device("operator")
	viewer1 := h.device("viewer1")
	viewer2 := h.device("viewer2")
	noJS := h.device("operator without JavaScript")
	noJSViewer := h.device("viewer without JavaScript")
	viewers := []*page{viewer1, viewer2}

	controlPath, publicPath, key := h.createBoard(t, operator, KindLeaderboard, "Friday league")
	boardID := strings.TrimPrefix(publicPath, "/b/")
	// row is the selector of the named entry's row, which is keyed by the
	// entry's record id.
	row := func(name string) string {
		return fmt.Sprintf(`li[data-key=%q]`, entryID(t, h.app.store, boardID, name))
	}
	var emptyShown, undoShown bool
	operator.run(t, "look for the empty notice and for undo",
		chromedp.Evaluate(`!!document.querySelector('#empty')`, &emptyShown),
		chromedp.Evaluate(`!!document.querySelector('#undo')`, &undoShown))
	if undoShown {
		t.Error("a new board offers to undo")
	}
	if !emptyShown {
		t.Error("a new board does not say that it is empty")
	}

	// The operator's own browser also opens the public link, as operators do
	// to check what the audience sees. It shares the operator's cookies.
	sameProfile := h.track(operator.secondTab(t, "operator's second tab"))
	viewers = append(viewers, sameProfile)
	for _, v := range viewers {
		v.open(t, base+publicPath)
	}
	noJSViewer.openWithoutJS(t, base+publicPath, `#title`)

	// Entries on the same score share a place.
	operator.run(t, "add two entries",
		chromedp.SetValue(`#name`, "Reds", chromedp.ByQuery),
		click(`#add button[name="add"]`),
		rowIs(0, 1, "Reds", 0),
		e2etest.WaitForWebSocketReady(wait),
		chromedp.SetValue(`#name`, "Blues", chromedp.ByQuery),
		click(`#add button[name="add"]`),
		rowIs(1, 1, "Blues", 0),
	)
	for _, v := range viewers {
		v.run(t, "see both entries", rowIs(0, 1, "Reds", 0), rowIs(1, 1, "Blues", 0))
	}

	operator.run(t, "give Blues two points",
		e2etest.WaitForWebSocketReady(wait),
		click(row("Blues")+` button[name="inc"]`),
		rowIs(0, 1, "Blues", 1),
		e2etest.WaitForWebSocketReady(wait),
		click(row("Blues")+` button[name="inc"]`),
		rowIs(0, 1, "Blues", 2),
	)
	for _, v := range viewers {
		v.run(t, "see Blues lead", rowIs(0, 1, "Blues", 2), rowIs(1, 2, "Reds", 0))
	}
	last := viewer1.lastChange(t)
	t.Logf("the last score change reached viewer1 as a %d-byte frame: %s", len(last), last)

	// A viewer replays the operator's own WebSocket message.
	var incFrame string
	for _, m := range operator.ws.GetSent() {
		if strings.Contains(m.Data, `"inc"`) {
			incFrame = m.Data
		}
	}
	if incFrame == "" {
		t.Fatal("found no inc frame sent by the operator")
	}
	viewer1.run(t, "replay the operator's inc frame",
		chromedp.Evaluate(fmt.Sprintf(`window.liveTemplateClient.send(JSON.parse(%q))`, incFrame), nil))
	// The viewers' page has no such action. The server answers the frame
	// and changes nothing, which the scores below show.
	if _, err := viewer1.ws.WaitForMessage(`"action":"inc"`, wait); err != nil {
		t.Errorf("viewer1 got no answer to the replayed frame: %v", err)
	}

	// A viewer posts the action as a form, then the operator posts the same
	// form. Only the operator's post may count: Reds goes from 0 to 1.
	var viewerStatus, operatorStatus int
	incReds := postAction("lvt-action=inc&id=" + entryID(t, h.app.store, boardID, "Reds"))
	viewer2.run(t, "post inc as a viewer",
		chromedp.Evaluate(incReds, &viewerStatus, awaitPromise))
	operator.run(t, "post inc as the operator",
		chromedp.Evaluate(incReds, &operatorStatus, awaitPromise))
	t.Logf("form post of inc: viewer got HTTP %d, operator got HTTP %d", viewerStatus, operatorStatus)
	for _, v := range viewers {
		v.run(t, "see only the operator's post counted", rowIs(0, 1, "Blues", 2), rowIs(1, 2, "Reds", 1))
	}

	// An operator whose browser runs no JavaScript adds an entry with a
	// plain form post, and the viewers still get it live.
	noJS.openWithoutJS(t, base+controlPath, `#name`)
	noJS.run(t, "add an entry without JavaScript",
		chromedp.SendKeys(`#name`, "Greens", chromedp.ByQuery),
		chromedp.Click(`#add button[name="add"]`, chromedp.ByQuery),
	)
	for _, v := range viewers {
		v.run(t, "see the entry added without JavaScript", rowIs(2, 3, "Greens", 0))
	}
	noJS.eventually(t, "showing its own new entry", func(html string) bool {
		return strings.Contains(html, "Greens")
	})

	// A name of spaces passes the browser's own check and is refused by the
	// server, which says why beside the field and adds nothing.
	operator.run(t, "submit a blank name",
		rowIs(2, 3, "Greens", 0),
		e2etest.WaitForWebSocketReady(wait),
		chromedp.SetValue(`#name`, "   ", chromedp.ByQuery),
		click(`#add button[name="add"]`),
		e2etest.WaitFor(`document.querySelector('#add small')?.textContent.includes('1 to 40 characters')`, wait),
		e2etest.WaitFor(`document.querySelector('#name').getAttribute('aria-invalid') === 'true'`, wait),
	)

	// The operator declines the confirmation, so Greens stays. Then Reds
	// scores and ties Blues: both are first, Reds above Blues because it was
	// added first, and Greens is third, not second.
	operator.run(t, "decline a removal, then tie the leaders",
		answerConfirm(false),
		click(row("Greens")+` button[name="remove"]`),
		e2etest.WaitForWebSocketReady(wait),
		click(row("Reds")+` button[name="inc"]`),
		rowIs(0, 1, "Reds", 2),
		e2etest.WaitFor(`!document.querySelector('#add small')`, wait),
	)
	for _, v := range append(viewers, operator) {
		v.run(t, "see the tie", rowIs(0, 1, "Reds", 2), rowIs(1, 1, "Blues", 2), rowIs(2, 3, "Greens", 0), rowCountIs(3))
	}

	// On a narrow phone the names stay readable and nothing runs off the
	// side. The page is narrowed through its own width limit: resizing the
	// window is unreliable for Chrome in Docker.
	var narrow struct {
		NameWidth float64
		Overflows bool
	}
	operator.run(t, "measure the rows on a narrow phone", chromedp.Evaluate(`(() => {
		const main = document.querySelector('main');
		main.style.maxWidth = '20rem';
		const widths = [...document.querySelectorAll('#entries .name')].map(n => n.getBoundingClientRect().width);
		const edge = main.getBoundingClientRect().right;
		const overflows = [...document.querySelectorAll('#entries li *')].some(e => e.getBoundingClientRect().right > edge + 1);
		main.style.maxWidth = '';
		return {NameWidth: Math.min(...widths), Overflows: overflows};
	})()`, &narrow))
	if narrow.NameWidth < 100 || narrow.Overflows {
		t.Errorf("on a narrow phone the narrowest name is %.0f px wide (want at least 100) and rows overflow: %v", narrow.NameWidth, narrow.Overflows)
	}

	operator.screenshot(t, "control.png", 390, 844)
	viewer1.screenshot(t, "display.png", 1280, 720)

	operator.run(t, "remove Greens",
		answerConfirm(true),
		e2etest.WaitForWebSocketReady(wait),
		click(row("Greens")+` button[name="remove"]`),
		rowCountIs(2),
	)
	for _, v := range viewers {
		v.run(t, "see Greens removed", rowCountIs(2), rowIs(0, 1, "Reds", 2), rowIs(1, 1, "Blues", 2))
	}

	// Undo takes the last two changes back, newest first: Greens returns,
	// then Reds loses the point that tied the leaders.
	operator.run(t, "undo the removal",
		e2etest.WaitForWebSocketReady(wait),
		click(`#undo button`),
		rowCountIs(3),
	)
	for _, v := range viewers {
		v.run(t, "see Greens again", rowIs(0, 1, "Reds", 2), rowIs(1, 1, "Blues", 2), rowIs(2, 3, "Greens", 0))
	}
	operator.run(t, "undo the point",
		e2etest.WaitForWebSocketReady(wait),
		click(`#undo button`),
		rowIs(0, 1, "Blues", 2),
	)
	for _, v := range viewers {
		v.run(t, "see the point taken back", rowIs(0, 1, "Blues", 2), rowIs(1, 2, "Reds", 1), rowIs(2, 3, "Greens", 0))
	}
	operator.run(t, "remove Greens again",
		e2etest.WaitForWebSocketReady(wait),
		click(row("Greens")+` button[name="remove"]`),
		rowCountIs(2),
	)
	for _, v := range viewers {
		v.run(t, "see Greens removed again", rowCountIs(2))
	}

	// The viewer without JavaScript has had no live update. Its page reloads
	// itself and comes to the same board.
	noJSViewer.eventually(t, "the current board by reloading", func(html string) bool {
		return strings.Contains(html, "Reds") && strings.Contains(html, "Blues") && !strings.Contains(html, "Greens")
	})

	// A path that names no board, or a wrong key, is not found.
	var noBoardStatus, wrongKeyStatus int
	viewer2.run(t, "ask for pages that do not exist",
		chromedp.Evaluate(`fetch('/b/nosuchboard').then(r => r.status)`, &noBoardStatus, awaitPromise),
		chromedp.Evaluate(`fetch(location.pathname.replace('/b/', '/c/') + '/wrongkey').then(r => r.status)`, &wrongKeyStatus, awaitPromise))
	if noBoardStatus != http.StatusNotFound || wrongKeyStatus != http.StatusNotFound {
		t.Errorf("unknown board got HTTP %d and a wrong key got HTTP %d, want 404 for both", noBoardStatus, wrongKeyStatus)
	}

	// PocketBase's dashboard is not served, and neither is its API, which
	// would list every board.
	var dashboardStatus, apiStatus int
	viewer2.run(t, "ask for the dashboard and for PocketBase's API",
		chromedp.Evaluate(`fetch('/_/').then(r => r.status)`, &dashboardStatus, awaitPromise),
		chromedp.Evaluate(`fetch('/api/collections/boards/records').then(r => r.status)`, &apiStatus, awaitPromise))
	if dashboardStatus != http.StatusNotFound || apiStatus != http.StatusNotFound {
		t.Errorf("the dashboard got HTTP %d and the list of boards got HTTP %d, want 404 for both", dashboardStatus, apiStatus)
	}

	// The operator's page kept its controls, and no viewer got any control
	// or the key, in its page or in its frames.
	var operatorButtons int
	operator.run(t, "count controls",
		chromedp.Evaluate(`document.querySelectorAll('button[name="inc"]').length`, &operatorButtons))
	if operatorButtons != 2 {
		t.Errorf("operator has %d inc buttons, want 2", operatorButtons)
	}
	operator.assertOnlyClientFromCDN(t)
	viewer1.assertOnlyClientFromCDN(t)
	h.assertNoControl(t, key, append(viewers, noJSViewer)...)
}
