# microlambda-runner

The Go SDK for [microlambda](https://console.lite.fern91.com/) functions: small Go programs, each served at its own URL, started on the first request and stopped when idle.

```bash
go get github.com/tbal999/microlambda-runner@latest
```

A function is a `main` package that implements `Execute` and calls `runner.Serve`:

```go
package main

import (
	"context"

	runner "github.com/tbal999/microlambda-runner"
)

type Fn struct{}

func (Fn) Execute(ctx context.Context, req *runner.ExecuteRequest) (*runner.ExecuteResponse, error) {
	name := req.Parameters["name"]
	if name == "" {
		name = "world"
	}
	return &runner.ExecuteResponse{Success: true, Output: map[string]string{"greeting": "hello, " + name}}, nil
}

func main() { runner.Serve(Fn{}) }
```

`go run .` serves it on `:8080` (or `$PORT`), so you can try it locally:

```bash
curl 'localhost:8080/?name=you'      # {"success":true,"output":{"greeting":"hello, you"}}
```

Return `(resp, nil)` when the function ran (HTTP 200, even with `Success: false`), and an error when it couldn't run at all (HTTP 500). The package documentation has the details.

Deploy it from the console, or from scripts and CI with the [API](https://console.lite.fern91.com/api). The SDK has no dependencies outside the standard library.

### Before you deploy

microlambda builds what you send with `go build` and nothing else: it doesn't fix imports or run your tests. Run these locally, or as steps in CI before the deploy:

```bash
go install golang.org/x/tools/cmd/goimports@latest   # once
goimports -w .      # add missing imports, remove unused ones, format
go vet ./...
go test ./...
```

The console's editor does run new functions' `.go` files through goimports when you save them, until the first deploy. It can only fix standard-library imports there, because it can't see your modules. Locally, goimports can see them all.

## Background work

A function that also does work of its own, outside of requests (a bot, a poller, a queue consumer, a timer), adds a `Run` method. `Serve` calls it once, alongside the HTTP server:

```go
func (f *Fn) Run(ctx context.Context) error {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil // the function is stopping: a deploy, fn stop, a shutdown
		case <-tick.C:
			f.check(ctx)
		}
	}
}
```

- Returning an error (or panicking) stops the function with an error, and microlambda starts it again a few seconds later.
- Returning `nil` ends the work, and the function keeps answering requests.
- `Execute` and `Run` run at the same time, so guard anything they share with a mutex.

On microlambda, set `ALWAYS_ON=yes` in the function's `fn.conf`. Without it the function sleeps after a few minutes without a request, and `Run` stops with it. Always-on functions start when the server boots, never sleep, and are restarted if they exit. Each person can have one always-on function.

[examples/uptime](examples/uptime) is a complete one: an uptime monitor that checks a list of URLs every minute.

## Paths of your own

`Execute` answers on `/` and `/execute`. A function that should also answer on other paths, such as an OpenAPI document at `/swagger.json`, a webhook or a page, adds a `Routes` method. It gets the same `http.ServeMux` the SDK uses, before serving starts:

```go
func (f *Fn) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /swagger.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write(spec)
	})
}
```

On microlambda, `https://<host>/fn/<name>/swagger.json` arrives as `/swagger.json`.

- **Reserved paths:** `/`, `/execute` and `/healthz` stay as they are. Registering a pattern that clashes with them panics when the function starts. A catch-all such as `"/"` doesn't clash: it gets every other path.
- **Your handlers write their own responses,** with no JSON envelope.
- **There's no `FN_TIMEOUT` on their context:** `r.Context()` ends when the client goes away.
- **Everything else is shared with `Execute`:** socket activation, going idle, the server's timeouts, and graceful shutdown.

[examples/units](examples/units) is a complete one: a unit converter that serves its own Swagger UI page and an OpenAPI document generated from comments in its code.

## Examples

- [examples/kv](examples/kv): a key-value store that keeps its data on the function's disk and takes writes only with a secret key, plus `deploy.sh`, which creates, configures and deploys it through the API.
- [examples/uptime](examples/uptime): an always-on uptime monitor. Its `Run` checks a list of URLs every minute without waiting for requests, keeps each site's history on the function's disk, and answers requests with the latest results. Shows `ALWAYS_ON=yes`, `EGRESS`, and secrets used as settings.
- [examples/units](examples/units): a unit converter with an API reference. Its `Routes` serves a Swagger UI page and a `swagger.json` that go-swagger generates from comments in the code, both embedded in the binary. Shows a JSON body as well as a query string.

## The old import path

Up to v0.1.1 the SDK was imported as `fern91.com/microlambda/runner`. Those versions still work, and microlambda still builds functions that use them, but new versions are only published here: change the import to `github.com/tbal999/microlambda-runner` and run `go mod tidy`.

## License

MIT: see [LICENSE](LICENSE).
