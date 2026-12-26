package scoreboard

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	e2etest "github.com/livetemplate/lvt/testing"
)

// loadTransport is shared by every page load, so that they reuse a few
// connections and leave the local ports to the WebSockets.
var loadTransport = &http.Transport{MaxIdleConns: 128, MaxIdleConnsPerHost: 128}

// dialPage opens a page as the server sees a browser do it: a page load,
// then a WebSocket with the page's cookies, whose first frame is the page.
func dialPage(base, path string) (*websocket.Conn, error) {
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 60 * time.Second, Transport: loadTransport}
	resp, err := client.Get(base + path)
	if err != nil {
		return nil, fmt.Errorf("load %s: %w", path, err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("load %s: HTTP %d", path, resp.StatusCode)
	}
	pageURL, _ := url.Parse(base + path)
	header := http.Header{"Origin": {base}}
	for _, c := range jar.Cookies(pageURL) {
		header.Add("Cookie", c.Name+"="+c.Value)
	}
	dialer := websocket.Dialer{HandshakeTimeout: 60 * time.Second}
	conn, _, err := dialer.Dial("ws"+strings.TrimPrefix(base, "http")+path, header)
	if err != nil {
		return nil, fmt.Errorf("open the WebSocket of %s: %w", path, err)
	}
	if _, _, err := conn.ReadMessage(); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("first frame of %s: %w", path, err)
	}
	return conn, nil
}

func processStat(t *testing.T, pid int, field string) string {
	t.Helper()
	out, err := exec.Command("ps", "-o", field+"=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		t.Fatalf("ps: %v", err)
	}
	return strings.TrimSpace(string(out))
}

// cpuTime reads the CPU time a process has used, which ps prints as
// minutes:seconds or hours:minutes:seconds.
func cpuTime(t *testing.T, pid int) time.Duration {
	t.Helper()
	var seconds float64
	for _, part := range strings.Split(processStat(t, pid, "cputime"), ":") {
		n, err := strconv.ParseFloat(part, 64)
		if err != nil {
			t.Fatalf("unexpected cputime part %q", part)
		}
		seconds = seconds*60 + n
	}
	return time.Duration(seconds * float64(time.Second))
}

func envInt(name string, fallback int) int {
	if n, err := strconv.Atoi(os.Getenv(name)); err == nil && n > 0 {
		return n
	}
	return fallback
}

var entryRow = regexp.MustCompile(`<li data-key="([a-z0-9]+)"`)

// entryIDs reads the ids of a board's entries from its public page.
func entryIDs(pageURL string) ([]string, error) {
	client := &http.Client{Timeout: 60 * time.Second, Transport: loadTransport}
	resp, err := client.Get(pageURL)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	page, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, m := range entryRow.FindAllSubmatch(page, -1) {
		ids = append(ids, string(m[1]))
	}
	return ids, nil
}

// loadBoard is one board under load: its operator and its viewers.
type loadBoard struct {
	controlPath string
	publicPath  string
	operator    *websocket.Conn
	arrivals    chan time.Time
	viewers     int
}

// change sends one action as the operator and waits until every viewer of
// the board has received the update, returning how long each took.
func (b *loadBoard) change(action string, data map[string]any) ([]time.Duration, error) {
	sent := time.Now()
	if err := b.operator.WriteJSON(map[string]any{"action": action, "data": data, "submitter": action}); err != nil {
		return nil, fmt.Errorf("send %s: %w", action, err)
	}
	latencies := make([]time.Duration, 0, b.viewers)
	timeout := time.After(30 * time.Second)
	for len(latencies) < b.viewers {
		select {
		case at := <-b.arrivals:
			latencies = append(latencies, at.Sub(sent))
		case <-timeout:
			return nil, fmt.Errorf("%s reached %d of %d viewers in 30 s", action, len(latencies), b.viewers)
		}
	}
	return latencies, nil
}

