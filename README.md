# Who's Ahead

A live scoreboard. One person keeps score on a phone, and every screen that has the link shows the change at once.

![A phone changes the score and a big screen follows: first a leaderboard, then a two-team game with a running clock](docs/demo.gif)

**Try it: [whosahead.fly.dev](https://whosahead.fly.dev)**. No account, no ads, nothing to install. The demo runs on one small machine that sleeps when nobody is using it, so the first page can take a moment.

## What it does

- **Leaderboard.** Any number of teams or players, up to 100, ranked by score. Ties share a rank.
- **Two teams.** Two scores, a period, and a game clock that counts down or up.
- **Two links per board.** One for the scorekeeper, one for players and viewers, with a QR code to put on a wall or a slide.
- **Undo.** The last 20 changes can be taken back.
- **Any screen.** The display page sizes itself for a phone, a laptop or a projector, and still works with JavaScript turned off, by reloading every five seconds.
- **One binary.** The server is a single file with a SQLite database beside it. A page loads one thing from elsewhere: the livetemplate browser client, from the jsDelivr CDN. Each tag names the hash of its file, so a browser refuses a file that the CDN changed.

## Run your own

With Docker:

```bash
docker build -t whosahead .
```

```bash
docker run -p 8080:8080 -v whosahead-data:/data -e LVT_TRUST_FORWARDED_HEADERS=false whosahead
```

Or as a plain binary, with Go 1.26:

```bash
go build -o whosahead . && ./whosahead
```

Then open <http://localhost:8080>. The data is one SQLite file.

| Setting | Meaning | Default |
|---|---|---|
| `PORT` | Port to listen on | `8080` |
| `DB_PATH` | The SQLite file | `scoreboard.db` (`/data/scoreboard.db` in the image) |
| `LVT_TRUST_FORWARDED_HEADERS` | Set to `false` when no reverse proxy stands in front. Set to `true` behind one that adds the visitor's address at the end of `X-Forwarded-For`, so that new boards are limited per visitor | `true` for links, not used to tell visitors apart unless set |
| `CLIENT_IP_HEADER` | Header in which your host's proxy puts the visitor's address, such as `Fly-Client-IP` or `CF-Connecting-IP` | not set |

Behind a reverse proxy, let WebSocket upgrades through. [fly.toml](fly.toml) is the configuration of the demo, as an example of a small deployment.

## How it works

Who's Ahead is built with [livetemplate](https://github.com/livetemplate/livetemplate), a Go library for server-rendered pages that update live. The pages are ordinary `html/template` files. This is the leaderboard: the two lines that load the livetemplate client in the version the library names, and the list, with the scorekeeper's buttons left out:

```html
<link rel="stylesheet" href="{{lvtClientStyleURL}}" integrity="sha384-…" crossorigin="anonymous">
<script defer src="{{lvtClientScriptURL}}" integrity="sha384-…" crossorigin="anonymous"></script>
...
<ol id="entries">
    {{range .Entries}}
    <li data-key="{{.ID}}" class="{{if eq .Rank 1}}lead{{end}}">
        <span class="rank">{{.Rank}}</span>
        <span class="name">{{.Name}}</span>
        <span class="score">{{.Score}}</span>
    </li>
    {{end}}
</ol>
```

Every page of a board subscribes to the board's topic when it opens:

```go
func (c *Leaderboard) Mount(_ LeaderboardState, ctx *livetemplate.Context) (LeaderboardState, error) {
	s, err := c.view(ctx)
	if err != nil {
		return s, err
	}
	return s, ctx.Subscribe(boardTopic(s.Page.BoardID))
}
```

A change writes the database and then tells every other page of the board to render again:

```go
if err := write(current.Page.BoardID); err != nil {
	return current, err
}
if err := ctx.Publish(boardTopic(current.Page.BoardID), "Refresh", nil); err != nil {
	return current, err
}
```

The server renders each page again, compares it with what that page already shows, and sends only the difference. In the recording above, Greens scores a point and takes the lead. This is the whole message each viewer receives, 121 bytes:

```json
{"tree":{"3":[["u","3",{"4":"6"}],["u","1",{"1":"","2":"2"}],["o",["3","1","2"]]]},"meta":{"success":true,"errors":null}}
```

It says: entry 3 now has 6 points, entry 1 is no longer the leader and has rank 2, and the order is 3, 1, 2. A goal in the two-team game, with the clock running, is 89 bytes.

There is no hand-written JavaScript for any of this. The only script in the repository is [static/clock.js](static/clock.js), 26 lines that tick the clock between messages. A running clock sends nothing: the server sends when it started, each page counts by itself and corrects for a device whose own clock is wrong, and one message arrives when the clock ends.

## What to know before relying on it

- **The scorekeeper link is the key.** There are no accounts. Whoever has that link can change the score, and if you lose it you cannot get back to the controls.
- **Boards expire.** A board is deleted after 30 days without use.
- **New boards are limited** to 10 per address, then one every six minutes. An IPv6 /64 network counts as one address, and the addresses of one /48 network together get 50, then one every minute. All visitors together get 1,000 at once, then one every five seconds. Someone with addresses in many networks can still use up that last allowance. That stops new boards for a while, and existing boards keep working.
- **One server.** The data is one SQLite file on one machine. That is enough for a club or a school, and not built to be spread over several servers.

## Measured

On an Apple-silicon laptop, with the server held to one CPU and every viewer a real WebSocket connection ([load_test.go](load_test.go)):

- **100 boards with 100 viewers each**, every board changing its score every 5 seconds. A change reached all 100 viewers of its board in 23 ms at the median, and within 260 ms for 95 changes in 100. The server used 51% of the CPU.
- **One board with 1,000 viewers**: a change reached all of them within 250 ms.
- **Memory** is the cost: about 120 KB for each open page, so 10,000 viewers need about 1.2 GB.

## Development

```bash
go test ./...
```

The browser tests drive real Chrome: in Docker when Docker is running, otherwise a local Chrome. They record each page's console, WebSocket frames and HTML, and print them with the server's log when a test fails.

| To do this | Run |
|---|---|
| Check a running server, such as a deployment | `SCOREBOARD_URL=https://example.org go test -run TestSmoke .` |
| Load-test 100 boards with 100 viewers each | `ulimit -n 10240; SCOREBOARD_LOAD_BOARDS=100 SCOREBOARD_LOAD_VIEWERS=100 SCOREBOARD_LOAD_INTERVAL=5s go test -run TestLoad -v .` |
| Get the new hashes for the page templates after upgrading livetemplate | `go test -run TestClient .` |
| Record the picture at the top again | `scripts/record-demo.sh` |

## License

[MIT](LICENSE)
