package scoreboard

import (
	_ "embed"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

//go:embed pages/not-found.html
var notFoundPage string

// guard answers the scoreboard's own addresses and nothing else.
//
// A viewer has only a link, so anyone may read a board. PocketBase's REST
// API and lvtpb's page for each collection would therefore list every
// board to anyone who asked. Both are not found here.
func (a *App) guard(e *core.RequestEvent) error {
	path := e.Request.URL.Path
	switch {
	case path == "/", path == "/new", path == "/api/health", strings.HasPrefix(path, "/static/"):
		return e.Next()
	case e.App.IsDev() && forDashboard(e):
		return e.Next()
	}
	id, key, ok := boardPath(path)
	if !ok {
		return notFound(e)
	}
	board, mayChange, found := a.store.Access(id, key)
	if !found || (key != "" && !mayChange) {
		return notFound(e)
	}
	if a.store.now().Sub(board.ActiveAt) > touchEvery {
		a.store.Touch(board.ID)
	}
	if key == "" {
		return e.Next()
	}
	return serveWithKey(e, id)
}

// boardPath reads a board's address: /b/{id} shows it, with its QR code
// below that, and /c/{id}/{key} also changes it.
func boardPath(path string) (id, key string, ok bool) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	switch {
	case len(parts) >= 2 && parts[0] == "b":
		return parts[1], "", true
	case len(parts) == 3 && parts[0] == "c":
		return parts[1], parts[2], true
	}
	return "", "", false
}

// forDashboard reports whether a request is part of PocketBase's dashboard:
// its pages, a superuser's sign-in, or a call by a signed-in superuser.
func forDashboard(e *core.RequestEvent) bool {
	path := e.Request.URL.Path
	return strings.HasPrefix(path, "/_/") ||
		strings.HasPrefix(path, "/api/collections/"+core.CollectionNameSuperusers+"/") ||
		strings.HasPrefix(path, "/api/") && e.HasSuperuserAuth()
}

// serveWithKey serves a page whose address holds a board's control key. The
// key is a password, so it goes neither to other sites nor into the log.
func serveWithKey(e *core.RequestEvent, id string) error {
	e.Response.Header().Set("Referrer-Policy", "no-referrer")
	// Under that policy a browser sends "Origin: null" with a plain form
	// post, which livetemplate's origin check refuses. The check guards
	// what a browser sends by itself, such as a cookie. Here the key in the
	// address is the whole permission, and it has just been checked.
	if e.Request.Header.Get("Origin") == "null" {
		e.Request.Header.Del("Origin")
	}
	// PocketBase logs the address once the request has ended, also when a
	// handler panicked.
	defer func() {
		e.Request.URL.Path = "/c/" + id + "/…"
		e.Request.URL.RawPath = ""
	}()
	return e.Next()
}

func notFound(e *core.RequestEvent) error {
	if e.Request.Method == http.MethodGet && strings.Contains(e.Request.Header.Get("Accept"), "text/html") {
		return e.HTML(http.StatusNotFound, notFoundPage)
	}
	return e.NotFoundError("", nil)
}
