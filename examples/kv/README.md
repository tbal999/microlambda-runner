# kv: a key-value store

A small but complete microlambda function, and a script that deploys it through
the API the way CI would.

Anyone can read the store; writing needs the function's `WRITE_KEY` secret, sent
as the `X-Write-Key` header. Values are kept in `$STATE_DIRECTORY/kv.json`, the
function's own disk, so they survive it stopping when idle and redeploys.
Up to 1000 keys (1-64 letters, digits, `_`, `.` or `-`) and 4 KiB a value.

```bash
URL=https://lite.fern91.com/fn/kv/     # where your console says it's live
curl $URL                              # the keys
curl "$URL?key=greeting"               # one value
curl -H "X-Write-Key: $(cat .write-key)" -d '{"key": "greeting", "value": "hi"}' $URL
curl -H "X-Write-Key: $(cat .write-key)" -d '{"key": "greeting", "delete": true}' $URL
```

## Deploying it

1. Make an API token for all your functions on the console's **API tokens** page.
2. Run the script with it:

   ```bash
   MICROLAMBDA_TOKEN=mlt_... ./deploy.sh
   ```

   Or keep the token in `~/.config/microlambda/token` (`chmod 600`) and run `./deploy.sh`.

The script:

1. creates the function (`kv`, or `FUNCTION=...`) if it doesn't exist yet;
2. gives it a `WRITE_KEY` secret if it hasn't got one. It makes the key the first
   time and keeps it in `.write-key` (git-ignored); set `WRITE_KEY=...` to replace it.
   Secrets live on the server only: the console and API never show them again;
3. uploads `main.go`, `go.mod`, `go.sum` and `fn.conf`, deploys them and waits for the build.

Run it again after changing the code: it only uploads and redeploys.
`CONSOLE=https://...` points it at another microlambda console.

## Running it locally

```bash
WRITE_KEY=test go run .      # on :8080, keeping kv.json in this folder
```
