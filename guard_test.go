package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/hook"
)

// A board is readable by anyone who has its link, so PocketBase and lvtpb
// would also list every board: through the REST API, the realtime API and
// a table page for each collection. The server answers none of them.
func TestGuard_ServesOnlyTheScoreboard(t *testing.T) {
	handler, a := newTestHandler(t, Config{})
	id, key := createBoard(t, a.store, "League", KindLeaderboard)
	addEntries(t, a.store, id, "Reds")

	get := func(path string, header ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		for i := 0; i+1 < len(header); i += 2 {
			r.Header.Set(header[i], header[i+1])
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}

	for _, path := range []string{
		"/", "/b/" + id, "/c/" + id + "/" + key, "/b/" + id + "/qr.svg",
		"/static/style.css", "/api/health",
	} {
		if w := get(path); w.Code != http.StatusOK {
			t.Errorf("%s: HTTP %d, want 200", strings.ReplaceAll(path, key, "KEY"), w.Code)
		}
	}

	for _, path := range []string{
		// lvtpb's table page of each collection, and its account pages.
		"/boards", "/entries", "/keys", "/boards/" + id, "/signup", "/signin", "/login", "/signout", "/account",
		// PocketBase's dashboard, and its REST and realtime APIs.
		"/_/", "/_/index.html", "/api/collections/" + core.CollectionNameSuperusers + "/auth-methods",
		"/api/collections/boards/records", "/api/collections/boards/records/" + id,
		"/api/collections/entries/records", "/api/collections/keys/records",
		"/api/collections", "/api/realtime", "/api/settings", "/api/logs", "/api/files/boards/" + id + "/x",
		// A board that does not exist, a wrong key, and anything else.
		"/b/nosuchboard", "/c/" + id + "/wrongkey", "/c/" + id, "/c/nosuchboard/" + key, "/anything",
	} {
		w := get(path)
		if w.Code != http.StatusNotFound {
			t.Errorf("%s: HTTP %d, want 404", strings.ReplaceAll(path, key, "KEY"), w.Code)
		}
		for _, secret := range []string{"League", "Reds", key} {
			if strings.Contains(w.Body.String(), secret) {
				t.Errorf("%s: the answer contains %q", strings.ReplaceAll(path, key, "KEY"), strings.ReplaceAll(secret, key, "KEY"))
			}
		}
	}

	if w := get("/b/nosuchboard", "Accept", "text/html"); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "Create a board") {
		t.Errorf("a browser asking for an unknown board: HTTP %d without the way back to the home page", w.Code)
	}
	if got := get("/c/" + id + "/" + key).Header().Get("Referrer-Policy"); got != "no-referrer" {
		t.Errorf("the scorekeeper's page has Referrer-Policy %q, want no-referrer", got)
	}
}

