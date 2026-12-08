// Package runner turns a Go value with an Execute method into a small HTTP
// function ("microlambda").
//
// A function implements Plugin and calls Serve from main:
//
//	func main() { runner.Serve(&MyPlugin{}) }
//
// Serve answers GET or POST on "/" and "/execute" by calling Execute, and
// GET "/healthz" with "ok". It listens on $ADDR, or on ":$PORT", or on ":8080".
//
// Under systemd socket activation (fn deploys functions that way) it serves
// the socket systemd passes in instead, and exits once no request has come in
// for $FN_IDLE_TIMEOUT (a Go duration; "0" keeps it running). systemd starts
// it again on the next request.
//
// The contract:
//   - Return (resp, nil) when the function ran. The HTTP status is 200 and the
//     body is resp as JSON. Set resp.Success to false for a failure the caller
//     should handle (bad input, upstream said no); it is still a 200.
//   - Return a non-nil error when the function could not run at all. The HTTP
//     status is 500 and the body is {"success":false,"message":<error>}; any
//     resp returned with it is ignored.
//   - A panic in Execute is treated like a returned error.
//
// Each call gets a context that is cancelled when the client goes away or the
// timeout ($FN_TIMEOUT, a Go duration, default 30s) runs out. Pass it on to
// outgoing calls, e.g. with http.NewRequestWithContext.
//
// A function that also does work of its own, outside of requests (a bot, a
// poller, a queue consumer, a timer), implements Worker as well. Serve calls
// its Run alongside the HTTP server; see Worker. On microlambda that wants
// ALWAYS_ON=yes in fn.conf, or Run stops whenever the function goes idle.
//
// A function that answers on paths of its own as well (/swagger.json, a
// webhook) implements Router; see Router.
package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// MaxBodyBytes is the largest request body Serve accepts.
const MaxBodyBytes = 1 << 20

// Plugin is what a function implements.
type Plugin interface {
	Execute(ctx context.Context, req *ExecuteRequest) (*ExecuteResponse, error)
}

// Worker is what a function implements, as well as Plugin, to do work of its
// own outside of requests. Serve calls Run once, in its own goroutine, as it
// starts serving:
//   - ctx is cancelled when the function stops (a deploy, fn stop, a
//     shutdown, or going idle). Return soon after: about 5 seconds later the
//     process exits anyway.
//   - Returning an error, or panicking, stops the function with an error, so
//     on microlambda it starts again a few seconds later. Do that when the
//     work can't go on, e.g. a connection that won't come back.
//   - Returning nil ends the work but not the function: it keeps answering
//     requests.
//
// Execute and Run run concurrently, so guard any state they share.
type Worker interface {
	Run(ctx context.Context) error
}

// Router is what a function implements, as well as Plugin, to answer on paths
// of its own beside "/" and "/execute": an OpenAPI document at /swagger.json,
// a webhook, a page. Handler calls Routes once, with the mux that already
// holds the function's own routes:
//   - Register patterns the way http.ServeMux takes them, such as
//     "GET /swagger.json". On microlambda, a request to
//     https://<host>/fn/<name>/swagger.json arrives as /swagger.json.
//   - "/", "/execute" and "/healthz" are taken: a pattern that clashes with
//     them panics as the function starts. A catch-all such as "/" doesn't
//     clash, and those three still go where they always did.
//   - These handlers write their own responses: no JSON envelope, and no
//     $FN_TIMEOUT on their context (r.Context() ends when the client goes
//     away). They share the server's timeouts, count as requests for going
//     idle, and a panic in one ends only that request.
type Router interface {
	Routes(mux *http.ServeMux)
}

// ExecuteRequest is one call to the function.
type ExecuteRequest struct {
	// Method is "GET" or "POST".
	Method string
	// Parameters are the URL query parameters (the first value of each).
	Parameters map[string]string
	// Body is the raw request body; empty for GET.
	Body []byte
	// Header is the request's HTTP header.
	Header http.Header
}

// Decode unmarshals the JSON request body into v.
func (r *ExecuteRequest) Decode(v any) error {
	if len(r.Body) == 0 {
		return errors.New("empty request body")
	}
	return json.Unmarshal(r.Body, v)
}

// ExecuteResponse is the result of a call.
type ExecuteResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message,omitempty"`
	// Output is any JSON-encodable value.
	Output any `json:"output,omitempty"`
}

