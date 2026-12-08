package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	runner "github.com/tbal999/microlambda-runner"
)

func TestExecute(t *testing.T) {
	tests := []struct {
		name   string
		params map[string]string
		body   string
		ok     bool
		want   string // in the JSON of the output
	}{
		{"exact factor", q("from", "in", "to", "cm", "value", "1"), "", true, `"result":2.54`},
		{"no float noise", q("from", "c", "to", "f", "value", "37"), "", true, `"result":98.6}`},
		{"no float noise in kelvin", q("from", "f", "to", "k", "value", "-40"), "", true, `"result":233.15}`},
		{"fahrenheit offset", q("from", "f", "to", "c", "value", "212"), "", true, `"result":100}`},
		{"marathon", q("from", "mi", "to", "km", "value", "26.2"), "", true, `"result":42.1648128}`},
		{"case and spaces", q("from", " KM ", "to", "M", "value", "2"), "", true, `"result":2000}`},
		{"same unit, huge", q("from", "km", "to", "km", "value", "1e308"), "", true, `"result":1e+308}`},
		{"NaN", q("from", "km", "to", "m", "value", "NaN"), "", false, "not a finite number"},
		{"Inf", q("from", "km", "to", "m", "value", "-Inf"), "", false, "not a finite number"},
		{"overflow", q("from", "km", "to", "mm", "value", "1e308"), "", false, "too large"},
		{"not a number", q("from", "km", "to", "m", "value", "five"), "", false, "not a number"},
		{"unknown unit", q("from", "xx", "to", "m", "value", "1"), "", false, `unknown unit \"xx\"`},
		{"different categories", q("from", "km", "to", "kg", "value", "1"), "", false, "different things"},
		{"missing value", q("from", "km", "to", "m"), "", false, "missing required"},
		{"categories", nil, "", true, `"categories":["data","energy","length"`},
		{"a category", q("unit", "Length"), "", true, `"km":"kilometre"`},
		{"unknown category", q("category", "nope"), "", false, `unknown category \"nope\"`},
		{"body", nil, `{"from":"km","to":"m","value":5}`, true, `"result":5000}`},
		{"body with 0", nil, `{"from":"c","to":"f","value":0}`, true, `"result":32}`},
		{"body wins", q("from", "m", "to", "km", "value", "9"), `{"from":"km","to":"m","value":1}`, true, `"result":1000}`},
		{"body and query together", q("value", "3"), `{"from":"km","to":"m"}`, true, `"result":3000}`},
		{"body value as a string", nil, `{"from":"km","to":"m","value":"5"}`, false, `\"value\" in the body should be a number, not a JSON string`},
		{"body not JSON", nil, `from=km`, false, "not valid JSON"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := &runner.ExecuteRequest{Parameters: tt.params, Body: []byte(tt.body)}
			if req.Parameters == nil {
				req.Parameters = map[string]string{}
			}
			if tt.body == "" {
				req.Body = nil
			}
			res, err := Fn{}.Execute(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			out, err := json.Marshal(res)
			if err != nil {
				t.Fatalf("answer doesn't encode: %v", err)
			}
			if res.Success != tt.ok || !strings.Contains(string(out), tt.want) {
				t.Errorf("got %s\nwant success=%v and %s", out, tt.ok, tt.want)
			}
		})
	}
}

// q makes query parameters from pairs.
func q(kv ...string) map[string]string {
	m := map[string]string{}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return m
}
