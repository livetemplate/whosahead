package main

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/hook"
	"github.com/livetemplate/lvt/lvtpb"

	_ "github.com/livetemplate/scoreboard/migrations"
)

//go:embed pages static
var assets embed.FS

const (
	maxNameLen   = 40
	maxTitleLen  = 60
	defaultTitle = "Scoreboard"
	// One address may create newBoardBurst boards at once, and after that
	// one more every newBoardRefill.
	newBoardBurst  = 10
	newBoardRefill = 6 * time.Minute
	// The visitors of one wider IPv6 network together may create
	// networkBoardBurst boards at once, and after that one more every
	// networkBoardRefill. One network can then use a twentieth of what all
	// visitors together may create at once.
	networkBoardBurst  = 50
	networkBoardRefill = time.Minute
	// All visitors together may create allBoardsBurst boards at once, and
	// after that one more every allBoardsRefill. It bounds how fast the
	// database can grow whatever addresses the requests come from.
	allBoardsBurst  = 1000
	allBoardsRefill = 5 * time.Second
	maxFormBytes    = 4096

	notFoundPage = `<!DOCTYPE html>
<html lang="en">
<head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1.0">
    <title>Not found</title>
    <link rel="stylesheet" href="/static/style.css">
</head>
<body>
    <main>
        <h1>Not found</h1>
        <p>There is no board at this address. A board is deleted after 30 days without use.</p>
        <p><a href="/">Create a board</a></p>
    </main>
</body>
</html>
`
)

var (
	errForbidden = errors.New("this link cannot change the board")
	errBadName   = errors.New("enter a name of 1 to 40 characters")
)

// Config is what the server needs to know about where it runs.
type Config struct {
	// TrustForwardedHeaders says that a reverse proxy in front of the
	// server may set X-Forwarded-Proto and the like. It decides how a
	// board's links are written, never who a visitor is.
	TrustForwardedHeaders bool
	// TrustForwardedFor says that a reverse proxy in front of the server
	// adds the visitor's address at the end of X-Forwarded-For. Without
	// such a proxy it must be false, or a visitor can forge its address.
	TrustForwardedFor bool
	// ClientIPHeader names the header in which the host's proxy puts the
	// visitor's address, where X-Forwarded-For does not end with it: for
	// example Fly-Client-IP on Fly.io or CF-Connecting-IP behind Cloudflare.
	// Set it only when that proxy overwrites the header on every request.
	ClientIPHeader string
}

// App is the scoreboard inside a PocketBase app.
type App struct {
	store         *Store
	cfg           Config
	newBoards     *limiter
	networkBoards *limiter
	allBoards     *limiter
	clocks        *clockEnds
	// dashboard says that PocketBase's dashboard and the API behind it
	// answer. It is set when the server starts.
	dashboard bool
}

// Setup adds the scoreboard to a PocketBase app: its pages, its routes and
// its rules for who reaches what. Call it before the app starts.
func Setup(pb core.App, cfg Config) (*App, error) {
	pages, err := fs.Sub(assets, "pages")
	if err != nil {
		return nil, err
	}
	store := NewStore(pb)
	a := &App{
		store:         store,
		cfg:           cfg,
		newBoards:     newLimiter(newBoardBurst, newBoardRefill),
		networkBoards: newLimiter(networkBoardBurst, networkBoardRefill),
		allBoards:     newLimiter(allBoardsBurst, allBoardsRefill),
		clocks:        newClockEnds(store),
	}

	pb.OnServe().BindFunc(func(se *core.ServeEvent) error {
		// PocketBase's dashboard is a tool for development. A server that
		// anyone can reach offers no sign-in for it, and makes no first
		// superuser with a link to it in the log.
		a.dashboard = pb.IsDev()
		if !a.dashboard {
			se.InstallerFunc = nil
			// PocketBase's start message names the dashboard's address.
			if se.StartBannerFunc != nil {
				se.StartBannerFunc = func(baseURL string) { fmt.Println("Server started at " + baseURL) }
			}
		}
		// After the token is read, so a signed-in superuser is known.
		se.Router.Bind(&hook.Handler[*core.RequestEvent]{
			Id:       "scoreboardGuard",
			Priority: apis.DefaultLoadAuthTokenMiddlewarePriority + 1,
			Func:     a.guard,
		})
		se.Router.GET("/static/{file}", apis.WrapStdHandler(http.HandlerFunc(serveStatic)))
		se.Router.POST("/new", a.createBoard)
		se.Router.GET("/b/{id}/qr.svg", func(e *core.RequestEvent) error {
			serveQR(e.Response, a.origin(e.Request)+"/b/"+e.Request.PathValue("id"))
			return nil
		})
		if err := a.clocks.followAll(); err != nil {
			pb.Logger().Error("could not look for running clocks", "error", err)
		}
		return se.Next()
	})
	pb.OnTerminate().BindFunc(func(e *core.TerminateEvent) error {
		a.clocks.stopAll()
		return e.Next()
	})
	pb.Cron().MustAdd("delete-unused-boards", "17 * * * *", func() {
		n, err := store.DeleteExpired()
		if err != nil {
			pb.Logger().Error("could not delete unused boards", "error", err)
		} else if n > 0 {
			pb.Logger().Info("deleted unused boards", "count", n)
		}
	})
	// A two-team board's row carries its clock as the page shows it.
	pb.OnRecordEnrich("boards").BindFunc(func(e *core.RecordEnrichEvent) error {
		if Kind(e.Record.GetString("kind")) == KindMatch {
			e.Record.WithCustomData(true)
			e.Record.Set("clock", clockView(matchOf(e.Record).Clock, store.now()))
		}
		return e.Next()
	})

	lvtpb.Register(pb, lvtpb.Config{
		Pages: pages,
		Live: lvtpb.Queries{
			"board":   lvtpb.Query("boards").Filter("id = {:id}").Required(),
			"entries": lvtpb.Query("entries").Filter("board = {:id}").Sort("-score,position"),
		},
		Controllers: map[string]any{"c/{id}/{key}": &Scorekeeper{app: a}},
		Mount:       a.mount,
	})
	return a, nil
}