// Handler returns the http.Handler that Serve runs, for tests or for mounting
// a function inside another server.
func Handler(p Plugin, timeout time.Duration) http.Handler {
	mux := http.NewServeMux()
	exec := func(w http.ResponseWriter, r *http.Request) { handle(p, timeout, w, r) }
	mux.HandleFunc("GET /{$}", exec)
	mux.HandleFunc("POST /{$}", exec)
	mux.HandleFunc("GET /execute", exec)
	mux.HandleFunc("POST /execute", exec)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, "ok\n")
	})
	if r, ok := p.(Router); ok {
		r.Routes(mux)
	}
	return mux
}

func handle(p Plugin, timeout time.Duration, w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBodyBytes))
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, &ExecuteResponse{Message: "request body too large or unreadable"})
		return
	}
	params := make(map[string]string)
	for k, v := range r.URL.Query() {
		if len(v) > 0 {
			params[k] = v[0]
		}
	}
	req := &ExecuteRequest{Method: r.Method, Parameters: params, Body: body, Header: r.Header}

	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()

	resp, err := call(ctx, p, req)
	switch {
	case err != nil:
		log.Printf("execute failed: %v", err)
		writeJSON(w, http.StatusInternalServerError, &ExecuteResponse{Message: err.Error()})
	case resp == nil:
		writeJSON(w, http.StatusInternalServerError, &ExecuteResponse{Message: "function returned no response"})
	default:
		writeJSON(w, http.StatusOK, resp)
	}
}

func call(ctx context.Context, p Plugin, req *ExecuteRequest) (resp *ExecuteResponse, err error) {
	defer func() {
		if v := recover(); v != nil {
			resp, err = nil, fmt.Errorf("panic: %v", v)
		}
	}()
	return p.Execute(ctx, req)
}

// writeJSON encodes v before it writes anything, so a response that can't be
// encoded (Output holding NaN, a channel or a func) answers 500 with the reason,
// not an empty 200.
func writeJSON(w http.ResponseWriter, status int, v *ExecuteResponse) {
	b, err := json.Marshal(v)
	if err != nil {
		log.Printf("encoding response: %v", err)
		status = http.StatusInternalServerError
		b, _ = json.Marshal(&ExecuteResponse{Message: "function's response can't be encoded as JSON: " + err.Error()})
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if _, err := w.Write(append(b, '\n')); err != nil {
		log.Printf("writing response: %v", err)
	}
}

// Serve runs the function's HTTP server, and its Run if it is a Worker, until
// SIGINT or SIGTERM (or, under socket activation, until it has been idle for
// $FN_IDLE_TIMEOUT), then shuts down gracefully. It only returns by exiting
// the process: with status 1 if Run failed.
func Serve(p Plugin) {
	timeout, err := envDuration("FN_TIMEOUT", 30*time.Second, false)
	if err != nil {
		log.Fatal(err)
	}
	idle, err := envDuration("FN_IDLE_TIMEOUT", 0, true)
	if err != nil {
		log.Fatal(err)
	}
	l, activated, err := listen()
	if err != nil {
		log.Fatal(err)
	}
	if activated {
		log.Printf("serving the socket from systemd on %s", l.Addr())
	} else {
		// nothing would start us again, so never exit for being idle
		idle = 0
		log.Printf("listening on %s", l.Addr())
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var workErr <-chan error
	var workDone <-chan struct{}
	wctx, wcancel := context.WithCancel(ctx)
	if w, ok := p.(Worker); ok {
		if idle > 0 {
			log.Printf("Run stops whenever this function goes idle (after %v without a request); "+
				"set ALWAYS_ON=yes in fn.conf to keep it running", idle)
		}
		workErr, workDone = startWorker(wctx, w)
	}
	err = serve(ctx, l, Handler(p, timeout), timeout, idle, workErr)
	wcancel()
	if workDone != nil {
		select {
		case <-workDone:
		case <-time.After(5 * time.Second):
			log.Printf("Run didn't return within 5s of its context being cancelled")
		}
	}
	if err != nil {
		log.Fatal(err)
	}
	os.Exit(0)
}

// startWorker calls w.Run in a goroutine. A failure is sent on errc unless
// ctx was already cancelled (then the function is stopping anyway); done is
// closed when Run returns.
func startWorker(ctx context.Context, w Worker) (errc <-chan error, done <-chan struct{}) {
	ec := make(chan error, 1)
	dc := make(chan struct{})
	go func() {
		defer close(dc)
		err := runWorker(ctx, w)
		switch {
		case ctx.Err() != nil:
		case err != nil:
			ec <- err
		default:
			log.Printf("Run returned; still serving requests")
		}
	}()
	return ec, dc
}

func runWorker(ctx context.Context, w Worker) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("panic: %v", v)
		}
	}()
	return w.Run(ctx)
}

