package netboxapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// CustomField is the part of a NetBox custom field definition that is needed to send, read and filter
// by its values.
type CustomField struct {
	Name string
	// Type is the type of the field, for example "multiselect".
	Type string
	// ObjectTypes are the object types that have the field, for example "dcim.site".
	ObjectTypes []string
	// FilterLogic is "disabled" when NetBox has no filter for the field.
	FilterLogic string
}

// customFieldDef is a custom field definition as the API returns it.
type customFieldDef struct {
	Name string `json:"name"`
	Type struct {
		Value string `json:"value"`
	} `json:"type"`
	ObjectTypes []string `json:"object_types"`
	FilterLogic struct {
		Value string `json:"value"`
	} `json:"filter_logic"`
}

// CustomFields returns the definitions of the custom fields by name. The result is cached; it is read
// again when a name that is not cached is asked for, so fields created earlier in the same run are
// found. A name that is not in the result does not exist.
func (c *Client) CustomFields(ctx context.Context, names []string) (map[string]CustomField, error) {
	c.cfMu.Lock()
	defer c.cfMu.Unlock()
	return c.customFields(ctx, names)
}

// customFields does the work of CustomFields. The caller holds cfMu.
func (c *Client) customFields(ctx context.Context, names []string) (map[string]CustomField, error) {
	missing := c.cfDefs == nil
	for _, n := range names {
		if _, ok := c.cfDefs[n]; !ok {
			missing = true
		}
	}
	if missing {
		defs, err := List[customFieldDef](ctx, c, customFieldsPath, url.Values{"limit": {"1000"}})
		if err != nil {
			if isForbidden(err) {
				return nil, fmt.Errorf("the API token may not view custom fields. The provider reads their definitions to send the values of custom_fields with the right type, so give the token the view permission on \"Extras > Custom field\": %w", err)
			}
			return nil, fmt.Errorf("reading the custom field definitions: %w", err)
		}
		c.cfDefs = make(map[string]CustomField, len(defs))
		for _, d := range defs {
			c.cfDefs[d.Name] = CustomField{Name: d.Name, Type: d.Type.Value, ObjectTypes: d.ObjectTypes, FilterLogic: d.FilterLogic.Value}
		}
	}
	return c.cfDefs, nil
}

// customFieldsPath is the collection that holds the custom field definitions.
const customFieldsPath = "extras/custom-fields/"

func isForbidden(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusForbidden
}

// CustomFieldTypes returns the types of the named custom fields, to read their values. A token that may not view custom fields can still
// read objects: the result is then empty, and so is the type of a field that NetBox does not list.
func (c *Client) CustomFieldTypes(ctx context.Context, names []string) (map[string]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	c.cfMu.Lock()
	defer c.cfMu.Unlock()
	if c.cfHidden {
		return nil, nil
	}
	ask := make([]string, 0, len(names))
	for _, n := range names {
		if !c.cfUnlisted[n] {
			ask = append(ask, n)
		}
	}
	defs, err := c.customFields(ctx, ask)
	if err != nil {
		if isForbidden(err) {
			c.cfHidden = true
			return nil, nil
		}
		return nil, err
	}
	out := make(map[string]string, len(names))
	for _, n := range names {
		d, ok := defs[n]
		if !ok {
			// not asked for again with every object that has it
			if c.cfUnlisted == nil {
				c.cfUnlisted = map[string]bool{}
			}
			c.cfUnlisted[n] = true
			continue
		}
		out[n] = d.Type
	}
	return out, nil
}

// forgetCustomFields drops the cached definitions after a request that changed one. A field that is
// replaced in a run can come back with another type under the same name.
func (c *Client) forgetCustomFields(method, rawURL string) {
	if method == http.MethodGet || !strings.Contains(rawURL, "/"+customFieldsPath) {
		return
	}
	c.cfMu.Lock()
	c.cfDefs, c.cfUnlisted = nil, nil
	c.cfMu.Unlock()
}

// encodeBody marshals a request body. When the body has custom_fields whose
// values are strings (the provider keeps them as map(string)), they are
// converted to the JSON type NetBox expects for each field.
func (c *Client) encodeBody(ctx context.Context, method, rawURL string, body any) ([]byte, error) {
	buf, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	if method != http.MethodPost && method != http.MethodPut && method != http.MethodPatch {
		return buf, nil
	}
	// Most bodies have no custom fields. They are sent as they are, without taking them apart.
	if strings.Contains(rawURL, "/"+customFieldsPath) || !bytes.Contains(buf, []byte(`"custom_fields"`)) {
		return buf, nil
	}

	// A list of objects, as sent when NetBox allocates addresses, is converted object by object.
	var list []json.RawMessage
	if json.Unmarshal(buf, &list) == nil {
		for i, raw := range list {
			converted, err := c.convertCustomFields(ctx, raw)
			if err != nil {
				return nil, err
			}
			list[i] = converted
		}
		return json.Marshal(list)
	}
	return c.convertCustomFields(ctx, buf)
}

