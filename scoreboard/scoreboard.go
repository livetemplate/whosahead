// Package scoreboard is a live scoreboard that runs inside a PocketBase app.
//
// The pages in pages/ are html/template files. lvtpb fills them from
// PocketBase and keeps every open copy up to date, so most of this package
// is about scores and not about sending them:
//
//	scoreboard.go   puts the parts together: start here
//	scorekeeper.go  the actions behind the buttons
//	leaderboard.go, match.go, clock.go  the rules of the two kinds of board
//	store.go, records.go, undo.go  boards as PocketBase records
//	newboard.go, limiter.go, visitor.go  creating a board, and how often
//	guard.go        which addresses the server answers
package scoreboard

import (
	"embed"
	"io/fs"
	"net/http"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/hook"
	"github.com/livetemplate/lvt/lvtpb"

	_ "github.com/livetemplate/whosahead/migrations"
)

//go:embed pages static
var assets embed.FS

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
	cfg    Config
	store  *Store
	limits *boardLimits
	clocks *clockEnds
}

// Setup adds the scoreboard to a PocketBase app. Call it before the app
// starts.
func Setup(pb core.App, cfg Config) (*App, error) {
	pages, err := fs.Sub(assets, "pages")
	if err != nil {
		return nil, err
	}
	store := NewStore(pb)
	a := &App{cfg: cfg, store: store, limits: newBoardLimits(), clocks: newClockEnds(store)}

	// The pages. Each file in pages/ is served at its own path, so
	// pages/b/{id}.tmpl is the viewers' page at /b/<board>. A page that
	// names a query, as in {{range .Live.entries}}, shows its rows and gets
	// every later change to them.
	lvtpb.Register(pb, lvtpb.Config{
		Pages: pages,
		Live: lvtpb.Queries{
			"board":   lvtpb.Query("boards").Filter("id = {:id}").Required(),
			"entries": lvtpb.Query("entries").Filter("board = {:id}").Sort("-score,position"),
		},
		Controllers: map[string]any{"c/{id}/{key}": &Scorekeeper{app: a}},
		Mount:       a.addLinks,
	})
	pb.OnRecordEnrich("boards").BindFunc(a.addClock)

	pb.OnServe().BindFunc(a.serve)
	pb.OnTerminate().BindFunc(func(e *core.TerminateEvent) error {
		a.clocks.stopAll()
		return e.Next()
	})
	pb.Cron().MustAdd("delete-unused-boards", "17 * * * *", a.deleteUnusedBoards)
	return a, nil
}

// serve adds the routes that are not live pages, and the guard in front of
// all of them.
func (a *App) serve(se *core.ServeEvent) error {
	se.Router.Bind(&hook.Handler[*core.RequestEvent]{
		Id: "whosaheadGuard",
		// After PocketBase has read the token, so a superuser is known.
		Priority: apis.DefaultLoadAuthTokenMiddlewarePriority + 1,
		Func:     a.guard,
	})
	se.Router.POST("/new", a.createBoard)
	se.Router.GET("/b/{id}/qr.svg", a.serveQR)
	se.Router.GET("/static/{file}", apis.WrapStdHandler(http.HandlerFunc(serveStatic)))
	if err := a.clocks.followAll(); err != nil {
		se.App.Logger().Error("could not look for running clocks", "error", err)
	}
	return se.Next()
}

// addLinks gives the scorekeeper's page the board's two links, written with
// the host the scorekeeper came to. No viewer's page gets them.
func (a *App) addLinks(st lvtpb.State, r *http.Request) lvtpb.State {
	if r == nil || r.PathValue("key") == "" {
		return st
	}
	id, key := r.PathValue("id"), r.PathValue("key")
	st.Live["links"] = []lvtpb.Row{{
		"viewers":     a.origin(r) + "/b/" + id,
		"scorekeeper": a.origin(r) + "/c/" + id + "/" + key,
	}}
	return st
}

// addClock gives the row of a two-team board its clock as a page shows it.
func (a *App) addClock(e *core.RecordEnrichEvent) error {
	if kindOf(e.Record) == KindMatch {
		e.Record.WithCustomData(true)
		e.Record.Set("clock", clockView(matchOf(e.Record).Clock, a.store.now()))
	}
	return e.Next()
}

func (a *App) deleteUnusedBoards() {
	log := a.store.app.Logger()
	n, err := a.store.DeleteExpired()
	if err != nil {
		log.Error("could not delete unused boards", "error", err)
	} else if n > 0 {
		log.Info("deleted unused boards", "count", n)
	}
}

// origin is the scheme and host that a request came to.
func (a *App) origin(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || (a.cfg.TrustForwardedHeaders && r.Header.Get("X-Forwarded-Proto") == "https") {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}
