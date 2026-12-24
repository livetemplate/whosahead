package main

import (
	"context"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/livetemplate/livetemplate"
	e2etest "github.com/livetemplate/lvt/testing"
)

const (
	wait         = 10 * time.Second
	pageDeadline = 2 * time.Minute
)

// page is one browser tab, with its console and WebSocket frames recorded.
type page struct {
	name    string
	ctx     context.Context
	console *e2etest.ConsoleLogger
	ws      *e2etest.WSMessageLogger
}

// newPage records the console and the WebSocket frames of the tab in ctx,
// and gives the tab a deadline for the whole test.
func newPage(t *testing.T, name string, ctx context.Context) *page {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, pageDeadline)
	t.Cleanup(cancel)
	p := &page{name: name, ctx: ctx, console: e2etest.NewConsoleLogger()}
	p.console.Start(ctx)
	p.ws = e2etest.RecordWSFrames(ctx)
	return p
}

// secondTab opens another tab in the same browser profile as p, so it
// shares p's cookies.
func (p *page) secondTab(t *testing.T, name string) *page {
	t.Helper()
	ctx, cancel := chromedp.NewContext(p.ctx)
	t.Cleanup(cancel)
	return newPage(t, name, ctx)
}

func (p *page) run(t *testing.T, what string, actions ...chromedp.Action) {
	t.Helper()
	if err := chromedp.Run(p.ctx, actions...); err != nil {
		t.Fatalf("%s: %s: %v", p.name, what, err)
	}
}

func (p *page) open(t *testing.T, url string) {
	t.Helper()
	p.run(t, "open "+url, chromedp.Navigate(url), e2etest.WaitForWebSocketReady(wait))
}

func (p *page) html(t *testing.T) string {
	t.Helper()
	var html string
	p.run(t, "read HTML", chromedp.OuterHTML(`html`, &html, chromedp.ByQuery))
	return html
}

func (p *page) dump(t *testing.T) {
	t.Helper()
	for _, l := range p.console.GetLogs() {
		t.Logf("%s console [%s]: %s", p.name, l.Type, l.Message)
	}
	for _, m := range p.ws.GetMessages() {
		t.Logf("%s ws %s: %s", p.name, m.Direction, m.Data)
	}
	var html string
	if err := chromedp.Run(p.ctx, chromedp.OuterHTML(`body`, &html, chromedp.ByQuery)); err == nil {
		t.Logf("%s rendered HTML:\n%s", p.name, html)
	}
}

