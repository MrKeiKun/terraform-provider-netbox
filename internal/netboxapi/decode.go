package netboxapi

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
)

// exactInt is the size up to which every whole number has an exact float64.
const exactInt = 1 << 53

// decode reads a response. Numbers of an object without a type of its own become float64, which is
// exact for everything NetBox has a field for. Custom fields can hold larger whole numbers, and those
// are kept as json.Number.
func decode(data []byte, out any) error {
	if err := json.Unmarshal(data, out); err != nil {
		return err
	}
	type custom struct {
		Fields json.RawMessage `json:"custom_fields"`
	}
	switch o := out.(type) {
	case *map[string]any:
		if hasLargeNumber((*o)["custom_fields"]) {
			var c custom
			if err := json.Unmarshal(data, &c); err != nil {
				return err
			}
			return exactNumbers(c.Fields, *o)
		}
	case *Page[map[string]any]:
		var raw struct {
			Results []custom `json:"results"`
		}
		for i, obj := range o.Results {
			if !hasLargeNumber(obj["custom_fields"]) {
				continue
			}
			if raw.Results == nil {
				if err := json.Unmarshal(data, &raw); err != nil {
					return err
				}
			}
			if err := exactNumbers(raw.Results[i].Fields, obj); err != nil {
				return err
			}
		}
	}
	return nil
}

// exactNumbers replaces the custom fields of an object by ones whose large whole numbers are exact.
func exactNumbers(raw json.RawMessage, obj map[string]any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var fields any
	if err := d.Decode(&fields); err != nil {
		return err
	}
	obj["custom_fields"] = smallNumbers(fields)
	return nil
}

// smallNumbers turns every number that a float64 holds exactly back into one.
func smallNumbers(v any) any {
	switch x := v.(type) {
	case json.Number:
		f, err := x.Float64()
		if err != nil || (math.Abs(f) >= exactInt && !strings.ContainsAny(x.String(), ".eE")) {
			return x
		}
		return f
	case map[string]any:
		for k, e := range x {
			x[k] = smallNumbers(e)
		}
	case []any:
		for i, e := range x {
			x[i] = smallNumbers(e)
		}
	}
	return v
}

func hasLargeNumber(v any) bool {
	switch x := v.(type) {
	case float64:
		return math.Abs(x) >= exactInt
	case map[string]any:
		for _, e := range x {
			if hasLargeNumber(e) {
				return true
			}
		}
	case []any:
		for _, e := range x {
			if hasLargeNumber(e) {
				return true
			}
		}
	}
	return false
}