// convertCustomFields turns the custom field values of one JSON object into the types NetBox expects.
func (c *Client) convertCustomFields(ctx context.Context, buf []byte) ([]byte, error) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(buf, &obj) != nil {
		return buf, nil
	}
	rawCF, ok := obj["custom_fields"]
	if !ok {
		return buf, nil
	}
	var cf map[string]any
	if json.Unmarshal(rawCF, &cf) != nil || len(cf) == 0 {
		return buf, nil
	}
	names := make([]string, 0, len(cf))
	needTypes := false
	for k, v := range cf {
		names = append(names, k)
		if _, isString := v.(string); isString {
			needTypes = true
		}
	}
	if !needTypes {
		return buf, nil
	}
	defs, err := c.CustomFields(ctx, names)
	if err != nil {
		return nil, err
	}
	for k, v := range cf {
		if s, isString := v.(string); isString {
			cf[k] = TypedCustomFieldValue(defs[k].Type, s)
		}
	}
	newCF, err := json.Marshal(cf)
	if err != nil {
		return nil, err
	}
	obj["custom_fields"] = newCF
	return json.Marshal(obj)
}

// TypedCustomFieldValue converts the string form of a custom field value to
// the JSON value NetBox expects for the given custom field type. An empty
// string clears the field. A value that cannot be converted is returned as
// is, so NetBox reports the problem.
func TypedCustomFieldValue(fieldType, s string) any {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil
	}
	switch fieldType {
	case "integer":
		if i, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
			return i
		}
		// NetBox has no limit on the size of a whole number
		if i, ok := new(big.Int).SetString(trimmed, 10); ok {
			return json.Number(i.String())
		}
	case "decimal":
		if f, err := strconv.ParseFloat(trimmed, 64); err == nil && !math.IsInf(f, 0) && !math.IsNaN(f) {
			if json.Valid([]byte(trimmed)) {
				return json.Number(trimmed)
			}
			// a number JSON does not know in this form, such as .5 or +1.5
			return json.Number(strconv.FormatFloat(f, 'f', -1, 64))
		}
	case "boolean":
		if b, err := strconv.ParseBool(trimmed); err == nil {
			return b
		}
	case "json":
		if json.Valid([]byte(trimmed)) {
			return json.RawMessage(trimmed)
		}
	case "select":
		var choice struct {
			Value *string `json:"value"`
			Label *string `json:"label"`
		}
		if strings.HasPrefix(trimmed, "{") && json.Unmarshal([]byte(trimmed), &choice) == nil && choice.Value != nil {
			return *choice.Value
		}
	case "multiselect":
		if l, ok := listValue(trimmed, func(m map[string]any) (any, bool) {
			v, ok := m["value"].(string)
			return v, ok
		}); ok {
			// the values of choices are strings, also the ones that look like numbers
			for i, v := range l {
				switch v.(type) {
				case float64, bool:
					l[i] = fmt.Sprint(v)
				}
			}
			return l
		}
	case "object":
		if id, ok := objectID(trimmed); ok {
			return id
		}
	case "multiobject":
		if l, ok := listValue(trimmed, func(m map[string]any) (any, bool) {
			f, ok := m["id"].(float64)
			return int64(f), ok
		}); ok {
			ids := make([]any, len(l))
			for i, v := range l {
				if id, ok := toID(v); ok {
					ids[i] = id
				} else {
					return s
				}
			}
			return ids
		}
	}
	return s
}

// listValue parses a JSON list or a comma separated list. Elements that are
// objects are reduced with pick.
func listValue(s string, pick func(map[string]any) (any, bool)) ([]any, bool) {
	var raw []any
	if strings.HasPrefix(s, "[") {
		if json.Unmarshal([]byte(s), &raw) != nil {
			return nil, false
		}
	} else {
		for _, p := range strings.Split(s, ",") {
			raw = append(raw, strings.TrimSpace(p))
		}
	}
	out := make([]any, 0, len(raw))
	for _, e := range raw {
		if m, ok := e.(map[string]any); ok {
			v, ok := pick(m)
			if !ok {
				return nil, false
			}
			out = append(out, v)
			continue
		}
		out = append(out, e)
	}
	return out, true
}

func toID(v any) (int64, bool) {
	switch t := v.(type) {
	case int64:
		return t, true
	case float64:
		return int64(t), true
	case string:
		i, err := strconv.ParseInt(strings.TrimSpace(t), 10, 64)
		return i, err == nil
	}
	return 0, false
}

// objectID reads the id of an object reference: either a plain id or the
// nested object NetBox returns.
func objectID(s string) (int64, bool) {
	if strings.HasPrefix(s, "{") {
		var m map[string]any
		if json.Unmarshal([]byte(s), &m) != nil {
			return 0, false
		}
		return toID(m["id"])
	}
	return toID(s)
}
