package runner

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

type pluginFunc func(context.Context, *ExecuteRequest) (*ExecuteResponse, error)

func (f pluginFunc) Execute(ctx context.Context, r *ExecuteRequest) (*ExecuteResponse, error) {
	return f(ctx, r)
}

func do(t *testing.T, p Plugin, method, target, body string) (int, ExecuteResponse) {
	t.Helper()
	srv := httptest.NewServer(Handler(p, time.Second))
	defer srv.Close()
	req, err := http.NewRequest(method, srv.URL+target, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out ExecuteResponse
	if res.Header.Get("Content-Type") == "application/json" {
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatalf("decoding response: %v", err)
		}
	}
	return res.StatusCode, out
}

func TestSuccessCarriesOutput(t *testing.T) {
	p := pluginFunc(func(_ context.Context, r *ExecuteRequest) (*ExecuteResponse, error) {
		var in struct{ Name string }
		if err := r.Decode(&in); err != nil {
			return &ExecuteResponse{Message: "bad json"}, nil
		}
		return &ExecuteResponse{Success: true, Output: map[string]string{"hello": in.Name, "q": r.Parameters["q"]}}, nil
	})
	for _, path := range []string{"/", "/execute"} {
		code, out := do(t, p, "POST", path+"?q=x", `{"name":"cat"}`)
		if code != 200 || !out.Success {
			t.Fatalf("%s: got %d %+v", path, code, out)
		}
		m := out.Output.(map[string]any)
		if m["hello"] != "cat" || m["q"] != "x" {
			t.Fatalf("%s: output %v", path, m)
		}
	}
}

func TestHandledFailureIs200(t *testing.T) {
	p := pluginFunc(func(context.Context, *ExecuteRequest) (*ExecuteResponse, error) {
		return &ExecuteResponse{Success: false, Message: "no cats today"}, nil
	})
	code, out := do(t, p, "GET", "/", "")
	if code != 200 || out.Success || out.Message != "no cats today" {
		t.Fatalf("got %d %+v", code, out)
	}
}

func TestErrorIs500AndIgnoresResp(t *testing.T) {
	p := pluginFunc(func(context.Context, *ExecuteRequest) (*ExecuteResponse, error) {
		return &ExecuteResponse{Success: true, Message: "ignored"}, errors.New("upstream down")
	})
	code, out := do(t, p, "GET", "/execute", "")
	if code != 500 || out.Success || out.Message != "upstream down" {
		t.Fatalf("got %d %+v", code, out)
	}
}

func TestNilResponseIs500(t *testing.T) {
	p := pluginFunc(func(context.Context, *ExecuteRequest) (*ExecuteResponse, error) { return nil, nil })
	if code, _ := do(t, p, "GET", "/", ""); code != 500 {
		t.Fatalf("got %d", code)
	}
}

func TestUnencodableOutputIs500(t *testing.T) {
	p := pluginFunc(func(context.Context, *ExecuteRequest) (*ExecuteResponse, error) {
		return &ExecuteResponse{Success: true, Output: math.NaN()}, nil
	})
	code, out := do(t, p, "GET", "/", "")
	if code != 500 || out.Success || !strings.Contains(out.Message, "can't be encoded as JSON") {
		t.Fatalf("got %d %+v", code, out)
	}
}

func TestPanicIs500(t *testing.T) {
	p := pluginFunc(func(context.Context, *ExecuteRequest) (*ExecuteResponse, error) { panic("boom") })
	code, out := do(t, p, "GET", "/", "")
	if code != 500 || !strings.Contains(out.Message, "boom") {
		t.Fatalf("got %d %+v", code, out)
	}
}

func TestTimeoutCancelsContext(t *testing.T) {
	p := pluginFunc(func(ctx context.Context, _ *ExecuteRequest) (*ExecuteResponse, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(5 * time.Second):
			return &ExecuteResponse{Success: true}, nil
		}
	})
	start := time.Now()
	code, out := do(t, p, "GET", "/", "")
	if code != 500 || !strings.Contains(out.Message, "deadline") || time.Since(start) > 3*time.Second {
		t.Fatalf("got %d %+v after %v", code, out, time.Since(start))
	}
}

func TestBodyTooLarge(t *testing.T) {
	called := false
	p := pluginFunc(func(context.Context, *ExecuteRequest) (*ExecuteResponse, error) {
		called = true
		return &ExecuteResponse{Success: true}, nil
	})
	code, _ := do(t, p, "POST", "/", strings.Repeat("x", MaxBodyBytes+1))
	if code != http.StatusRequestEntityTooLarge || called {
		t.Fatalf("got %d, called=%v", code, called)
	}
}