// envDuration reads a Go duration such as "30s" from the environment.
func envDuration(name string, def time.Duration, zeroOK bool) (time.Duration, error) {
	s := os.Getenv(name)
	if s == "" {
		return def, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 || (d == 0 && !zeroOK) {
		return 0, fmt.Errorf("%s=%q: want a positive Go duration such as 30s", name, s)
	}
	return d, nil
}

// listenFDsStart is the first file descriptor systemd passes (SD_LISTEN_FDS_START).
var listenFDsStart = 3

// listen returns the socket systemd passed in (activated is true), or a new
// listener on $ADDR, ":$PORT" or ":8080".
func listen() (l net.Listener, activated bool, err error) {
	if pid, _ := strconv.Atoi(os.Getenv("LISTEN_PID")); pid != 0 && pid == os.Getpid() {
		n, _ := strconv.Atoi(os.Getenv("LISTEN_FDS"))
		// child processes must not think the sockets are theirs
		os.Unsetenv("LISTEN_PID")
		os.Unsetenv("LISTEN_FDS")
		os.Unsetenv("LISTEN_FDNAMES")
		if n != 1 {
			return nil, false, fmt.Errorf("systemd passed %d sockets; a function takes exactly 1", n)
		}
		f := os.NewFile(uintptr(listenFDsStart), "systemd-socket")
		defer f.Close()
		l, err := net.FileListener(f)
		if err != nil {
			return nil, false, fmt.Errorf("using the socket from systemd: %w", err)
		}
		return l, true, nil
	}
	addr := os.Getenv("ADDR")
	if addr == "" {
		port := os.Getenv("PORT")
		if port == "" {
			port = "8080"
		}
		addr = ":" + port
	}
	l, err = net.Listen("tcp", addr)
	return l, false, err
}

// serve runs h on l until ctx is done, a Worker's Run fails (an error on
// workErr, which may be nil), or, if idle > 0, until no request has been in
// flight for idle. Then it shuts down gracefully.
func serve(ctx context.Context, l net.Listener, h http.Handler, timeout, idle time.Duration, workErr <-chan error) error {
	tracker := &idleTracker{last: time.Now()}
	srv := &http.Server{
		Handler:           tracker.wrap(h),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      timeout + 10*time.Second,
		IdleTimeout:       60 * time.Second,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(l) }()

	var idleC <-chan struct{}
	if idle > 0 {
		idleC = tracker.watch(ctx, idle)
	}
	var failed error
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	case <-idleC:
		log.Printf("no requests for %v; exiting until the next one", idle)
	case err := <-workErr:
		failed = fmt.Errorf("Run failed: %w", err)
		log.Printf("%v; stopping", failed)
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), timeout+10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	return failed
}

// idleTracker knows how many requests are in flight and when the last ended.
type idleTracker struct {
	mu     sync.Mutex
	active int
	last   time.Time
}

func (t *idleTracker) wrap(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.mu.Lock()
		t.active++
		t.mu.Unlock()
		defer func() {
			t.mu.Lock()
			t.active--
			t.last = time.Now()
			t.mu.Unlock()
		}()
		h.ServeHTTP(w, r)
	})
}

// idleFor is how long nothing has been in flight, as of now.
func (t *idleTracker) idleFor(now time.Time) time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.active > 0 {
		return 0
	}
	return now.Sub(t.last)
}

// watch closes the returned channel once the server has been idle for idle.
func (t *idleTracker) watch(ctx context.Context, idle time.Duration) <-chan struct{} {
	done := make(chan struct{})
	tick := min(max(idle/4, 10*time.Millisecond), time.Second)
	go func() {
		ticker := time.NewTicker(tick)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				if t.idleFor(now) >= idle {
					close(done)
					return
				}
			}
		}
	}()
	return done
}
