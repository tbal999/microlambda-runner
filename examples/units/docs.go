// Package main units, a unit converter
//
// Convert a value between units: temperature, length, mass, volume, speed,
// energy, time and data. Everything is computed locally; the function has no
// outbound network access.
//
// Ask with a query string (GET) or a JSON body (POST). Every answer is
// microlambda's envelope, {"success", "message", "output"}, with HTTP 200 even
// when success is false (an unknown unit, a value that isn't a number).
//
//	Schemes: https
//	Host: lite.fern91.com
//	BasePath: /fn/units
//	Version: 1.0.0
//
//	Consumes:
//	- application/json
//
//	Produces:
//	- application/json
//
// swagger:meta
package main

// swagger.json is generated from the swagger: comments in this file by
// go-swagger (https://goswagger.io), which isn't a dependency of the module:
//
//	go install github.com/go-swagger/go-swagger/cmd/swagger@latest   # once
//	go generate                                                       # after changing the API
//
// Commit swagger.json with the code: microlambda only runs go build, so the
// spec is embedded from the file as it is.
//go:generate swagger generate spec -o swagger.json --scan-models

import (
	_ "embed"
	"net/http"
)

var (
	//go:embed swagger.json
	swaggerJSON []byte

	//go:embed swagger.html
	swaggerHTML []byte
)

// Routes serves the API reference next to the function:
// /fn/units/swagger.json (the spec) and /fn/units/swagger (Swagger UI).
func (Fn) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /swagger.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Write(swaggerJSON)
	})
	mux.HandleFunc("GET /swagger", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(swaggerHTML)
	})
}

// swagger:route GET / units convertGet
//
// Convert a value, or list the units.
//
// - from, to and value: convert, answering output.converts.
// - unit or category: the units of that category.
// - nothing: the list of categories.
//
//	Responses:
//	  200: unitsResponse

// swagger:route POST / units convertPost
//
// Convert a value, sent as JSON.
//
// The same as from, to and value in the query string. A field in the body
// wins over the same one in the query string.
//
//	Responses:
//	  200: unitsResponse

// swagger:route GET /healthz service healthz
//
// Whether the function is up.
//
//	Responses:
//	  200: description: OK

// swagger:parameters convertGet
type convertQuery struct {
	// The unit to convert from, such as km, f or kwh.
	// in: query
	// example: km
	From string `json:"from"`

	// The unit to convert to, in the same category as from.
	// in: query
	// example: m
	To string `json:"to"`

	// The value to convert.
	// in: query
	// example: 5
	Value float64 `json:"value"`

	// A category to list the units of: temperature, length, mass, volume,
	// speed, energy, time or data.
	// in: query
	Unit string `json:"unit"`

	// The same as unit.
	// in: query
	Category string `json:"category"`
}

// swagger:parameters convertPost
type convertPostParams struct {
	// in: body
	// required: true
	Body convertRequest
}

// A conversion, sent as JSON.
type convertRequest struct {
	// The unit to convert from.
	// required: true
	// example: km
	From string `json:"from"`

	// The unit to convert to.
	// required: true
	// example: m
	To string `json:"to"`

	// The value to convert.
	// required: true
	// example: 5
	Value float64 `json:"value"`
}

// microlambda's envelope around what the function answers.
// swagger:response unitsResponse
type unitsResponse struct {
	// in: body
	Body struct {
		// Whether the call worked.
		Success bool `json:"success"`

		// Why it didn't, when success is false.
		Message string `json:"message,omitempty"`

		Output unitsOutput `json:"output"`
	}
}

// What the call answered. Which fields are present depends on the call.
type unitsOutput struct {
	Converts *convertResult `json:"converts,omitempty"`

	// Every category: no parameters were given.
	Categories []string `json:"categories,omitempty"`

	// A category's name: unit or category was given.
	Category string `json:"category,omitempty"`

	// Whether the category is temperature, which converts with an offset.
	IsTemp bool `json:"is_temperature,omitempty"`

	// The category's units, symbol to name, such as "km": "kilometre".
	Units map[string]string `json:"units,omitempty"`

	// What went wrong, when success is false.
	Error string `json:"error,omitempty"`
}
