# units: a unit converter with an API reference

A microlambda function that converts a value between units: temperature,
length, mass, volume, speed, energy, time and data. Alongside it, it serves its
own API reference, generated from comments in the code:

- `https://lite.fern91.com/fn/units/swagger`: Swagger UI, where **Try it out**
  calls the function
- `https://lite.fern91.com/fn/units/swagger.json`: the OpenAPI (Swagger 2.0)
  document, for Postman, client generators and the like

Ask with a query string or a JSON body:

```bash
curl 'https://lite.fern91.com/fn/units/?from=km&to=m&value=5'
# {"success":true,"output":{"converts":{"value":5,"from":"km","to":"m","result":5000}}}

curl -X POST -d '{"from":"f","to":"c","value":212}' https://lite.fern91.com/fn/units/
# {"success":true,"output":{"converts":{"value":212,"from":"f","to":"c","result":100}}}

curl 'https://lite.fern91.com/fn/units/?unit=length'   # the units of a category
curl 'https://lite.fern91.com/fn/units/'               # the categories
```

## What it shows

- **`Routes(mux)`** (the SDK's `Router`): paths of the function's own, next to
  `Execute`. `GET /swagger.json` and `GET /swagger` are served from
  [docs.go](docs.go).
- **An API reference generated from the code** with
  [go-swagger](https://goswagger.io). The `swagger:` comments in `docs.go`
  describe the API:
  - `swagger:meta`: the title, and where the function lives (`Host`, `BasePath`)
  - `swagger:route`: each call
  - `swagger:parameters`: the query string and the JSON body
  - `swagger:response`: what comes back, in microlambda's envelope

  `go generate` turns them into `swagger.json`.
- **`//go:embed`**: `swagger.json` and the page, `swagger.html`, are built into
  the binary. The function needs no files at run time and no outbound network.
  Swagger UI's script and styles come from a CDN, but the visitor's browser
  fetches them, not the function. Their integrity hashes make the browser
  refuse anything but the exact files.
- **A JSON body as well as a query string**: `req.Decode` reads the body, and a
  field in it wins over the same one in the query string.

## Changing the API

go-swagger is a tool you install, not a dependency of the module, so
microlambda never has to build it:

```bash
go install github.com/go-swagger/go-swagger/cmd/swagger@latest   # once
go generate      # after changing a swagger: comment
go test ./...
```

Deploy `swagger.json` with the code. microlambda runs `go build` and nothing
else, so the spec is embedded from the file as it is.

If you deploy it under another name, change `BasePath` in `docs.go` to
`/fn/<name>` and run `go generate`. Otherwise **Try it out** calls the wrong
URL. On another server, change `Host` too.

## Running it locally

```bash
go run .
curl 'localhost:8080/?from=mi&to=km&value=26.2'
```

`localhost:8080/swagger` shows the reference. Its **Try it out** still calls
the deployed function at `Host` and `BasePath`, not your local copy.

## Deploying it

1. In the console, create a function called `units`.
2. Upload this folder as a `.zip` on the function's page, or deploy it from
   code:

   ```bash
   zip -qr - . -x '.git/*' | curl --fail-with-body -X PUT \
     -H "Authorization: Bearer $TOKEN" --data-binary @- \
     "https://console.lite.fern91.com/api/v1/functions/units/source?deploy=true&wait=50"
   ```
