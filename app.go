package main

import (
	"embed"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/livetemplate/livetemplate"
)

//go:embed leaderboard.tmpl match.tmpl home.tmpl
var assets embed.FS

var homePage = template.Must(template.ParseFS(assets, "home.tmpl"))

const (
	maxNameLen   = 40
	maxTitleLen  = 60
	defaultTitle = "Scoreboard"

	// One address may create newBoardBurst boards at once, and after that
	// one more every newBoardRefill.
	newBoardBurst  = 10
	newBoardRefill = 6 * time.Minute
	maxFormBytes   = 4096
)

var (
	errForbidden = errors.New("this link cannot change the board")
	errBadName   = errors.New("enter a name of 1 to 40 characters")
)

// Config is what the server needs to know about where it runs.
type Config struct {
	// TrustForwardedHeaders says that a reverse proxy in front of the
	// server sets X-Forwarded-For and X-Forwarded-Proto. Without a proxy
	// it must be false, or a client can forge its address.
	TrustForwardedHeaders bool
	// ClientIPHeader names the header in which the host's proxy puts the
	// visitor's address, where X-Forwarded-For does not end with it: for
	// example Fly-Client-IP on Fly.io or CF-Connecting-IP behind Cloudflare.
	// Set it only when that proxy overwrites the header on every request.
	ClientIPHeader string
}

// App is what the pages of every kind of board share.
type App struct {
	store     *Store
	cfg       Config
	newBoards *limiter
}

func boardTopic(id string) string { return "board/" + id }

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

// access is what a request's path grants: /b/{id} shows a board, and
// /c/{id}/{key} also controls it.
type access struct {
	board    BoardInfo
	operator bool
}

func (a *App) accessFor(r *http.Request) (access, bool) {
	if r == nil {
		return access{}, false
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case len(parts) == 2 && parts[0] == "b":
		if info, _, ok := a.store.Access(parts[1], ""); ok {
			return access{board: info}, true
		}
	case len(parts) == 3 && parts[0] == "c":
		if info, operator, ok := a.store.Access(parts[1], parts[2]); ok && operator {
			return access{board: info, operator: true}, true
		}
	}
	return access{}, false
}

// Page is what the pages of every kind of board show.
type Page struct {
	BoardID  string
	Title    string
	Operator bool
	// PublicURL is the full address of the display page, for players and
	// viewers. Only the control page gets it, to show and to share.
	PublicURL string
	// ControlURL is the full address of the control page, for scorekeepers.
	// It holds the board's key, so only the control page itself gets it.
	ControlURL string
	// CanUndo says that the control page has a change to take back.
	CanUndo bool
}

// pageFor builds a page from the connection's own request, so a page never
// takes its board or its role from state another page wrote.
func (a *App) pageFor(ctx *livetemplate.Context, kind Kind) (Page, error) {
	acc, ok := a.accessFor(ctx.ConnectRequest())
	if !ok || acc.board.Kind != kind {
		return Page{}, livetemplate.ErrNotFound
	}
	p := Page{BoardID: acc.board.ID, Title: acc.board.Title, Operator: acc.operator}
	if acc.operator {
		r := ctx.ConnectRequest()
		p.PublicURL = a.origin(r) + "/b/" + acc.board.ID
		p.ControlURL = a.origin(r) + r.URL.Path
	}
	return p, nil
}

// operatorOnly refuses every client action on a connection that was not
// opened with the board's control link.
func (a *App) operatorOnly(ctx *livetemplate.Context) error {
	if acc, ok := a.accessFor(ctx.ConnectRequest()); !ok || !acc.operator {
		return errForbidden
	}
	return nil
}

// Handler serves the home page, board creation, and the live board pages.
func Handler(store *Store, cfg Config, opts ...livetemplate.Option) http.Handler {
	app := &App{store: store, cfg: cfg, newBoards: newLimiter(newBoardBurst, newBoardRefill)}
	opts = append([]livetemplate.Option{
		livetemplate.WithTrustForwardedHeaders(cfg.TrustForwardedHeaders),
		livetemplate.WithTopicACL(func(topic, _ string, r *http.Request) (bool, error) {
			acc, ok := app.accessFor(r)
			return ok && topic == boardTopic(acc.board.ID), nil
		}),
	}, opts...)
	boards := map[Kind]http.Handler{
		KindLeaderboard: leaderboardHandler(app, opts),
		KindMatch:       matchHandler(app, opts),
	}

	pages := app.boardPages(boards)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		_ = homePage.Execute(w, map[string]any{"MaxTitleLen": maxTitleLen})
	})
	mux.HandleFunc("POST /new", app.createBoard)
	mux.HandleFunc("GET /static/{file}", serveStatic)
	mux.HandleFunc("GET /healthz", app.health)
	mux.HandleFunc("GET /b/{id}/qr.svg", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if _, _, ok := store.Access(id, ""); !ok {
			http.NotFound(w, r)
			return
		}
		serveQR(w, app.origin(r)+"/b/"+id)
	})
	mux.Handle("/b/{id}", pages)
	mux.Handle("/c/{id}/{key}", pages)
	return mux
}

// health answers 200 when the server can read its database.
func (a *App) health(w http.ResponseWriter, _ *http.Request) {
	if err := a.store.Ping(); err != nil {
		slog.Error("health check failed", "error", err)
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	_, _ = w.Write([]byte("ok\n"))
}

func (a *App) createBoard(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "the form is too large or cannot be read", http.StatusBadRequest)
		return
	}
	title := strings.TrimSpace(r.FormValue("title"))
	if title == "" {
		title = defaultTitle
	}
	if utf8.RuneCountInString(title) > maxTitleLen {
		http.Error(w, "title is too long", http.StatusBadRequest)
		return
	}
	kind := Kind(r.FormValue("kind"))
	if kind == "" {
		kind = KindLeaderboard
	}
	if !kind.valid() {
		http.Error(w, "unknown kind of board", http.StatusBadRequest)
		return
	}
	if !a.newBoards.allow(clientIP(r, a.cfg)) {
		w.Header().Set("Retry-After", "360")
		http.Error(w, "Too many new boards from your address. Try again in a few minutes.", http.StatusTooManyRequests)
		return
	}
	id, key, err := a.store.Create(title, kind)
	if err != nil {
		slog.Error("could not create a board", "error", err)
		http.Error(w, "could not create the board", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/c/"+id+"/"+key, http.StatusSeeOther)
}

// boardPages sends a request to the pages of its board's kind. It answers
// 404 for a path that names no board or carries a wrong key, keeps the
// control link out of the Referer header, and records that the board is in
// use.
func (a *App) boardPages(boards map[Kind]http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		acc, ok := a.accessFor(r)
		if !ok {
			http.NotFound(w, r)
			return
		}
		if acc.operator {
			w.Header().Set("Referrer-Policy", "no-referrer")
		}
		if a.store.now().Sub(acc.board.ActiveAt) > touchEvery {
			a.store.Touch(acc.board.ID)
		}
		boards[acc.board.Kind].ServeHTTP(w, r)
	})
}