// TestLoad_ViewersOnBoards starts the built server as its own process, opens
// boards with many display pages each, and has every board's operator change
// the score at a steady interval. It reports how long a change takes to
// reach the board's viewers and what the server process uses. It runs when
// WHOSAHEAD_LOAD_VIEWERS says how many viewers each board gets:
//
//	ulimit -n 10240
//	WHOSAHEAD_LOAD_VIEWERS=200 go test -run TestLoad -v ./scoreboard
//	WHOSAHEAD_LOAD_BOARDS=100 WHOSAHEAD_LOAD_VIEWERS=100 WHOSAHEAD_LOAD_INTERVAL=5s go test -run TestLoad -v ./scoreboard
//
// WHOSAHEAD_LOAD_BOARDS (1), WHOSAHEAD_LOAD_CHANGES per board (40),
// WHOSAHEAD_LOAD_INTERVAL between a board's changes (500ms) and
// WHOSAHEAD_LOAD_CPUS for the server (1) are optional.
func TestLoad_ViewersOnBoards(t *testing.T) {
	viewers := envInt("WHOSAHEAD_LOAD_VIEWERS", 0)
	if viewers == 0 {
		t.Skip("WHOSAHEAD_LOAD_VIEWERS is not set")
	}
	boardCount := envInt("WHOSAHEAD_LOAD_BOARDS", 1)
	changes := envInt("WHOSAHEAD_LOAD_CHANGES", 40)
	cpus := envInt("WHOSAHEAD_LOAD_CPUS", 1)
	interval := 500 * time.Millisecond
	if d, err := time.ParseDuration(os.Getenv("WHOSAHEAD_LOAD_INTERVAL")); err == nil && d > 0 {
		interval = d
	}

	dir := t.TempDir()
	bin := filepath.Join(dir, "whosahead")
	if out, err := exec.Command("go", "build", "-o", bin, "..").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	port, err := e2etest.GetFreePort()
	if err != nil {
		t.Fatal(err)
	}
	// Each board is created from its own address, as boards are in real
	// use, so the limit on new boards per address does not apply.
	const creatorHeader = "X-Load-Client"
	// PocketBase takes a binary in the temporary folder for "go run" and
	// turns on its development mode, which prints every SQL statement.
	server := exec.Command(bin, "serve", "--dev=false", "--http=127.0.0.1:"+strconv.Itoa(port), "--dir="+filepath.Join(dir, "data"))
	server.Env = append(os.Environ(),
		"GOMAXPROCS="+strconv.Itoa(cpus),
		"LVT_TRUST_FORWARDED_HEADERS=false",
		"CLIENT_IP_HEADER="+creatorHeader,
		"LVT_LOG_LEVEL=warn",
	)
	logs := e2etest.NewSafeBuffer()
	server.Stdout, server.Stderr = logs, logs
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	var conns []*websocket.Conn
	t.Cleanup(func() {
		for _, conn := range conns {
			if conn != nil {
				_ = conn.Close()
			}
		}
		_ = server.Process.Kill()
		_ = server.Wait()
		if t.Failed() {
			log := logs.String()
			t.Logf("server log (last part):\n%s", log[max(0, len(log)-4000):])
		}
	})
	pid := server.Process.Pid
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	e2etest.WaitForServer(t, base+"/api/health", wait)
	idleRSS := processStat(t, pid, "rss")

	noRedirect := &http.Client{
		Transport:     loadTransport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	boards := make([]*loadBoard, boardCount)
	for i := range boards {
		form := url.Values{"title": {fmt.Sprintf("Load %d", i+1)}, "kind": {"leaderboard"}}
		req, _ := http.NewRequest(http.MethodPost, base+"/new", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set(creatorHeader, fmt.Sprintf("10.9.%d.%d", i/250, i%250+1))
		resp, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		controlPath := resp.Header.Get("Location")
		parts := strings.Split(strings.Trim(controlPath, "/"), "/")
		if resp.StatusCode != http.StatusSeeOther || len(parts) != 3 {
			t.Fatalf("create board %d: HTTP %d, Location %q", i+1, resp.StatusCode, controlPath)
		}
		boards[i] = &loadBoard{
			controlPath: controlPath,
			publicPath:  "/b/" + parts[1],
			arrivals:    make(chan time.Time, viewers*4),
			viewers:     viewers,
		}
	}

	// Every connection: one operator and the viewers of each board.
	type seat struct {
		board    *loadBoard
		operator bool
	}
	var seats []seat
	for _, b := range boards {
		seats = append(seats, seat{b, true})
		for range viewers {
			seats = append(seats, seat{b, false})
		}
	}
	conns = make([]*websocket.Conn, len(seats))
	dialErrors := make([]error, len(seats))
	connectStart := time.Now()
	var wg sync.WaitGroup
	sem := make(chan struct{}, 50)
	for i, s := range seats {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			path := s.board.publicPath
			if s.operator {
				path = s.board.controlPath
			}
			conns[i], dialErrors[i] = dialPage(base, path)
		}()
	}
	wg.Wait()
	failed := 0
	for _, err := range dialErrors {
		if err != nil {
			if failed == 0 {
				t.Errorf("first connection that failed: %v", err)
			}
			failed++
		}
	}
	if failed > 0 {
		t.Fatalf("%d of %d connections failed", failed, len(seats))
	}
	connectTime := time.Since(connectStart)
	for i, s := range seats {
		conn := conns[i]
		if s.operator {
			s.board.operator = conn
		}
		go func() {
			for {
				_, frame, err := conn.ReadMessage()
				if err != nil {
					return
				}
				// A frame with an empty tree changes nothing on the page.
				if !s.operator && !bytes.HasPrefix(frame, []byte(`{"tree":{}`)) {
					s.board.arrivals <- time.Now()
				}
			}
		}()
	}
	connectedRSS := processStat(t, pid, "rss")

	// Every board gets eight entries, then its changes at the interval,
	// with the boards spread evenly over it.
	var mu sync.Mutex
	var all, slowest []time.Duration
	var cpuBefore time.Duration
	var started time.Time
	ready := make(chan struct{})
	var setup sync.WaitGroup
	setup.Add(len(boards))
	wg = sync.WaitGroup{}
	for i, b := range boards {
		wg.Add(1)
		go func() {
			defer wg.Done()
			prepared := false
			defer func() {
				if !prepared {
					setup.Done()
				}
			}()
			for _, name := range []string{"Reds", "Blues", "Greens", "Yellows", "Whites", "Blacks", "Pinks", "Greys"} {
				if _, err := b.change("add", map[string]any{"name": name}); err != nil {
					t.Errorf("board %d: %v", i+1, err)
					return
				}
			}
			ids, err := entryIDs(base + b.publicPath)
			if err != nil || len(ids) != 8 {
				t.Errorf("board %d: found the entries %v: %v", i+1, ids, err)
				return
			}
			prepared = true
			setup.Done()
			<-ready
			time.Sleep(interval * time.Duration(i) / time.Duration(len(boards)))
			for n := range changes {
				latencies, err := b.change("inc", map[string]any{"id": ids[n%8]})
				if err != nil {
					t.Errorf("board %d: %v", i+1, err)
					return
				}
				mu.Lock()
				all = append(all, latencies...)
				slowest = append(slowest, slices.Max(latencies))
				mu.Unlock()
				time.Sleep(interval)
			}
		}()
	}
	setup.Wait()
	cpuBefore = cpuTime(t, pid)
	started = time.Now()
	close(ready)
	wg.Wait()
	elapsed := time.Since(started)
	cpuUsed := cpuTime(t, pid) - cpuBefore
	if t.Failed() || len(all) == 0 {
		return
	}
	slices.Sort(all)
	slices.Sort(slowest)
	pct := func(d []time.Duration, p int) time.Duration {
		return d[min(len(d)*p/100, len(d)-1)].Round(100 * time.Microsecond)
	}

	t.Logf("%d boards with %d viewers each: %d connections, opened in %v", boardCount, viewers, len(seats), connectTime.Round(time.Millisecond))
	t.Logf("each board changed its score %d times, once every %v: %d changes and %d updates over %v (%.0f changes a second)",
		changes, interval, len(slowest), len(all), elapsed.Round(time.Second), float64(len(slowest))/elapsed.Seconds())
	t.Logf("time for a change to reach a viewer: median %v, 95%% within %v, 99%% within %v, slowest %v", pct(all, 50), pct(all, 95), pct(all, 99), pct(all, 100))
	t.Logf("time for a change to reach every viewer of its board: median %v, 95%% within %v, slowest %v", pct(slowest, 50), pct(slowest, 95), pct(slowest, 100))
	t.Logf("server memory: %s KB idle, %s KB with everyone connected, %s KB at the end", idleRSS, connectedRSS, processStat(t, pid, "rss"))
	t.Logf("server CPU: %v used in %v, which is %.0f%% of one CPU (the server had %d)", cpuUsed.Round(10*time.Millisecond), elapsed.Round(time.Second), 100*cpuUsed.Seconds()/elapsed.Seconds(), cpus)
}