// origin is the scheme and host the request came to.
func (a *App) origin(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || (a.cfg.TrustForwardedHeaders && r.Header.Get("X-Forwarded-Proto") == "https") {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func cleanName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	return name, name != "" && utf8.RuneCountInString(name) <= maxNameLen
}

// boardPath reads a board page's address: /b/{id} shows a board, and
// /c/{id}/{key} also controls it.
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

// guard decides which addresses the server answers. A PocketBase app with
// lvtpb also serves a table of each readable collection, sign-up and
// sign-in pages, and a REST API that lists every readable record. A board
// has to be readable by anyone, because its link is all a viewer has, so
// those would list every board. The scoreboard has no accounts and no
// public API: everything but its own pages is not found.
//
// PocketBase's dashboard at /_/ and its API answer only in development
// mode, which "go run" and the --dev flag turn on, and there the API
// answers only a signed-in superuser. A sign-in page for the whole
// database is nothing to leave on a public server.
func (a *App) guard(e *core.RequestEvent) error {
	path := e.Request.URL.Path
	switch {
	case path == "/", path == "/new", path == "/api/health", strings.HasPrefix(path, "/static/"):
		return e.Next()
	case strings.HasPrefix(path, "/_/"):
		if a.dashboard {
			return e.Next()
		}
		return notFound(e)
	case strings.HasPrefix(path, "/api/"):
		if a.dashboard && (e.HasSuperuserAuth() || strings.HasPrefix(path, "/api/collections/"+core.CollectionNameSuperusers+"/")) {
			return e.Next()
		}
		return notFound(e)
	}
	id, key, ok := boardPath(path)
	if !ok {
		return notFound(e)
	}
	board, operator, found := a.store.Access(id, key)
	if !found || (key != "" && !operator) {
		return notFound(e)
	}
	if a.store.now().Sub(board.ActiveAt) > touchEvery {
		a.store.Touch(board.ID)
	}
	if key == "" {
		return e.Next()
	}
	e.Response.Header().Set("Referrer-Policy", "no-referrer")
	// Under that policy a browser sends "Origin: null" with a plain form
	// post, which livetemplate's origin check refuses. The check guards
	// what a browser sends by itself, such as a cookie. Here the key in the
	// address is the whole permission, and it has just been checked.
	if e.Request.Header.Get("Origin") == "null" {
		e.Request.Header.Del("Origin")
	}
	// PocketBase's request log reads the address after the request is
	// answered. The key is a password, so it does not go into the log, also
	// when a handler panics.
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

// mount gives the scorekeeper's page its two links. They are written with
// the host the scorekeeper came to, and no viewer's page gets them.
func (a *App) mount(st lvtpb.State, r *http.Request) lvtpb.State {
	if r == nil || r.PathValue("key") == "" {
		return st
	}
	st.Live["links"] = []lvtpb.Row{{
		"viewers":     a.origin(r) + "/b/" + r.PathValue("id"),
		"scorekeeper": a.origin(r) + "/c/" + r.PathValue("id") + "/" + r.PathValue("key"),
	}}
	return st
}

// allowNewBoard counts a new board against its visitor, the visitor's
// wider network and all visitors together. When one of them has none left
// it returns how many seconds to wait and what to tell the visitor.
//
// A visitor who is refused for the network or for all visitors gets back
// what was counted against them. They lose nothing of their own allowance
// to a refusal that others caused, and the limiters remember only the
// visitors and networks that created a board.
func (a *App) allowNewBoard(visitor string) (wait, reason string) {
	if !a.newBoards.allow(visitor) {
		return "360", "Too many new boards from your address. Try again in a few minutes."
	}
	network, wider := networkKey(visitor)
	if wider && !a.networkBoards.allow(network) {
		a.newBoards.refund(visitor)
		return "60", "Too many new boards from your network. Try again in a minute."
	}
	if !a.allBoards.allow("") {
		a.newBoards.refund(visitor)
		if wider {
			a.networkBoards.refund(network)
		}
		return "60", "Too many new boards are being created right now. Try again in a minute."
	}
	return "", ""
}

func (a *App) createBoard(e *core.RequestEvent) error {
	w, r := e.Response, e.Request
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "the form is too large or cannot be read", http.StatusBadRequest)
		return nil
	}
	title := strings.TrimSpace(r.FormValue("title"))
	if title == "" {
		title = defaultTitle
	}
	if utf8.RuneCountInString(title) > maxTitleLen {
		http.Error(w, "title is too long", http.StatusBadRequest)
		return nil
	}
	kind := Kind(r.FormValue("kind"))
	if kind == "" {
		kind = KindLeaderboard
	}
	if !kind.valid() {
		http.Error(w, "unknown kind of board", http.StatusBadRequest)
		return nil
	}
	if wait, reason := a.allowNewBoard(visitorKey(r, a.cfg)); reason != "" {
		w.Header().Set("Retry-After", wait)
		http.Error(w, reason, http.StatusTooManyRequests)
		return nil
	}
	id, key, err := a.store.Create(title, kind)
	if err != nil {
		e.App.Logger().Error("could not create a board", "error", err)
		http.Error(w, "could not create the board", http.StatusInternalServerError)
		return nil
	}
	http.Redirect(w, r, "/c/"+id+"/"+key, http.StatusSeeOther)
	return nil
}
