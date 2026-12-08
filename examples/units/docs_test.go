package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	runner "github.com/tbal999/microlambda-runner"
)

// The spec and the page are served next to Execute, and the spec says where
// the function lives on microlambda.
func TestDocs(t *testing.T) {
	srv := httptest.NewServer(runner.Handler(Fn{}, 5*time.Second))
	defer srv.Close()

	res, err := http.Get(srv.URL + "/swagger.json")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Swagger  string                    `json:"swagger"`
		Host     string                    `json:"host"`
		BasePath string                    `json:"basePath"`
		Paths    map[string]map[string]any `json:"paths"`
	}
	if err := json.NewDecoder(res.Body).Decode(&spec); err != nil {
		t.Fatalf("swagger.json: %v", err)
	}
	res.Body.Close()
	if spec.Swagger != "2.0" || spec.Host != "lite.fern91.com" || spec.BasePath != "/fn/units" {
		t.Errorf("spec is %s at %s%s", spec.Swagger, spec.Host, spec.BasePath)
	}
	for _, m := range []string{"get", "post"} {
		if spec.Paths["/"][m] == nil {
			t.Errorf("spec has no %s /", m)
		}
	}

	res, err = http.Get(srv.URL + "/swagger")
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(res.Header.Get("Content-Type"), "text/html") || !strings.Contains(string(page), `url: "swagger.json"`) {
		t.Errorf("/swagger is %q, %d bytes", res.Header.Get("Content-Type"), len(page))
	}

	// Execute still answers on /.
	res, err = http.Get(srv.URL + "/?from=km&to=m&value=5")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(body), `"result":5000`) {
		t.Errorf("convert answered %s", body)
	}
}
