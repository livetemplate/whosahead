package scoreboard

import (
	"os"
	"testing"

	"github.com/chromedp/chromedp"
	e2etest "github.com/livetemplate/lvt/testing"
)

// TestSmoke_RunningServer checks a server that is already running, such as
// the Docker image or a deployed instance: a board can be created, a change
// reaches a viewer live, a clock runs on the viewer's page, the page loads
// only the livetemplate client from another host, and PocketBase's
// dashboard is not served. It runs when WHOSAHEAD_URL names the server:
//
//	WHOSAHEAD_URL=http://localhost:8080 go test -run TestSmoke ./scoreboard
//
// It leaves two boards behind on that server.
func TestSmoke_RunningServer(t *testing.T) {
	url := os.Getenv("WHOSAHEAD_URL")
	if url == "" {
		t.Skip("WHOSAHEAD_URL is not set")
	}
	device, inDocker := startChrome(t)
	h := &harness{base: browserURL(url, inDocker), serverLogs: e2etest.NewSafeBuffer()}
	operator, viewer := h.track(device("operator")), h.track(device("viewer"))
	t.Cleanup(func() {
		if t.Failed() {
			for _, p := range h.pages {
				p.dump(t)
			}
			t.Log("the server runs outside this test: read its own log")
		}
	})

	_, publicPath, key := h.createBoard(t, operator, KindLeaderboard, "Smoke test")
	viewer.open(t, h.base+publicPath)
	operator.run(t, "add an entry and give it a point",
		chromedp.SetValue(`#name`, "Reds", chromedp.ByQuery),
		click(`#add button[name="add"]`),
		rowIs(0, 1, "Reds", 0),
		e2etest.WaitForWebSocketReady(wait),
		clickInRow("Reds", "inc"),
		rowIs(0, 1, "Reds", 1),
	)
	viewer.run(t, "see the entry and its point", rowIs(0, 1, "Reds", 1))
	h.assertNoControl(t, key, viewer)
	viewer.assertOnlyClientFromCDN(t)

	_, publicPath, key = h.createBoard(t, operator, KindMatch, "Smoke test")
	viewer.open(t, h.base+publicPath)
	operator.run(t, "set a clock", append(setClock(0, 30, "down"), textIs(`#clock`, "00:30"))...)
	operator.run(t, "start the clock", press("start-clock")...)
	viewer.run(t, "see the clock run", textIs(`#clock`, "00:28"))
	operator.run(t, "stop the clock", press("stop-clock")...)
	h.assertNoControl(t, key, viewer)
	viewer.assertOnlyClientFromCDN(t)

	viewer.run(t, "ask for PocketBase's dashboard",
		chromedp.Navigate(h.base+"/_/"),
		textIs(`h1`, "Not found"),
	)
}