// eventually polls the page's HTML until ok accepts it. It reads the DOM
// without running script, so it also works on a page with JavaScript off,
// and it tolerates the page reloading between reads.
func (p *page) eventually(t *testing.T, what string, ok func(html string) bool) {
	t.Helper()
	deadline := time.Now().Add(wait)
	for {
		var html string
		if err := chromedp.Run(p.ctx, chromedp.OuterHTML(`html`, &html, chromedp.ByQuery)); err == nil && ok(html) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: never came to %s", p.name, what)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// rowIs waits until the row at position shows rank, name and score.
func rowIs(position, rank int, name string, score int) chromedp.Action {
	return e2etest.WaitFor(fmt.Sprintf(`(() => {
		const li = document.querySelectorAll('#entries li')[%d];
		return !!li && li.querySelector('.rank').textContent === %q && li.querySelector('.name').textContent === %q && li.querySelector('.score').textContent === %q;
	})()`, position, strconv.Itoa(rank), name, strconv.Itoa(score)), wait)
}

func rowCountIs(n int) chromedp.Action {
	return e2etest.WaitFor(fmt.Sprintf(`document.querySelectorAll('#entries li').length === %d`, n), wait)
}

// screenshot saves the page at the given size when SCOREBOARD_SCREENSHOTS
// names a directory, for looking at the design and for the README.
func (p *page) screenshot(t *testing.T, file string, width, height int64) {
	t.Helper()
	dir := os.Getenv("SCOREBOARD_SCREENSHOTS")
	if dir == "" {
		return
	}
	var png []byte
	p.run(t, "take a screenshot", chromedp.EmulateViewport(width, height), chromedp.FullScreenshot(&png, 100))
	if err := os.WriteFile(filepath.Join(dir, file), png, 0o644); err != nil {
		t.Fatal(err)
	}
}

// answerConfirm makes the page's confirm dialogs answer without showing.
func answerConfirm(accept bool) chromedp.Action {
	return chromedp.Evaluate(fmt.Sprintf(`window.confirm = () => %t`, accept), nil)
}

func awaitPromise(p *runtime.EvaluateParams) *runtime.EvaluateParams {
	return p.WithAwaitPromise(true)
}

func click(selector string) chromedp.Action {
	return chromedp.Evaluate(fmt.Sprintf(`document.querySelector(%q).click()`, selector), nil)
}

// harness is a running server and a browser to open pages in. When the
// test fails it prints every page's console, WebSocket frames and HTML, and
// the server's log.
type harness struct {
	base       string
	serverLogs *e2etest.SafeBuffer
	device     func(name string) *page
	pages      []*page

	port   int
	dbPath string
	server *http.Server
	store  *Store
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping browser test in short mode")
	}
	h := &harness{serverLogs: e2etest.NewSafeBuffer(), dbPath: filepath.Join(t.TempDir(), "boards.db")}
	log.SetOutput(h.serverLogs)
	prevSlog := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(h.serverLogs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() {
		log.SetOutput(os.Stderr)
		slog.SetDefault(prevSlog)
	})

	port, err := e2etest.GetFreePort()
	if err != nil {
		t.Fatal(err)
	}
	h.port = port
	h.startServer(t)
	t.Cleanup(h.stopServer)

	device, inDocker := startChrome(t)
	h.base = browserURL(fmt.Sprintf("http://localhost:%d", port), inDocker)
	h.device = func(name string) *page { return h.track(device(name)) }
	t.Cleanup(func() {
		if t.Failed() {
			for _, p := range h.pages {
				p.dump(t)
			}
			t.Logf("server log:\n%s", h.serverLogs.String())
		}
	})
	return h
}

func (h *harness) startServer(t *testing.T) {
	t.Helper()
	store, err := OpenStore(h.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	h.store = store
	h.server = &http.Server{Addr: fmt.Sprintf(":%d", h.port), Handler: Handler(store, Config{}, livetemplate.WithDevMode(true))}
	go func(server *http.Server) { _ = server.ListenAndServe() }(h.server)
	e2etest.WaitForServer(t, fmt.Sprintf("http://localhost:%d/", h.port), wait)
}

func (h *harness) stopServer() {
	_ = h.server.Close()
	_ = h.store.Close()
}

// restart stops the server and starts it again on the same database, as a
// deploy or a crash does.
func (h *harness) restart(t *testing.T) {
	t.Helper()
	h.stopServer()
	h.startServer(t)
}

func (h *harness) track(p *page) *page {
	h.pages = append(h.pages, p)
	return p
}

// createBoard makes a board of the given kind on the home page and returns
// the paths of its control page and its display page, and its control key.
func (h *harness) createBoard(t *testing.T, operator *page, kind Kind, title string) (controlPath, publicPath, key string) {
	t.Helper()
	var publicText, controlText string
	var qrLoaded bool
	operator.run(t, "create a board on the home page",
		chromedp.Navigate(h.base+"/"),
		chromedp.WaitVisible(`#title`, chromedp.ByQuery),
		click(fmt.Sprintf(`input[name="kind"][value="%s"]`, kind)),
		chromedp.SetValue(`#title`, title, chromedp.ByQuery),
		click(`form button`),
		e2etest.WaitFor(`location.pathname.startsWith('/c/')`, wait),
		e2etest.WaitForWebSocketReady(wait),
		chromedp.Evaluate(`location.pathname`, &controlPath),
		chromedp.Evaluate(`document.querySelector('#public-link').getAttribute('href')`, &publicPath),
		chromedp.Evaluate(`document.querySelector('#public-link').textContent`, &publicText),
		chromedp.Evaluate(`document.querySelector('#control-link').textContent`, &controlText),
		e2etest.WaitFor(`document.querySelector('.share img').complete`, wait),
		chromedp.Evaluate(`document.querySelector('.share img').naturalWidth > 0`, &qrLoaded),
	)
	key = controlPath[strings.LastIndex(controlPath, "/")+1:]
	if len(key) < 26 || !strings.HasPrefix(publicPath, "/b/") {
		t.Fatalf("unexpected links: control %q, public %q", controlPath, publicPath)
	}
	if publicText != h.base+publicPath {
		t.Errorf("the control page shows the public link as %q, want %q", publicText, h.base+publicPath)
	}
	if controlText != h.base+controlPath {
		t.Errorf("the control page shows the scorekeeper link as %q, want %q", controlText, h.base+controlPath)
	}
	if !qrLoaded {
		t.Error("the QR code image did not load")
	}
	return controlPath, publicPath, key
}

// assertNoControl checks that the viewers got no control and no trace of
// the control key: not in their pages, not in their frames, and not in the
// server's log.
func (h *harness) assertNoControl(t *testing.T, key string, viewers ...*page) {
	t.Helper()
	for _, v := range viewers {
		html := v.html(t)
		if strings.Contains(html, key) {
			t.Errorf("%s has the control key in its page", v.name)
		}
		for _, control := range []string{"<form", "<button", "<input", "<select", "public-link", "control-link"} {
			if strings.Contains(html, control) {
				t.Errorf("%s has %q in its page", v.name, control)
			}
		}
		for _, m := range v.ws.GetMessages() {
			if strings.Contains(m.Data, key) {
				t.Errorf("%s has the control key in a WebSocket frame", v.name)
			}
		}
	}
	if strings.Contains(h.serverLogs.String(), key) {
		t.Error("the server log contains the control key")
	}
}

// assertSelfContained checks that the page loaded nothing from another
// host: the binary serves all a browser needs.
func (p *page) assertSelfContained(t *testing.T) {
	t.Helper()
	var foreign []string
	var scripts int
	p.run(t, "list loaded resources",
		chromedp.Evaluate(`performance.getEntriesByType('resource').map(e => e.name).filter(u => !u.startsWith(location.origin + '/'))`, &foreign),
		chromedp.Evaluate(`document.querySelectorAll('script[src^="/static/"]').length`, &scripts))
	if len(foreign) > 0 {
		t.Errorf("%s loaded from other hosts: %v", p.name, foreign)
	}
	if scripts == 0 {
		t.Errorf("%s has no script from /static/", p.name)
	}
}

// openWithoutJS opens url in a page that runs no JavaScript.
func (p *page) openWithoutJS(t *testing.T, url, visible string) {
	t.Helper()
	p.run(t, "open "+url+" without JavaScript",
		emulation.SetScriptExecutionDisabled(true),
		chromedp.Navigate(url),
		chromedp.WaitVisible(visible, chromedp.ByQuery),
	)
}

// textIs waits until the element at selector shows text.
func textIs(selector, text string) chromedp.Action {
	return e2etest.WaitFor(fmt.Sprintf(`document.querySelector(%q)?.textContent === %q`, selector, text), wait)
}

// postAction sends a form post for an action to the page's own path, the way
// a browser without JavaScript does, and gives the response's status.
func postAction(body string) string {
	return fmt.Sprintf(`fetch(location.pathname, {
		method: 'POST',
		headers: {'Content-Type': 'application/x-www-form-urlencoded'},
		body: %q,
	}).then(r => r.status)`, body)
}

// startChrome returns a function that opens a tab with its own cookies,
// like a separate device, and reports whether the browser runs in Docker,
// where the test machine is host.docker.internal and not localhost. It uses
// Chrome in Docker when Docker runs, as the livetemplate repositories do,
// and local headless Chrome otherwise.
func startChrome(t *testing.T) (device func(name string) *page, inDocker bool) {
	t.Helper()
	var alloc context.Context
	var cancel context.CancelFunc
	var opts []chromedp.ContextOption
	if exec.Command("docker", "info").Run() == nil {
		debugPort, err := e2etest.StartDockerChromeOnFreePort(t)
		if err != nil {
			t.Fatalf("start Chrome in Docker: %v", err)
		}
		t.Cleanup(func() { e2etest.StopDockerChrome(t, debugPort) })
		alloc, cancel = chromedp.NewRemoteAllocator(context.Background(), fmt.Sprintf("http://localhost:%d", debugPort))
		opts = append(opts, chromedp.WithNewBrowserContext())
		inDocker = true
	} else {
		// Each context made from an exec allocator is a browser of its own.
		t.Log("Docker is not running: using local headless Chrome")
		alloc, cancel = chromedp.NewExecAllocator(context.Background(), chromedp.DefaultExecAllocatorOptions[:]...)
	}
	t.Cleanup(cancel)
	return func(name string) *page {
		ctx, cancel := chromedp.NewContext(alloc, opts...)
		t.Cleanup(cancel)
		return newPage(t, name, ctx)
	}, inDocker
}

// browserURL is the address at which the test's browser reaches a server
// that the test machine reaches at url.
func browserURL(url string, inDocker bool) string {
	if !inDocker {
		return url
	}
	for _, local := range []string{"://localhost", "://127.0.0.1"} {
		url = strings.Replace(url, local, "://host.docker.internal", 1)
	}
	return url
}