// PocketBase's dashboard signs a superuser in to the whole database. A
// server answers it only in development mode. Otherwise the dashboard, its
// sign-in and the API behind it are not found, also for a superuser's
// valid token, and the server makes no first superuser. The dashboard's
// own pages need a real server: TestE2E_NoDashboard asks for them.
func TestGuard_DashboardOnlyInDevelopment(t *testing.T) {
	for _, dev := range []bool{false, true} {
		handler, a := newTestHandlerOn(t, core.BaseAppConfig{DataDir: t.TempDir(), IsDev: dev}, Config{})
		id, _ := createBoard(t, a.store, "League", KindLeaderboard)
		superusers, err := a.store.app.FindCollectionByNameOrId(core.CollectionNameSuperusers)
		if err != nil {
			t.Fatal(err)
		}
		admin := core.NewRecord(superusers)
		admin.SetEmail("admin@example.test")
		admin.SetPassword("a-test-password-1234")
		if err := a.store.app.Save(admin); err != nil {
			t.Fatal(err)
		}
		token, err := admin.NewAuthToken()
		if err != nil {
			t.Fatal(err)
		}
		do := func(method, path, body string, header ...string) *httptest.ResponseRecorder {
			r := httptest.NewRequest(method, path, strings.NewReader(body))
			for i := 0; i+1 < len(header); i += 2 {
				r.Header.Set(header[i], header[i+1])
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			return w
		}
		want := http.StatusNotFound
		if dev {
			want = http.StatusOK
		}
		signIn := "/api/collections/" + core.CollectionNameSuperusers + "/auth-with-password"
		for what, w := range map[string]*httptest.ResponseRecorder{
			"a superuser signing in":      do(http.MethodPost, signIn, `{"identity":"admin@example.test","password":"a-test-password-1234"}`, "Content-Type", "application/json"),
			"a superuser listing boards":  do(http.MethodGet, "/api/collections/boards/records", "", "Authorization", token),
			"a superuser reading a board": do(http.MethodGet, "/api/collections/boards/records/"+id, "", "Authorization", token),
		} {
			if w.Code != want {
				t.Errorf("development mode %v: %s: HTTP %d, want %d", dev, what, w.Code, want)
			}
			if !dev && strings.Contains(w.Body.String(), "League") {
				t.Errorf("development mode %v: %s: the answer names a board", dev, what)
			}
		}
		// Without a token the API is closed in both modes.
		if w := do(http.MethodGet, "/api/collections/boards/records", ""); w.Code != http.StatusNotFound {
			t.Errorf("development mode %v: a visitor listing boards: HTTP %d, want 404", dev, w.Code)
		}
		if a.dashboard != dev {
			t.Errorf("development mode %v: the dashboard is on: %v", dev, a.dashboard)
		}
	}
}

// Changing a board is the scorekeeper's page's alone: PocketBase's own
// write routes are closed, and the viewers' page has no action that writes.
func TestGuard_NothingWritesWithoutTheKey(t *testing.T) {
	handler, a := newTestHandler(t, Config{})
	id, _ := createBoard(t, a.store, "League", KindLeaderboard)
	addEntries(t, a.store, id, "Reds")
	reds := entryID(t, a.store, id, "Reds")

	post := func(method, path, contentType, body string) int {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", contentType)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code
	}
	form := "application/x-www-form-urlencoded"
	for _, action := range []string{"inc", "add", "remove", "undo", "create", "update", "delete"} {
		code := post(http.MethodPost, "/b/"+id, form, "lvt-action="+action+"&id="+reds+"&name=Blues&score=9")
		t.Logf("%s posted to the viewers' page: HTTP %d", action, code)
	}
	post(http.MethodPatch, "/api/collections/entries/records/"+reds, "application/json", `{"score":9}`)
	post(http.MethodPost, "/api/collections/entries/records", "application/json", `{"board":"`+id+`","name":"Blues"}`)
	post(http.MethodDelete, "/api/collections/boards/records/"+id, "application/json", "")

	if got, want := standing(t, a.store, id), "Reds 0"; got != want {
		t.Errorf("after writes without the key the standing is %q, want %q", got, want)
	}
}

// TestGuard_KeyLeavesTheAddressWhenAHandlerPanics: PocketBase logs a
// request's address after the request ends, also one that ended in a
// panic. The control key is out of the address by then.
func TestGuard_KeyLeavesTheAddressWhenAHandlerPanics(t *testing.T) {
	a, pb := newTestApp(t, t.TempDir(), Config{})
	id, key := createBoard(t, a.store, "Final", KindMatch)
	e := &core.RequestEvent{App: pb}
	e.Request, e.Response = httptest.NewRequest(http.MethodGet, "/c/"+id+"/"+key, nil), httptest.NewRecorder()
	chain := &hook.Hook[*core.RequestEvent]{}
	chain.BindFunc(a.guard)
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the handler's panic did not pass through the guard")
			}
		}()
		_ = chain.Trigger(e, func(*core.RequestEvent) error { panic("the page's handler failed") })
	}()
	if got := e.Request.URL.String(); strings.Contains(got, key) || !strings.Contains(got, "/c/"+id+"/") {
		t.Errorf("after a panic the request's address is %q, want the control page's without the key", got)
	}
}
