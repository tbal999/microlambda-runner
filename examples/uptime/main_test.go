package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func serve(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s.URL + "/"
}

// report is what Execute answers, decoded.
func report(t *testing.T, m *Monitor) map[string]Site {
	t.Helper()
	resp, err := m.Execute(context.Background(), nil)
	if err != nil || !resp.Success {
		t.Fatalf("execute: %v %+v", err, resp)
	}
	b, _ := json.Marshal(resp.Output)
	var out struct {
		Sites []Site `json:"sites"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	sites := map[string]Site{}
	for _, s := range out.Sites {
		sites[s.URL] = s
	}
	return sites
}

func TestChecks(t *testing.T) {
	var failing atomic.Bool
	ok := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		if failing.Load() {
			http.Error(w, "oops", http.StatusInternalServerError)
		}
	})
	moved := serve(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://elsewhere.test/", http.StatusFound)
	})
	broken := serve(t, func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusServiceUnavailable) })
	denied := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "fn-egress: uptime may not connect to x:80: not in its EGRESS list", http.StatusForbidden)
	})
	m := newMonitor([]string{ok, moved, broken, denied}, time.Minute, filepath.Join(t.TempDir(), "u.json"))

	m.checkAll(context.Background())
	sites := report(t, m)
	if s := sites[ok]; !s.Last.Up || s.Last.Status != 200 || s.Checks != 1 || s.Ups != 1 {
		t.Errorf("ok: %+v", s)
	}
	if s := sites[moved]; !s.Last.Up || s.Last.Status != 302 {
		t.Errorf("a redirect should be up, and not followed: %+v", s)
	}
	if s := sites[broken]; s.Last.Up || s.Last.Error != "503 Service Unavailable" {
		t.Errorf("broken: %+v", s)
	}
	if s := sites[denied]; s.Last.Up || s.Last.Error != egressDenied || s.Last.Status != 0 {
		t.Errorf("refused by the egress proxy: %+v", s)
	}

	first := sites[ok].Since
	time.Sleep(5 * time.Millisecond)
	failing.Store(true)
	m.checkAll(context.Background())
	s := report(t, m)[ok]
	if s.Last.Up || s.Checks != 2 || s.Ups != 1 || !s.Since.After(first) {
		t.Errorf("going down: %+v", s)
	}
	resp, _ := m.Execute(context.Background(), nil)
	b, _ := json.Marshal(resp.Output)
	if !strings.Contains(string(b), `"uptime":"50.00%"`) || !strings.Contains(string(b), `"every":"1m0s"`) {
		t.Errorf("report: %s", b)
	}
}

func TestDownWhenUnreachable(t *testing.T) {
	s := httptest.NewServer(nil)
	url := s.URL + "/"
	s.Close()
	m := newMonitor([]string{url}, time.Minute, filepath.Join(t.TempDir(), "u.json"))
	m.checkAll(context.Background())
	if got := report(t, m)[url]; got.Last.Up || got.Last.Error == "" {
		t.Errorf("unreachable: %+v", got)
	}
}

func TestRunKeepsHistoryAcrossRestarts(t *testing.T) {
	url := serve(t, func(http.ResponseWriter, *http.Request) {})
	file := filepath.Join(t.TempDir(), "uptime.json")

	// run runs a monitor until it has made checks checks in all, then stops it
	run := func(checks int) *Monitor {
		m := newMonitor([]string{url}, 10*time.Millisecond, file)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- m.Run(ctx) }()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			m.mu.Lock()
			s := m.sites[url]
			enough := s != nil && s.Checks >= checks
			m.mu.Unlock()
			if enough {
				break
			}
		}
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("Run returned %v when stopped", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("Run didn't stop when its context was cancelled")
		}
		return m
	}

	first := report(t, run(3))[url]
	if first.Checks < 3 {
		t.Fatalf("Run made only %d checks at 10ms apart", first.Checks)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("no history on disk: %v", err)
	}
	// started afresh, it would count from 0 and be "up since" just now
	again := report(t, run(first.Checks+2))[url]
	if again.Checks < first.Checks+2 || !again.Since.Equal(first.Since) {
		t.Fatalf("the history didn't survive a restart: %+v, then %+v", first, again)
	}
}

func TestSettings(t *testing.T) {
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	urls, every, err := settings(env(nil))
	if err != nil || len(urls) != 1 || urls[0] != "https://example.com/" || every != time.Minute {
		t.Fatalf("defaults: %v %v %v", urls, every, err)
	}
	urls, every, err = settings(env(map[string]string{"CHECK_URLS": "https://a.test/, http://b.test/x  https://c.test", "CHECK_EVERY": "30s"}))
	if err != nil || strings.Join(urls, " ") != "https://a.test/ http://b.test/x https://c.test" || every != 30*time.Second {
		t.Fatalf("set: %v %v %v", urls, every, err)
	}
	for _, bad := range []map[string]string{{"CHECK_URLS": "a.test"}, {"CHECK_EVERY": "5s"}, {"CHECK_EVERY": "soon"}} {
		if _, _, err := settings(env(bad)); err == nil {
			t.Errorf("%v: accepted", bad)
		}
	}
}

func TestEgressDeniedOverHTTPS(t *testing.T) {
	// a stand-in for fn-egress refusing the tunnel, as it does for a host
	// that isn't in EGRESS
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			t.Errorf("the proxy got %s", r.Method)
		}
		http.Error(w, "fn-egress: uptime may not connect to "+r.Host+": not in its EGRESS list", http.StatusForbidden)
	}))
	t.Cleanup(proxy.Close)
	proxyURL, _ := url.Parse(proxy.URL)
	t.Setenv("HTTPS_PROXY", proxy.URL)

	m := newMonitor([]string{"https://not-allowed.test/"}, time.Minute, filepath.Join(t.TempDir(), "u.json"))
	m.client.Transport = &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	m.checkAll(context.Background())
	if s := report(t, m)["https://not-allowed.test/"]; s.Last.Up || s.Last.Error != egressDenied {
		t.Fatalf("got %+v", s)
	}
}
