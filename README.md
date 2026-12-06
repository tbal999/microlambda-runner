# fern91.com/microlambda/runner

The Go SDK for [microlambda](https://console.lite.fern91.com/) functions: small Go programs, each served at its own URL, started on the first request and stopped when idle.

```bash
go get fern91.com/microlambda/runner@latest
```

A function is a `main` package that implements `Execute` and calls `runner.Serve`:

```go
package main

import (
	"context"

	runner "fern91.com/microlambda/runner"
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

## License

MIT: see [LICENSE](LICENSE).
