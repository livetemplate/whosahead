package scoreboard

import (
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

const (
	maxTitleLen  = 60
	defaultTitle = "Scoreboard"
	maxFormBytes = 4096
)

// createBoard answers the form on the home page: it makes a board and sends
// the visitor to its scorekeeper's page.
func (a *App) createBoard(e *core.RequestEvent) error {
	w, r := e.Response, e.Request
	refuse := func(status int, reason string) error {
		http.Error(w, reason, status)
		return nil
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	if err := r.ParseForm(); err != nil {
		return refuse(http.StatusBadRequest, "the form is too large or cannot be read")
	}
	title := strings.TrimSpace(r.FormValue("title"))
	if title == "" {
		title = defaultTitle
	}
	if utf8.RuneCountInString(title) > maxTitleLen {
		return refuse(http.StatusBadRequest, "title is too long")
	}
	kind := Kind(r.FormValue("kind"))
	if kind == "" {
		kind = KindLeaderboard
	}
	if !kind.valid() {
		return refuse(http.StatusBadRequest, "unknown kind of board")
	}

	if wait, reason := a.limits.take(visitorKey(r, a.cfg)); reason != "" {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())))
		return refuse(http.StatusTooManyRequests, reason)
	}
	id, key, err := a.store.Create(title, kind)
	if err != nil {
		e.App.Logger().Error("could not create a board", "error", err)
		return refuse(http.StatusInternalServerError, "could not create the board")
	}
	return e.Redirect(http.StatusSeeOther, "/c/"+id+"/"+key)
}

// How many boards may be created at once, and how often one more after that.
const (
	visitorBurst  = 10
	visitorRefill = 6 * time.Minute
	// networkBurst is a twentieth of what all visitors together may create,
	// so one network cannot use that up.
	networkBurst  = 50
	networkRefill = time.Minute
	// everyoneBurst bounds how fast the database can grow, whatever
	// addresses the requests come from.
	everyoneBurst  = 1000
	everyoneRefill = 5 * time.Second
)

// boardLimits counts new boards against their visitor, the visitor's
// wider network and all visitors together.
type boardLimits struct {
	visitor, network, everyone *limiter
}

func newBoardLimits() *boardLimits {
	return &boardLimits{
		visitor:  newLimiter(visitorBurst, visitorRefill),
		network:  newLimiter(networkBurst, networkRefill),
		everyone: newLimiter(everyoneBurst, everyoneRefill),
	}
}

// take counts one new board. When a limit is reached it counts nothing, and
// returns how long to wait and what to tell the visitor. A visitor therefore
// loses none of their own allowance to a refusal that others caused.
func (l *boardLimits) take(visitor string) (wait time.Duration, reason string) {
	if !l.visitor.allow(visitor) {
		return visitorRefill, "Too many new boards from your address. Try again in a few minutes."
	}
	network, wider := networkKey(visitor)
	if wider && !l.network.allow(network) {
		l.visitor.refund(visitor)
		return networkRefill, "Too many new boards from your network. Try again in a minute."
	}
	if !l.everyone.allow("") {
		l.visitor.refund(visitor)
		if wider {
			l.network.refund(network)
		}
		return time.Minute, "Too many new boards are being created right now. Try again in a minute."
	}
	return 0, ""
}
