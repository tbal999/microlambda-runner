# uptime: an always-on uptime monitor

A microlambda function that runs all the time. Every minute, its `Run` method
checks a list of URLs, without waiting for anyone to call it. Calling the
function's URL answers with the latest results:

```json
{"success": true, "output": {"every": "1m0s", "sites": [
  {"url": "https://example.com/", "uptime": "99.93%", "checks": 1440, "ups": 1439,
   "since": "2026-12-06T09:12:00Z",
   "last": {"at": "2026-12-07T09:11:00Z", "up": true, "status": 200, "ms": 112}}
]}}
```

`since` is when the site last went up or down. A redirect counts as up and
isn't followed, because following it could lead to a host that isn't allowed.
Each site's history is kept on the function's own disk
(`$STATE_DIRECTORY/uptime.json`), so it survives restarts and redeploys.

## What it shows

- **`Run(ctx) error`** (the SDK's `Worker`): the background loop. `Serve` calls
  it once, alongside the HTTP server. When the function stops, `ctx` is
  cancelled and `Run` returns.
- **`ALWAYS_ON=yes`** in `fn.conf`: the function starts at boot and never
  sleeps. Without it, the function stops after a few minutes without requests,
  and `Run` stops with it.
- **`EGRESS`** in `fn.conf`: the hosts it may connect to. A host that's missing
  fails with `egress denied: add the host to EGRESS in fn.conf`.
- **Secrets as settings**: `CHECK_URLS` and `CHECK_EVERY` are read with
  `os.Getenv`.
- **Sharing state**: `Run` and `Execute` run at the same time, so a mutex
  guards the results, and `Execute` answers with copies.

## Settings

Set these as the function's secrets, on its page in the console or through the
API. Both are optional.

| Secret | Default | |
|---|---|---|
| `CHECK_URLS` | `https://example.com/` | URLs to check, separated by spaces or commas |
| `CHECK_EVERY` | `1m` | How often, as a Go duration (at least `10s`) |

List every host from `CHECK_URLS` in `EGRESS` in `fn.conf`, for example
`EGRESS=example.com api.example.org`, or `*.example.com` for all of a domain's
subdomains. A new host waits for an admin's approval before the function goes
live with it.

## Running it locally

```bash
CHECK_URLS="https://example.com/ https://go.dev/" CHECK_EVERY=10s go run .
curl localhost:8080/
go test ./...
```

Locally there's no egress proxy, so every host is reachable, and the history
goes in `./uptime.json`.

## Deploying it

1. In the console, create a function called `uptime`.
2. Upload this folder as a `.zip` on the function's page, or deploy it from
   code:

   ```bash
   zip -qr - . -x '.git/*' | curl --fail-with-body -X PUT \
     -H "Authorization: Bearer $TOKEN" --data-binary @- \
     "https://console.lite.fern91.com/api/v1/functions/uptime/source?deploy=true&wait=50"
   ```

3. Optionally, set `CHECK_URLS` and `CHECK_EVERY` in its Secrets box. Setting
   one restarts the function, so the change takes effect straight away.

Each person can have one always-on function. To make room, redeploy your
other one with `ALWAYS_ON=no`.
