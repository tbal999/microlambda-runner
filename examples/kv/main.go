// kv is a tiny key-value store for microlambda. Anyone can read; writing
// needs the WRITE_KEY secret, sent as the X-Write-Key header.
//
//	GET  /                                  how many keys, and their names
//	GET  /?key=greeting                     one value
//	POST / {"key": "greeting", "value": "hi"}           set (with X-Write-Key)
//	POST / {"key": "greeting", "delete": true}          delete (with X-Write-Key)
//
// Values live in $STATE_DIRECTORY/kv.json, the function's own disk, so they
// outlast the function stopping when it's idle and redeploys.
package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"

	runner "github.com/tbal999/microlambda-runner"
)

const (
	maxKeys  = 1000
	maxValue = 4096
)

var keyRE = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

type store struct {
	mu   sync.Mutex
	path string
}

func (s *store) load() (map[string]string, error) {
	m := map[string]string{}
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	return m, json.Unmarshal(b, &m)
}

// save writes the whole map to a new file and renames it over the old one,
// so a crash mid-write never leaves half a file.
func (s *store) save(m map[string]string) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp := s.path + ".new"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

type KV struct{ s *store }

func fail(msg string) (*runner.ExecuteResponse, error) {
	return &runner.ExecuteResponse{Message: msg}, nil
}

func (kv KV) Execute(_ context.Context, req *runner.ExecuteRequest) (*runner.ExecuteResponse, error) {
	kv.s.mu.Lock()
	defer kv.s.mu.Unlock()
	m, err := kv.s.load()
	if err != nil {
		return nil, err
	}

	if req.Method == "GET" {
		key, ok := req.Parameters["key"]
		if !ok {
			keys := make([]string, 0, len(m))
			for k := range m {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			return &runner.ExecuteResponse{Success: true, Output: map[string]any{"count": len(keys), "keys": keys}}, nil
		}
		v, ok := m[key]
		if !ok {
			return fail("no key called " + key)
		}
		return &runner.ExecuteResponse{Success: true, Output: map[string]string{"key": key, "value": v}}, nil
	}

	want := os.Getenv("WRITE_KEY")
	if want == "" {
		return fail("writing is off: set the function's WRITE_KEY secret")
	}
	got := req.Header.Get("X-Write-Key")
	if subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
		return fail("send the write key as the X-Write-Key header")
	}
	var in struct {
		Key    string  `json:"key"`
		Value  *string `json:"value"`
		Delete bool    `json:"delete"`
	}
	if err := req.Decode(&in); err != nil {
		return fail(`send JSON like {"key": "greeting", "value": "hi"}`)
	}
	if !keyRE.MatchString(in.Key) {
		return fail("a key is 1-64 letters, digits, _, . or -")
	}
	switch {
	case in.Delete:
		if _, ok := m[in.Key]; !ok {
			return fail("no key called " + in.Key)
		}
		delete(m, in.Key)
	case in.Value == nil:
		return fail(`send a "value", or "delete": true`)
	case len(*in.Value) > maxValue:
		return fail("a value can be up to 4096 bytes")
	default:
		if _, ok := m[in.Key]; !ok && len(m) >= maxKeys {
			return fail("the store is full (1000 keys)")
		}
		m[in.Key] = *in.Value
	}
	if err := kv.s.save(m); err != nil {
		return nil, err
	}
	return &runner.ExecuteResponse{Success: true, Output: map[string]any{"key": in.Key, "deleted": in.Delete, "count": len(m)}}, nil
}

func main() {
	dir := os.Getenv("STATE_DIRECTORY") // set by microlambda; "." when run locally
	if dir == "" {
		dir = "."
	}
	runner.Serve(KV{s: &store{path: filepath.Join(dir, "kv.json")}})
}