func TestHealthzAndUnknownPaths(t *testing.T) {
	p := pluginFunc(func(context.Context, *ExecuteRequest) (*ExecuteResponse, error) {
		t.Error("Execute should not run")
		return nil, nil
	})
	if code, _ := do(t, p, "GET", "/healthz", ""); code != 200 {
		t.Fatalf("healthz: %d", code)
	}
	if code, _ := do(t, p, "GET", "/other", ""); code != 404 {
		t.Fatalf("/other: %d", code)
	}
	if code, _ := do(t, p, "DELETE", "/", ""); code != 405 {
		t.Fatalf("DELETE: %d", code)
	}
}

// routerPlugin is a Plugin that's a Router too.
type routerPlugin struct {
	pluginFunc
	routes func(*http.ServeMux)
}

func (p routerPlugin) Routes(mux *http.ServeMux) { p.routes(mux) }

func get(t *testing.T, h http.Handler, method, target string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec.Code, rec.Body.String()
}

func TestRouterAddsRoutes(t *testing.T) {
	ran := 0
	p := routerPlugin{
		pluginFunc: func(context.Context, *ExecuteRequest) (*ExecuteResponse, error) {
			ran++
			return &ExecuteResponse{Success: true}, nil
		},
		routes: func(mux *http.ServeMux) {
			mux.HandleFunc("GET /swagger.json", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Write([]byte(`{"openapi":"3.0.0"}`))
			})
		},
	}
	h := Handler(p, time.Second)
	if code, body := get(t, h, "GET", "/swagger.json"); code != 200 || body != `{"openapi":"3.0.0"}` {
		t.Fatalf("/swagger.json: %d %q", code, body)
	}
	if code, _ := get(t, h, "GET", "/"); code != 200 || ran != 1 {
		t.Fatalf("/: %d, Execute ran %d times", code, ran)
	}
	if code, _ := get(t, h, "POST", "/execute"); code != 200 || ran != 2 {
		t.Fatalf("/execute: %d, Execute ran %d times", code, ran)
	}
	if code, body := get(t, h, "GET", "/healthz"); code != 200 || body != "ok\n" {
		t.Fatalf("/healthz: %d %q", code, body)
	}
	if code, _ := get(t, h, "GET", "/other"); code != 404 {
		t.Fatalf("/other: %d", code)
	}
	if code, _ := get(t, h, "POST", "/swagger.json"); code != 405 {
		t.Fatalf("POST /swagger.json: %d", code)
	}
}

// A catch-all of the function's own leaves "/", "/execute" and "/healthz" alone.
func TestRouterCatchAll(t *testing.T) {
	ran := false
	p := routerPlugin{
		pluginFunc: func(context.Context, *ExecuteRequest) (*ExecuteResponse, error) {
			ran = true
			return &ExecuteResponse{Success: true}, nil
		},
		routes: func(mux *http.ServeMux) {
			mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("mine")) })
		},
	}
	h := Handler(p, time.Second)
	if code, body := get(t, h, "GET", "/page/1"); code != 200 || body != "mine" {
		t.Fatalf("/page/1: %d %q", code, body)
	}
	if code, _ := get(t, h, "GET", "/"); code != 200 || !ran {
		t.Fatalf("/: %d, Execute ran: %v", code, ran)
	}
	if code, body := get(t, h, "GET", "/healthz"); code != 200 || body != "ok\n" {
		t.Fatalf("/healthz: %d %q", code, body)
	}
}

func TestRouterClashPanics(t *testing.T) {
	p := routerPlugin{
		pluginFunc: func(context.Context, *ExecuteRequest) (*ExecuteResponse, error) { return nil, nil },
		routes: func(mux *http.ServeMux) {
			mux.HandleFunc("GET /healthz", func(http.ResponseWriter, *http.Request) {})
		},
	}
	defer func() {
		if recover() == nil {
			t.Fatal("registering GET /healthz again should panic")
		}
	}()
	Handler(p, time.Second)
}

// startServe runs serve on a fresh local listener and returns its URL and a
// channel that receives serve's result.
func startServe(t *testing.T, ctx context.Context, h http.Handler, idle time.Duration) (string, <-chan error) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- serve(ctx, l, h, 5*time.Second, idle, nil) }()
	return "http://" + l.Addr().String(), done
}

func okHandler(delay time.Duration) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(delay)
		w.Write([]byte("ok"))
	})
}

func TestIdleExitAfterLastRequest(t *testing.T) {
	url, done := startServe(t, context.Background(), okHandler(0), 300*time.Millisecond)
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	last := time.Now()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
		if waited := time.Since(last); waited < 250*time.Millisecond {
			t.Fatalf("exited only %v after the last request", waited)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("didn't exit after being idle")
	}
}

func TestIdleWaitsForInFlightRequest(t *testing.T) {
	url, done := startServe(t, context.Background(), okHandler(800*time.Millisecond), 100*time.Millisecond)
	time.Sleep(50 * time.Millisecond) // the request starts before idle runs out
	res, err := http.Get(url)
	if err != nil {
		t.Fatalf("slow request was cut off: %v", err)
	}
	body := make([]byte, 2)
	res.Body.Read(body)
	res.Body.Close()
	if res.StatusCode != 200 || string(body) != "ok" {
		t.Fatalf("got %d %q", res.StatusCode, body)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("didn't exit after the slow request")
	}
}

func TestNoIdleTimeoutRunsUntilCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	_, done := startServe(t, ctx, okHandler(0), 0)
	select {
	case <-done:
		t.Fatal("exited without being cancelled")
	case <-time.After(400 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("didn't stop when cancelled")
	}
}

func TestListenUsesSystemdSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("socket activation is Linux-only")
	}
	orig, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer orig.Close()
	f, err := orig.(*net.TCPListener).File()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	defer func(n int) { listenFDsStart = n }(listenFDsStart)
	listenFDsStart = int(f.Fd())
	t.Setenv("LISTEN_PID", strconv.Itoa(os.Getpid()))
	t.Setenv("LISTEN_FDS", "1")

	l, activated, err := listen()
	if err != nil || !activated {
		t.Fatalf("activated=%v err=%v", activated, err)
	}
	defer l.Close()
	if l.Addr().String() != orig.Addr().String() {
		t.Fatalf("got %s, want %s", l.Addr(), orig.Addr())
	}
	if os.Getenv("LISTEN_PID") != "" || os.Getenv("LISTEN_FDS") != "" {
		t.Fatal("LISTEN_* left in the environment")
	}
}

func TestListenRejectsSeveralSockets(t *testing.T) {
	t.Setenv("LISTEN_PID", strconv.Itoa(os.Getpid()))
	t.Setenv("LISTEN_FDS", "2")
	if _, _, err := listen(); err == nil || !strings.Contains(err.Error(), "2 sockets") {
		t.Fatalf("err = %v", err)
	}
}

func TestListenIgnoresSocketsForAnotherProcess(t *testing.T) {
	t.Setenv("LISTEN_PID", strconv.Itoa(os.Getpid()+1))
	t.Setenv("LISTEN_FDS", "1")
	t.Setenv("ADDR", "127.0.0.1:0")
	l, activated, err := listen()
	if err != nil || activated {
		t.Fatalf("activated=%v err=%v", activated, err)
	}
	l.Close()
}

func TestEnvDuration(t *testing.T) {
	for _, c := range []struct {
		val    string
		zeroOK bool
		want   time.Duration
		bad    bool
	}{
		{"", false, 7 * time.Second, false},
		{"2m", false, 2 * time.Minute, false},
		{"0", true, 0, false},
		{"0", false, 0, true},
		{"-1s", true, 0, true},
		{"soon", true, 0, true},
	} {
		t.Setenv("X_DUR", c.val)
		got, err := envDuration("X_DUR", 7*time.Second, c.zeroOK)
		if (err != nil) != c.bad || (!c.bad && got != c.want) {
			t.Errorf("%q zeroOK=%v: got %v, %v", c.val, c.zeroOK, got, err)
		}
	}
}

type workerFunc func(context.Context) error

func (f workerFunc) Run(ctx context.Context) error { return f(ctx) }

// serveWithWorker runs serve with w's Run alongside, the way Serve does.
func serveWithWorker(t *testing.T, ctx context.Context, w Worker) (url string, done <-chan error, workDone <-chan struct{}) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	wctx, wcancel := context.WithCancel(ctx)
	workErr, workDone := startWorker(wctx, w)
	d := make(chan error, 1)
	go func() {
		err := serve(ctx, l, okHandler(0), 5*time.Second, 0, workErr)
		wcancel()
		d <- err
	}()
	return "http://" + l.Addr().String(), d, workDone
}

func TestWorkerFailureStopsServe(t *testing.T) {
	_, done, _ := serveWithWorker(t, context.Background(), workerFunc(func(context.Context) error {
		return errors.New("lost the connection")
	}))
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "Run failed: lost the connection") {
			t.Fatalf("got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a failed Run didn't stop the server")
	}
}

func TestWorkerPanicIsAFailure(t *testing.T) {
	_, done, _ := serveWithWorker(t, context.Background(), workerFunc(func(context.Context) error {
		panic("boom")
	}))
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "panic: boom") {
			t.Fatalf("got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a panicking Run didn't stop the server")
	}
}

func TestWorkerReturningNilKeepsServing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	url, done, workDone := serveWithWorker(t, ctx, workerFunc(func(context.Context) error { return nil }))
	<-workDone
	time.Sleep(100 * time.Millisecond)
	res, err := http.Get(url)
	if err != nil {
		t.Fatalf("stopped serving after Run returned nil: %v", err)
	}
	res.Body.Close()
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestWorkerIsCancelledOnStop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	url, done, workDone := serveWithWorker(t, ctx, workerFunc(func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		return ctx.Err() // an error, but the function is stopping anyway
	}))
	<-started
	res, err := http.Get(url) // requests are served while Run runs
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("stopping counted as a failure: %v", err)
	}
	select {
	case <-workDone:
	case <-time.After(3 * time.Second):
		t.Fatal("Run's context wasn't cancelled")
	}
}
