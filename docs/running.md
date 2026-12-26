# Running Who's Ahead

Who's Ahead is a PocketBase app, so it takes PocketBase's commands and flags. `whosahead serve` listens on `127.0.0.1:8090` and keeps its data in `pb_data`; `--http` and `--dir` change that. The Docker image listens on port 8080 and keeps its data in `/data`.

```bash
go build -o whosahead . && ./whosahead serve --http=0.0.0.0:8080 --dir=./data
```

## Behind a reverse proxy

The proxy has to let WebSocket upgrades through, and the server has to know how the proxy names the visitor. Two settings, both environment variables, tell it:

| Setting | Value |
|---|---|
| `LVT_TRUST_FORWARDED_HEADERS` | `true` behind a proxy that adds the visitor's address at the end of `X-Forwarded-For`. `false` when no proxy stands in front of the server |
| `CLIENT_IP_HEADER` | The header in which the host's proxy puts the visitor's address, such as `Fly-Client-IP` or `CF-Connecting-IP`. Set it only when the proxy overwrites that header on every request |

When neither is set, a board's links follow the proxy's `https`, but all visitors behind the proxy count as one for the limits below.

## Limits on new boards

A new board counts against three limits, so that no visitor and no network can fill the database:

| Counted together | At once | After that |
|---|---|---|
| One address, or one IPv6 /64 network | 10 | one every 6 minutes |
| One IPv6 /48 network | 50 | one every minute |
| All visitors | 1,000 | one every 5 seconds |

Someone with addresses in many networks can still use up the last limit. That stops new boards for a while, and existing boards keep working.

## The data

All boards are in the data folder, as SQLite files. Stop the server and copy the folder to back it up.

A server does not serve PocketBase's dashboard, because it signs in to the whole database. To look at the data, run the binary on a copy of the folder, on a machine that only you can reach:

```bash
./whosahead superuser upsert you@example.org a-long-password --dir=./copy
```

```bash
./whosahead serve --dev --dir=./copy
```

The dashboard is then at <http://127.0.0.1:8090/_/>.
