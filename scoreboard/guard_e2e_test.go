package scoreboard

import (
	"net/http"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/chromedp/chromedp"
)

// PocketBase's dashboard signs a superuser in to the whole database, so a
// server that anyone can reach does not serve it. A browser that asks for
// the dashboard gets the scoreboard's own "not found" page, the sign-in
// behind the dashboard is not found, and the server made no first
// superuser when it started.
func TestE2E_NoDashboard(t *testing.T) {
	h := newHarness(t)
	visitor := h.device("visitor")

	for _, path := range []string{"/_/", "/_/index.html", "/_/images/favicon/favicon.png"} {
		visitor.run(t, "ask for "+path,
			chromedp.Navigate(h.base+path),
			textIs(`h1`, "Not found"),
			chromedp.WaitVisible(`a[href="/"]`, chromedp.ByQuery),
		)
	}

	var status int
	signIn := `fetch('/api/collections/` + core.CollectionNameSuperusers + `/auth-with-password', {
		method: 'POST',
		headers: {'Content-Type': 'application/json'},
		body: JSON.stringify({identity: 'admin@example.test', password: 'a-test-password-1234'}),
	}).then(r => r.status)`
	visitor.run(t, "sign in as a superuser", chromedp.Evaluate(signIn, &status, awaitPromise))
	if status != http.StatusNotFound {
		t.Errorf("a superuser's sign-in: HTTP %d, want 404", status)
	}

	n, err := h.pb.CountRecords(core.CollectionNameSuperusers)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("the server has %d superusers, want none: it must not make one when it starts", n)
	}
}
