package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	runner "github.com/tbal999/microlambda-runner"
)

// category holds a group of units that share a common base.
// Each unit's toBase converts one unit into the base; fromBase converts the
// base back into one unit. Working in the base keeps the math symmetric.
type category struct {
	name   string
	units  map[string]unit
	isTemp bool // temperature needs an offset, not pure scaling
}

type unit struct {
	name     string
	toBase   float64 // value in this unit * toBase = base
	fromBase float64 // base * fromBase = value in this unit
}

var categories = map[string]*category{
	"temperature": {
		name:   "temperature",
		isTemp: true,
		units: map[string]unit{
			"c": {name: "celsius", toBase: 1, fromBase: 1},
			"k": {name: "kelvin", toBase: 1, fromBase: 1},
			"f": {name: "fahrenheit", toBase: 5.0 / 9.0, fromBase: 9.0 / 5.0},
		},
	},
	"length": {
		name: "length",
		units: map[string]unit{
			"m":   {name: "metre", toBase: 1, fromBase: 1},
			"mm":  {name: "millimetre", toBase: 0.001, fromBase: 1000},
			"cm":  {name: "centimetre", toBase: 0.01, fromBase: 100},
			"km":  {name: "kilometre", toBase: 1000, fromBase: 0.001},
			"in":  {name: "inch", toBase: 0.0254, fromBase: 1 / 0.0254},
			"ft":  {name: "foot", toBase: 0.3048, fromBase: 1 / 0.3048},
			"mi":  {name: "mile", toBase: 1609.344, fromBase: 1 / 1609.344},
			"nmi": {name: "nautical mile", toBase: 1852.0, fromBase: 1 / 1852.0},
			"yd":  {name: "yard", toBase: 0.9144, fromBase: 1 / 0.9144},
		},
	},
	"mass": {
		name: "mass",
		units: map[string]unit{
			"kg": {name: "kilogram", toBase: 1, fromBase: 1},
			"g":  {name: "gram", toBase: 0.001, fromBase: 1000},
			"mg": {name: "milligram", toBase: 1e-6, fromBase: 1e6},
			"lb": {name: "pound", toBase: 0.45359237, fromBase: 1 / 0.45359237},
			"oz": {name: "ounce", toBase: 0.028349523125, fromBase: 1 / 0.028349523125},
			"st": {name: "stone", toBase: 6.35029318, fromBase: 1 / 6.35029318},
		},
	},
	"volume": {
		name: "volume",
		units: map[string]unit{
			"l":     {name: "litre", toBase: 1, fromBase: 1},
			"ml":    {name: "millilitre", toBase: 0.001, fromBase: 1000},
			"gal":   {name: "US gallon", toBase: 3.785411784, fromBase: 1 / 3.785411784},
			"fl_oz": {name: "US fluid ounce", toBase: 0.0295735295625, fromBase: 1 / 0.0295735295625},
		},
	},
	"speed": {
		name: "speed",
		units: map[string]unit{
			"m/s":  {name: "metre per second", toBase: 1, fromBase: 1},
			"km/h": {name: "kilometre per hour", toBase: 1000.0 / 3600.0, fromBase: 3600.0 / 1000.0},
			"mph":  {name: "mile per hour", toBase: 1609.344 / 3600.0, fromBase: 3600.0 / 1609.344},
		},
	},
	"energy": {
		name: "energy",
		units: map[string]unit{
			"j":    {name: "joule", toBase: 1, fromBase: 1},
			"kj":   {name: "kilojoule", toBase: 1000, fromBase: 0.001},
			"cal":  {name: "calorie (thermochemical)", toBase: 4.184, fromBase: 1 / 4.184},
			"kcal": {name: "kilocalorie", toBase: 4184, fromBase: 1.0 / 4184.0},
			"kwh":  {name: "kilowatt-hour", toBase: 3600000, fromBase: 1.0 / 3600000.0},
		},
	},
	"time": {
		name: "time",
		units: map[string]unit{
			"s":   {name: "second", toBase: 1, fromBase: 1},
			"min": {name: "minute", toBase: 60, fromBase: 1.0 / 60.0},
			"h":   {name: "hour", toBase: 3600, fromBase: 1.0 / 3600.0},
			"d":   {name: "day", toBase: 86400, fromBase: 1.0 / 86400.0},
			"w":   {name: "week", toBase: 604800, fromBase: 1.0 / 604800.0},
		},
	},
	"data": {
		name: "data",
		units: map[string]unit{
			"b":   {name: "byte", toBase: 1, fromBase: 1},
			"kb":  {name: "kilobyte (decimal)", toBase: 1000, fromBase: 0.001},
			"mb":  {name: "megabyte (decimal)", toBase: 1e6, fromBase: 1e-6},
			"gb":  {name: "gigabyte (decimal)", toBase: 1e9, fromBase: 1e-9},
			"tb":  {name: "terabyte (decimal)", toBase: 1e12, fromBase: 1e-12},
			"bit": {name: "bit", toBase: 0.125, fromBase: 8},
		},
	},
}

