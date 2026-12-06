// uptime is an always-on microlambda function: a small uptime monitor.
//
// Its Run checks a list of URLs every minute, without waiting for requests,
// and a request to the function answers with the latest results as JSON.
// Each site's history is kept on the function's own disk
// ($STATE_DIRECTORY/uptime.json), so it survives restarts and redeploys.
//
// Settings, as the function's secrets (on its page in the console, or through
// the API); both are optional:
//
//	CHECK_URLS   the URLs to check, separated by spaces or commas
//	             (default https://example.com/). Each host must be in
//	             EGRESS in fn.conf, or the check fails as "egress denied".
//	CHECK_EVERY  how often, as a Go duration (default 1m, at least 10s)
//
// fn.conf sets ALWAYS_ON=yes, so it starts at boot and never sleeps.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	runner "github.com/tbal999/microlambda-runner"
)

const egressDenied = "egress denied: add the host to EGRESS in fn.conf"

// Check is the result of fetching one URL once.
type Check struct {
	At     time.Time `json:"at"`
	Up     bool      `json:"up"`
	Status int       `json:"status,omitempty"`
	Error  string    `json:"error,omitempty"`
	Millis int64     `json:"ms"`
}

// Site is one URL's history.
type Site struct {
	URL    string    `json:"url"`
	Last   Check     `json:"last"`
	Since  time.Time `json:"since"` // when it last went up or down
	Checks int       `json:"checks"`
	Ups    int       `json:"ups"`
}

// Monitor checks its URLs every so often (Run) and reports on them (Execute).
// Run and Execute run at the same time, so mu guards sites.
type Monitor struct {
	urls   []string
	every  time.Duration
	file   string
	client *http.Client

	mu    sync.Mutex
	sites map[string]*Site
}

func newMonitor(urls []string, every time.Duration, file string) *Monitor {
	return &Monitor{
		urls: urls, every: every, file: file,
		client: &http.Client{
			// the default transport, so it goes through microlambda's egress
			// proxy (HTTPS_PROXY) like any Go HTTP client
			Timeout: 10 * time.Second,
			// a redirect counts as up: following it could lead to a host
			// that isn't in EGRESS
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		sites: map[string]*Site{},
	}
}

// Run checks every URL now, then every m.every, until the function stops.
func (m *Monitor) Run(ctx context.Context) error {
	m.load()
	tick := time.NewTicker(m.every)
	defer tick.Stop()
	for {
		m.checkAll(ctx)
		if err := m.save(); err != nil {
			log.Printf("saving %s: %v", m.file, err) // keep checking anyway
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

// checkAll checks every URL at once and records the results.
func (m *Monitor) checkAll(ctx context.Context) {
	results := make([]Check, len(m.urls))
	var wg sync.WaitGroup
	for i, u := range m.urls {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = m.check(ctx, u)
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return // stopping: these were cut short, not down
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, u := range m.urls {
		c := results[i]
		s := m.sites[u]
		if s == nil {
			s = &Site{URL: u, Since: c.At}
			m.sites[u] = s
		} else if s.Last.Up != c.Up {
			s.Since = c.At
			log.Printf("%s is %s", u, map[bool]string{true: "up", false: "DOWN: " + c.Error}[c.Up])
		}
		s.Last = c
		s.Checks++
		if c.Up {
			s.Ups++
		}
	}
}

func (m *Monitor) check(ctx context.Context, url string) Check {
	start := time.Now()
	c := Check{At: start.UTC()}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err == nil {
		req.Header.Set("User-Agent", "microlambda-uptime")
		var res *http.Response
		if res, err = m.client.Do(req); err == nil {
			head := make([]byte, len("fn-egress:"))
			n, _ := io.ReadFull(res.Body, head)
			io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
			res.Body.Close()
			c.Status = res.StatusCode
			c.Up = res.StatusCode < 400
			switch {
			case res.StatusCode == http.StatusForbidden && string(head[:n]) == "fn-egress:":
				c.Status, c.Error = 0, egressDenied // http://, refused by the proxy
			case !c.Up:
				c.Error = res.Status
			}
		}
	}
	if err != nil {
		c.Error = err.Error()
		// https://: the proxy refused the tunnel, and Go says just that
		if strings.HasSuffix(c.Error, ": Forbidden") && os.Getenv("HTTPS_PROXY") != "" {
			c.Error = egressDenied
		}
	}
	c.Millis = time.Since(start).Milliseconds()
	return c
}

// Execute answers any GET or POST with the latest results.
func (m *Monitor) Execute(context.Context, *runner.ExecuteRequest) (*runner.ExecuteResponse, error) {
	type report struct {
		Site
		Uptime string `json:"uptime"`
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []report{}
	for _, u := range m.urls {
		if s := m.sites[u]; s != nil {
			// a copy: the response is written after Execute returns, while
			// Run may be changing the site
			out = append(out, report{*s, fmt.Sprintf("%.2f%%", 100*float64(s.Ups)/float64(s.Checks))})
		}
	}
	return &runner.ExecuteResponse{Success: true, Output: map[string]any{
		"every": m.every.String(), "sites": out,
	}}, nil
}

// load reads the history kept on disk, for the URLs still checked.
func (m *Monitor) load() {
	b, err := os.ReadFile(m.file)
	if err != nil {
		return // the first run
	}
	var sites []*Site
	if err := json.Unmarshal(b, &sites); err != nil {
		log.Printf("%s: %v; starting afresh", m.file, err)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range sites {
		if slices.Contains(m.urls, s.URL) {
			m.sites[s.URL] = s
		}
	}
}

// save writes the history to disk: to a new file, then renamed over the old
// one, so a crash can't leave half a file.
func (m *Monitor) save() error {
	m.mu.Lock()
	sites := make([]*Site, 0, len(m.sites))
	for _, u := range m.urls {
		if s := m.sites[u]; s != nil {
			c := *s
			sites = append(sites, &c)
		}
	}
	m.mu.Unlock()
	b, err := json.MarshalIndent(sites, "", "  ")
	if err != nil {
		return err
	}
	tmp := m.file + ".new"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, m.file)
}

// settings reads CHECK_URLS and CHECK_EVERY.
func settings(getenv func(string) string) (urls []string, every time.Duration, err error) {
	urls = strings.FieldsFunc(getenv("CHECK_URLS"), func(r rune) bool { return r == ',' || r == ' ' || r == '\n' })
	if len(urls) == 0 {
		urls = []string{"https://example.com/"}
	}
	for _, u := range urls {
		if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
			return nil, 0, fmt.Errorf("CHECK_URLS: %q isn't an http:// or https:// URL", u)
		}
	}
	every = time.Minute
	if s := getenv("CHECK_EVERY"); s != "" {
		if every, err = time.ParseDuration(s); err != nil || every < 10*time.Second {
			return nil, 0, errors.New("CHECK_EVERY must be a Go duration of at least 10s, such as 30s or 5m")
		}
	}
	return urls, every, nil
}

func main() {
	urls, every, err := settings(os.Getenv)
	if err != nil {
		log.Fatal(err)
	}
	dir := os.Getenv("STATE_DIRECTORY") // the function's disk on microlambda
	if dir == "" {
		dir = "." // go run .
	}
	runner.Serve(newMonitor(urls, every, filepath.Join(dir, "uptime.json")))
}
