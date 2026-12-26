# Who's Ahead

A live scoreboard. One person keeps score on a phone, and every screen that has the link shows the change at once.

![A phone changes the score and a big screen follows: first a leaderboard, then a two-team game with a running clock](docs/demo.gif)

**Try it: [whosahead.fly.dev](https://whosahead.fly.dev)**. No account, no ads, nothing to install. The demo runs on one small machine that sleeps when nobody is using it, so the first page can take a moment.

It is built with [livetemplate](https://github.com/livetemplate/livetemplate), a Go library for server-rendered pages that update live, and [PocketBase](https://pocketbase.io), which stores the boards.

## Features

It keeps score for a quiz night, a school tournament or a hackathon, and needs nothing but a browser.

- **Leaderboard.** Up to 100 teams or players, ranked by score. Ties share a rank.
- **Two teams.** Two scores, a period, and a game clock that counts down or up.
- **Two links for each board.** The scorekeeper's link changes the score. The viewers' link only shows it, and comes with a QR code for a wall or a slide.
- **Undo.** The last 20 changes can be taken back.
- **Any screen.** The viewers' page fits a phone, a laptop or a projector. With JavaScript turned off it reloads every five seconds.
- **One binary.** The server is a single file with its data in a folder beside it.

## How it works

The server renders the pages, and sends each open page only what changed. The app has no JSON API and no front-end code for scores: a page is a Go template, a button is a Go method, and the database tells the pages when to update.

```mermaid
flowchart TD
    A["Scorekeeper taps +1"] --> B["Go method Inc"]
    B --> C["PocketBase saves the entry"]
    C --> D["livetemplate renders the board and finds what changed"]
    D --> E["Every open page gets the difference"]
```

**A page is a template.** The viewers' page, [`pages/b/{id}.tmpl`](<scoreboard/pages/b/{id}.tmpl>), is served at `/b/<board>`. This is its leaderboard:

```html
<ol id="entries">
    {{range .Live.entries}}
    <li data-key="{{.id}}" class="{{if eq .rank 1.0}}lead{{end}}">
        <span class="rank">{{.rank}}</span>
        <span class="name">{{.name}}</span>
        <span class="score">{{.score}}</span>
    </li>
    {{end}}
</ol>
```

**A query keeps it live.** `.Live.entries` is a query on PocketBase, named in [`scoreboard.go`](scoreboard/scoreboard.go). `{:id}` is the board in the page's address. When a matching record changes, every page that shows it updates:

```go
Live: lvtpb.Queries{
	"board":   lvtpb.Query("boards").Filter("id = {:id}").Required(),
	"entries": lvtpb.Query("entries").Filter("board = {:id}").Sort("-score,position"),
},
```

The queries come from [lvtpb](https://github.com/livetemplate/lvt/tree/main/lvtpb), the package that connects livetemplate to PocketBase.

**A button is a method.** On the scorekeeper's page, `+1` is an ordinary form button:

```html
<form method="POST" class="controls">
    <input type="hidden" name="id" value="{{.id}}">
    <button name="dec" class="quiet" aria-label="Minus one for {{.name}}">−1</button>
    <button name="inc" aria-label="Plus one for {{.name}}">+1</button>
</form>
```

Its name picks the method in [`scorekeeper.go`](scoreboard/scorekeeper.go), which checks the key in the page's address and saves the score:

```go
func (c *Scorekeeper) Inc(s lvtpb.State, ctx *livetemplate.Context) (lvtpb.State, error) {
	return c.score(s, ctx, 1)
}
```

Nothing in that method mentions the viewers, because saving the record is what updates them. The button also works as a plain form post in a browser without JavaScript.

**Only the difference is sent.** In the recording above, Greens scores a sixth point and takes the lead from Blues. This is the whole message that each viewer receives, 191 bytes:

```json
{"tree":{"1":[["u","hm73fjw294q6u4a",{"4":"6"}],["u","8xl9tzzwqfzx532",{"1":"","2":"2"}],["o",["hm73fjw294q6u4a","8xl9tzzwqfzx532","qql0k563r0cdep3"]]]},"meta":{"success":true,"errors":null}}
```

It says that Greens has 6 points, that Blues no longer leads and has rank 2, and what the new order is.

**A running clock sends nothing.** The server sends the time at which the clock started. Each page counts from there by itself, in the 26 lines of [`clock.js`](scoreboard/static/clock.js), and corrects for a device whose own clock is wrong. One more message arrives when the clock ends.

### Where to find things

[`scoreboard.go`](scoreboard/scoreboard.go) puts the parts together, so it is the file to read first.

| Files in `scoreboard/` | What they hold |
|---|---|
| `pages/`, `static/` | The templates, the stylesheet and `clock.js` |
| `scorekeeper.go` | The method behind each button |
| `leaderboard.go`, `match.go`, `clock.go` | The rules: ranks, teams and the game clock |
| `store.go`, `records.go`, `undo.go` | Boards as PocketBase records |
| `newboard.go`, `limiter.go`, `visitor.go` | Creating a board, and how often one visitor may |
| `guard.go` | Which addresses the server answers |

The database's tables are in [`migrations/`](migrations/1766600000_boards.go).

## Run it

With Go 1.27, this starts it at <http://127.0.0.1:8090>:

```bash
go build -o whosahead . && ./whosahead serve
```

With Docker, it is at <http://localhost:8080>:

```bash
docker build -t whosahead .
```

```bash
docker run -p 8080:8080 -v whosahead-data:/data -e LVT_TRUST_FORWARDED_HEADERS=false whosahead
```

[docs/running.md](docs/running.md) has the settings for a server behind a proxy, the backup, and PocketBase's dashboard.

## Deploy to Fly.io

The demo runs on Fly.io from this repository's [`fly.toml`](fly.toml): one shared CPU, 256 MB of memory and a 1 GB volume. The machine stops when nobody is connected. To run your own, pick a name and put it in `fly.toml` as `app`, then create the app and deploy it:

```bash
fly apps create your-scoreboard
```

```bash
fly deploy --ha=false
```

`--ha=false` keeps it to one machine, because the data is on one volume.

## One small server, a large audience

One CPU serves 10,000 open pages, and memory runs out first. [`load_test.go`](scoreboard/load_test.go) measured this on a laptop, with the server held to one CPU:

| Boards | Viewers of each | A change reaches the whole board | CPU used | Memory used |
|---|---|---|---|---|
| 1 | 1,000 | within 240 ms | 30% | 207 MB |
| 100 | 100 | in 92 ms at the median, within 1.1 s for 95 in 100 | 58% | 1 GB |

The single board changed its score every half second, and each of the 100 boards every 5 seconds.

## Limits

A board has no accounts behind it and lives on one machine, which has four consequences:

- **The scorekeeper's link is the key.** Whoever has it can change the score, and if you lose it you cannot get back to the controls.
- **Boards expire.** A board is deleted after 30 days without use.
- **New boards are limited** to 10 for each visitor, then one every six minutes, with [wider limits](docs/running.md#limits-on-new-boards) for a network and for all visitors together.
- **One server.** The data is on one machine, and the app is not built to be spread over several.

## Development

One command runs the unit tests and the browser tests:

```bash
go test ./...
```

The browser tests drive real Chrome: in Docker when Docker is running, otherwise a local Chrome. When one fails it prints each page's console, WebSocket messages and HTML, and the server's log.

| To do this | Run |
|---|---|
| Check a running server, such as a deployment | `WHOSAHEAD_URL=https://example.org go test -run TestSmoke ./scoreboard` |
| Load-test 100 boards with 100 viewers each | `ulimit -n 10240; WHOSAHEAD_LOAD_BOARDS=100 WHOSAHEAD_LOAD_VIEWERS=100 WHOSAHEAD_LOAD_INTERVAL=5s go test -run TestLoad -v ./scoreboard` |
| Get the client's new hashes after upgrading livetemplate | `go test -run TestClient ./scoreboard` |
| Record the picture at the top again | `scripts/record-demo.sh` |

## License

[MIT](LICENSE)