// A conversion: answered when from, to and value were given.
type convertResult struct {
	// The value converted.
	// example: 5
	Value float64 `json:"value"`

	// The unit converted from, lower-cased.
	// example: km
	From string `json:"from"`

	// The unit converted to, lower-cased.
	// example: m
	To string `json:"to"`

	// The value in the unit converted to, to 10 significant figures.
	// example: 5000
	Result float64 `json:"result"`
}

type categoryInfo struct {
	Category string            `json:"category"`
	IsTemp   bool              `json:"is_temperature"`
	Units    map[string]string `json:"units"`
}

type errorOut struct {
	Error string `json:"error"`
}

// convertBody is the JSON body form of a convert request. A field in the body
// wins over the same one in the query string.
type convertBody struct {
	From  string   `json:"from,omitempty"`
	To    string   `json:"to,omitempty"`
	Value *float64 `json:"value,omitempty"` // a pointer, so that 0 counts as given
}

// Fn is the plugin: Execute handles calls; Routes (docs.go) adds the API reference.
type Fn struct{}

func (Fn) Execute(ctx context.Context, req *runner.ExecuteRequest) (*runner.ExecuteResponse, error) {
	// A JSON body may carry the same fields as the query string. The SDK
	// doesn't merge the body into Parameters, so it's read here.
	from, to := req.Parameters["from"], req.Parameters["to"]
	valueStr := req.Parameters["value"]
	var bodyValue *float64
	if len(req.Body) > 0 {
		var b convertBody
		if err := req.Decode(&b); err != nil {
			return fail(bodyError(err)), nil
		}
		if b.From != "" {
			from = b.From
		}
		if b.To != "" {
			to = b.To
		}
		bodyValue = b.Value
	}

	// Nothing at all: list the categories.
	if len(req.Parameters) == 0 && len(req.Body) == 0 {
		return &runner.ExecuteResponse{
			Success: true,
			Output:  map[string]any{"categories": categoryNames()},
		}, nil
	}

	// ?unit=length or ?category=length: the units of a category.
	for _, key := range []string{"unit", "category"} {
		if name, ok := req.Parameters[key]; ok {
			info, ok := describeCategory(name)
			if !ok {
				return fail(fmt.Sprintf("unknown category %q: it's one of %s",
					name, strings.Join(categoryNames(), ", "))), nil
			}
			return &runner.ExecuteResponse{Success: true, Output: info}, nil
		}
	}

	// from, to and value: convert.
	if from == "" || to == "" || (valueStr == "" && bodyValue == nil) {
		return fail("missing required parameters: from, to, and value"), nil
	}
	var value float64
	if bodyValue != nil {
		value = *bodyValue
	} else {
		v, err := strconv.ParseFloat(valueStr, 64)
		if err != nil {
			return fail(fmt.Sprintf("value %q is not a number", valueStr)), nil
		}
		value = v
	}
	// ParseFloat accepts NaN and Inf, which JSON can't carry.
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return fail(fmt.Sprintf("value %v is not a finite number", value)), nil
	}

	res, err := convert(from, to, value)
	if err != nil {
		return fail(err.Error()), nil
	}
	return &runner.ExecuteResponse{
		Success: true,
		Output:  map[string]any{"converts": res},
	}, nil
}

// fail is an answer with success false and the reason in both message and
// output.error.
func fail(msg string) *runner.ExecuteResponse {
	return &runner.ExecuteResponse{Success: false, Message: msg, Output: errorOut{Error: msg}}
}

// bodyError says what's wrong with a body that didn't decode: a field of the
// wrong type, or not JSON at all.
func bodyError(err error) string {
	var te *json.UnmarshalTypeError
	if errors.As(err, &te) && te.Field != "" {
		want := te.Type.String()
		switch strings.TrimPrefix(want, "*") {
		case "float64":
			want = "number"
		case "string":
			want = "string"
		}
		return fmt.Sprintf("%q in the body should be a %s, not a JSON %s", te.Field, want, te.Value)
	}
	return "request body is not valid JSON"
}

// convert converts value from one unit to another. It fails if a unit is
// unknown, if the two are in different categories, or if the result is too
// large for a float64.
func convert(from, to string, value float64) (convertResult, error) {
	from = strings.ToLower(strings.TrimSpace(from))
	to = strings.ToLower(strings.TrimSpace(to))

	fromCat, toCat := categoryOfUnit(from), categoryOfUnit(to)
	switch {
	case fromCat == nil:
		return convertResult{}, fmt.Errorf("unknown unit %q", from)
	case toCat == nil:
		return convertResult{}, fmt.Errorf("unknown unit %q", to)
	case fromCat != toCat:
		return convertResult{}, fmt.Errorf("can't convert %s (%s) to %s (%s): they measure different things",
			from, fromCat.name, to, toCat.name)
	}

	var result float64
	if fromCat.isTemp {
		// Through celsius, so that the offsets are applied.
		result = celsiusTo(to, celsiusOf(from, value))
	} else {
		// The factor first, so a large value doesn't overflow on the way.
		result = value * (fromCat.units[from].toBase * fromCat.units[to].fromBase)
	}
	if math.IsInf(result, 0) || math.IsNaN(result) {
		return convertResult{}, fmt.Errorf("%v %s is too large to give in %s", value, from, to)
	}
	return convertResult{Value: value, From: from, To: to, Result: roundSigFigs(result, 10)}, nil
}

// categoryOfUnit is the category with unit u, or nil. No unit is in two.
func categoryOfUnit(u string) *category {
	for _, c := range categories {
		if _, ok := c.units[u]; ok {
			return c
		}
	}
	return nil
}

// celsiusOf converts a temperature in unit u to celsius.
func celsiusOf(u string, v float64) float64 {
	switch u {
	case "k":
		return v - 273.15
	case "f":
		return (v - 32) * 5.0 / 9.0
	default: // "c"
		return v
	}
}

// celsiusTo converts a celsius temperature to unit u.
func celsiusTo(u string, c float64) float64 {
	switch u {
	case "k":
		return c + 273.15
	case "f":
		return c*9.0/5.0 + 32
	default: // "c"
		return c
	}
}

// roundSigFigs rounds v to sig significant figures, which hides float noise
// such as 98.60000000000001. It goes through the decimal text, because
// scaling by a power of ten would bring the noise back.
func roundSigFigs(v float64, sig int) float64 {
	r, err := strconv.ParseFloat(strconv.FormatFloat(v, 'g', sig, 64), 64)
	if err != nil {
		return v
	}
	return r
}

// describeCategory is the units of a category, by name.
func describeCategory(name string) (categoryInfo, bool) {
	c, ok := categories[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return categoryInfo{}, false
	}
	units := make(map[string]string, len(c.units))
	for k, u := range c.units {
		units[k] = u.name
	}
	return categoryInfo{Category: c.name, IsTemp: c.isTemp, Units: units}, true
}

// categoryNames is every category's name, sorted.
func categoryNames() []string {
	names := make([]string, 0, len(categories))
	for name := range categories {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func main() {
	runner.Serve(Fn{})
}
