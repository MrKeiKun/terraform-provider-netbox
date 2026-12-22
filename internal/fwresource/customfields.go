package fwresource

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/MrKeiKun/terraform-provider-netbox/internal/netboxapi"
	"github.com/MrKeiKun/terraform-provider-netbox/internal/providerstate"
)

// customFieldValueToString renders a custom field value as returned by the API into the string
// form used in the Terraform configuration:
//   - null becomes ""
//   - select values (value and label) become the value
//   - object references become the id
//   - lists of choices or references become a JSON list of values or ids
//   - numbers and booleans become their plain text form
//   - anything else (for example a JSON field) becomes compact JSON
func customFieldValueToString(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case json.Number:
		return v.String()
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case map[string]any:
		if s, ok := customFieldReference(v); ok {
			return s
		}
	case []any:
		reduced := make([]any, len(v))
		changed := false
		for i, e := range v {
			if m, ok := e.(map[string]any); ok {
				if s, ok := customFieldReference(m); ok {
					if _, isChoice := m["label"]; isChoice {
						reduced[i] = s
					} else if id, err := strconv.ParseInt(s, 10, 64); err == nil {
						reduced[i] = id
					} else {
						reduced[i] = s
					}
					changed = true
					continue
				}
			}
			reduced[i] = e
		}
		if changed {
			v = reduced
		}
		if b, err := json.Marshal(v); err == nil {
			return string(b)
		}
		return fmt.Sprintf("%v", v)
	}
	if b, err := json.Marshal(value); err == nil {
		return string(b)
	}
	return fmt.Sprintf("%v", value)
}

// customFieldReference recognises the objects NetBox returns for select choices (value and label)
// and object references (id, url, display). JSON custom fields that merely have similar keys are
// left alone.
func customFieldReference(m map[string]any) (string, bool) {
	if val, ok := m["value"].(string); ok && len(m) == 2 {
		if _, hasLabel := m["label"]; hasLabel {
			return val, true
		}
	}
	if id, ok := m["id"].(float64); ok {
		_, hasURL := m["url"]
		_, hasDisplay := m["display"]
		if hasURL || hasDisplay {
			return strconv.FormatInt(int64(id), 10), true
		}
	}
	return "", false
}

// typedCustomFieldToString is customFieldValueToString for a field whose type is known. A JSON field
// can hold anything, also something that looks like a choice or a reference, so it is always written
// as JSON. That includes a string, which gets its quotes.
func typedCustomFieldToString(fieldType string, value any) string {
	if fieldType == "json" && value != nil {
		if b, err := json.Marshal(value); err == nil {
			return string(b)
		}
	}
	return customFieldValueToString(value)
}

// customFieldsFromObject prepares the custom fields of an API response for the state. Every value
// is a string and fields that are not set are left out. The fields in only are always kept, in the
// way they are written there when that means the same. adoptAll keeps the other ones too. types has
// the type of each field; a field without one is handled by the shape of its value.
func customFieldsFromObject(cf any, fieldTypes, only map[string]string, adoptAll, keepMissing bool) map[string]string {
	cfm, _ := cf.(map[string]any)
	result := map[string]string{}
	for key, value := range cfm {
		s := typedCustomFieldToString(fieldTypes[key], value)
		if prior, managed := only[key]; managed {
			// keep the formatting of the configuration when the content is the same
			if customFieldValuesEqual(fieldTypes[key], prior, s) {
				s = prior
			}
			result[key] = s
			continue
		}
		if adoptAll && s != "" {
			result[key] = s
		}
	}
	if keepMissing {
		// fields NetBox no longer reports (for example, the field was deleted in the same run) keep their value
		for k, v := range only {
			if _, ok := result[k]; !ok {
				result[k] = v
			}
		}
	}
	return result
}

// customFieldMap makes the attribute value. A field that is null in prior is not managed, like one
// that is not written at all, but it has to stay in the map: Terraform compares the result with the
// plan.
func customFieldMap(fields map[string]string, prior attr.Value) types.Map {
	elems := make(map[string]attr.Value, len(fields))
	if m, ok := prior.(types.Map); ok {
		for k, e := range m.Elements() {
			if e.IsNull() {
				elems[k] = types.StringNull()
			}
		}
	}
	for k, v := range fields {
		elems[k] = types.StringValue(v)
	}
	m, _ := types.MapValue(types.StringType, elems)
	return m
}

// customFieldValuesEqual tells whether two values of a custom field mean the same to NetBox. Empty
// means unset. What counts depends on the type of the field: 1 and 1.0 are the same number, but not
// the same text. An empty type stands for a field whose type is not known, and is compared loosely.
func customFieldValuesEqual(fieldType, a, b string) bool {
	if a == b || strings.TrimSpace(a) == strings.TrimSpace(b) {
		return true
	}
	if fieldType == "" {
		return looseCustomFieldValuesEqual(a, b)
	}
	return canonicalCustomField(fieldType, a) == canonicalCustomField(fieldType, b)
}

// urlScheme matches the scheme an address starts with.
var urlScheme = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*:`)

// canonicalCustomField writes a value the one way that all values with the same meaning share. A
// value that does not fit the type is returned as it is.
func canonicalCustomField(fieldType, s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	switch fieldType {
	case "text", "longtext":
		// a form in the web interface sends line breaks as CR LF
		return strings.ReplaceAll(s, "\r\n", "\n")
	case "url":
		// NetBox adds the scheme when it is missing
		if !urlScheme.MatchString(s) {
			return "https://" + strings.TrimPrefix(s, "//")
		}
	case "date":
		if t, err := time.Parse("20060102", strings.ReplaceAll(s, "-", "")); err == nil {
			return t.Format(time.DateOnly)
		}
	case "datetime":
		return canonicalDateTime(s)
	case "json":
		return canonicalJSON(s)
	}
	switch v := netboxapi.TypedCustomFieldValue(fieldType, s).(type) {
	case string:
		return v
	case json.Number:
		return canonicalNumber(v)
	case []any:
		// a list of choices or references is a set
		items := make([]string, 0, len(v))
		for _, e := range v {
			items = append(items, fmt.Sprint(e))
		}
		sort.Strings(items)
		if items = slices.Compact(items); len(items) == 0 {
			return ""
		}
		b, _ := json.Marshal(items)
		return string(b)
	default:
		return fmt.Sprint(v)
	}
}

// dateTimeLayouts are the ways to write a date with a time that NetBox takes, without the time zone.
// Go accepts fractions of a second after the seconds by itself.
var dateTimeLayouts = []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02T15", "2006-01-02"}

// canonicalDateTime writes a time in UTC. NetBox keeps a time without a time zone as it is, so that
// is never the same as one with a time zone.
func canonicalDateTime(s string) string {
	t := s
	if len(t) > 10 && t[10] != 'T' {
		t = t[:10] + "T" + t[11:]
	}
	const micros = "2006-01-02T15:04:05.000000"
	for _, layout := range dateTimeLayouts {
		if v, err := time.Parse(layout, t); err == nil {
			return v.Truncate(time.Microsecond).Format(micros)
		}
		for _, zone := range []string{"Z07:00", "Z0700", "Z07"} {
			if v, err := time.Parse(layout+zone, t); err == nil {
				return v.UTC().Truncate(time.Microsecond).Format(micros) + "Z"
			}
		}
	}
	return s
}

// canonicalJSON writes a document without extra space and with sorted keys. The order of a list
// counts, and so does whether something is a number or text. Text that is not JSON stands for a JSON
// string, because that is how it is sent.
func canonicalJSON(s string) string {
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	var v any
	if !json.Valid([]byte(s)) || d.Decode(&v) != nil {
		v = s
	}
	if v == nil {
		// null is how NetBox stores a field that is not set
		return ""
	}
	b, _ := json.Marshal(canonicalNumbers(v))
	return string(b)
}

func canonicalNumbers(v any) any {
	switch x := v.(type) {
	case json.Number:
		return json.Number(canonicalNumber(x))
	case map[string]any:
		for k, e := range x {
			x[k] = canonicalNumbers(e)
		}
	case []any:
		for i, e := range x {
			x[i] = canonicalNumbers(e)
		}
	}
	return v
}

// canonicalNumber writes a number the same way whatever its form, so 1.50 is 1.5 and 1e3 is 1000.
// Whole numbers keep all their digits.
func canonicalNumber(n json.Number) string {
	if i, ok := new(big.Int).SetString(n.String(), 10); ok {
		return i.String()
	}
	f, err := n.Float64()
	if err != nil {
		return n.String()
	}
	if f == 0 {
		return "0"
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// looseCustomFieldValuesEqual compares two values of a field whose type is not known: JSON values are
// compared by content, so formatting differences are not drift.
func looseCustomFieldValuesEqual(a, b string) bool {
	var ja, jb any
	if json.Unmarshal([]byte(a), &ja) == nil && json.Unmarshal([]byte(b), &jb) == nil {
		return reflect.DeepEqual(normalizeCustomFieldJSON(ja), normalizeCustomFieldJSON(jb))
	}
	return false
}

// normalizeCustomFieldJSON makes lists of scalars comparable: the order does not matter and 1
// equals "1" (ids written as strings in the configuration come back from NetBox as numbers).
func normalizeCustomFieldJSON(v any) any {
	list, ok := v.([]any)
	if !ok {
		return v
	}
	out := make([]string, 0, len(list))
	for _, e := range list {
		switch e.(type) {
		case map[string]any, []any:
			return v
		}
		out = append(out, customFieldValueToString(e))
	}
	sort.Strings(out)
	return out
}

// jsonText returns the text of a value that is written as a JSON string, with its quotes.
func jsonText(fieldType, s string) (string, bool) {
	switch fieldType {
	case "text", "longtext", "url", "date", "datetime", "select":
		var text string
		if strings.HasPrefix(strings.TrimSpace(s), `"`) && json.Unmarshal([]byte(s), &text) == nil {
			return text, true
		}
	}
	return "", false
}

// CustomFieldDefault converts the default value of a custom field to the type that the field needs.
// Only by its type is the 5 of a number told from the 5 of a text, and NetBox refuses to create
// objects when the default does not fit. A text can also be written as a JSON string.
func CustomFieldDefault(fieldType, s string) any {
	if text, ok := jsonText(fieldType, s); ok {
		return text
	}
	return netboxapi.TypedCustomFieldValue(fieldType, s)
}

// CustomFieldDefaultState writes the default value NetBox returns as a string. The spelling in prior
// is kept when it means the same.
func CustomFieldDefaultState(fieldType string, value any, prior attr.Value) types.String {
	s := typedCustomFieldToString(fieldType, value)
	if p, ok := prior.(types.String); ok && !p.IsNull() && !p.IsUnknown() {
		if text, isJSON := jsonText(fieldType, p.ValueString()); (isJSON && text == s) || customFieldValuesEqual(fieldType, p.ValueString(), s) {
			return p
		}
	}
	return types.StringValue(s)
}

// customFieldTypes looks up the types of the custom fields of an object that was read. A field without
// a value needs no type, unless it is one of managed: its value is compared with the configuration.
func customFieldTypes(ctx context.Context, st *providerstate.State, obj map[string]any, managed map[string]string) (map[string]string, error) {
	cf, _ := obj["custom_fields"].(map[string]any)
	var names []string
	for name, v := range cf {
		if v != nil || strings.TrimSpace(managed[name]) != "" {
			names = append(names, name)
		}
	}
	if st == nil || st.Rest == nil || len(names) == 0 {
		return nil, nil
	}
	return st.Rest.CustomFieldTypes(ctx, names)
}

// customFieldStrings writes the custom fields of an object as strings, for the data sources that have
// them as a plain map attribute.
func customFieldStrings(obj map[string]any, fieldTypes map[string]string) {
	cf, ok := obj["custom_fields"].(map[string]any)
	if !ok {
		return
	}
	for name, v := range cf {
		if v != nil {
			cf[name] = typedCustomFieldToString(fieldTypes[name], v)
		}
	}
}

// customFieldQuery adds the custom fields to filter by to the query of a list of objects. NetBox
// ignores a filter it does not have and returns every object, so anything it would ignore is an
// error here.
func customFieldQuery(ctx context.Context, c *netboxapi.Client, path string, fields map[string]string, query url.Values) error {
	names := make([]string, 0, len(fields))
	for name, value := range fields {
		if strings.TrimSpace(value) != "" {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	sort.Strings(names)
	defs, err := c.CustomFields(ctx, names)
	if err != nil {
		return err
	}
	for _, name := range names {
		def, ok := defs[name]
		switch {
		case !ok:
			return fmt.Errorf("there is no custom field named %q", name)
		case !hasObjectType(def.ObjectTypes, path):
			return fmt.Errorf("the custom field %q does not apply to these objects, only to %s", name, strings.Join(def.ObjectTypes, ", "))
		case def.FilterLogic == "disabled":
			return fmt.Errorf("the custom field %q cannot be used as a filter, its filter logic is disabled in NetBox", name)
		case def.Type == "json":
			return fmt.Errorf("the custom field %q cannot be used as a filter, NetBox has no filter for JSON fields", name)
		}
		switch v := netboxapi.TypedCustomFieldValue(def.Type, fields[name]).(type) {
		case []any:
			for _, e := range v {
				query.Add("cf_"+name, fmt.Sprint(e))
			}
		case string:
			query.Set("cf_"+name, v)
		default:
			query.Set("cf_"+name, fmt.Sprint(v))
		}
	}
	return nil
}

// hasObjectType tells whether one of the object types, such as "dcim.site", is the one of the
// collection, such as "dcim/sites/".
func hasObjectType(objectTypes []string, path string) bool {
	app, collection, _ := strings.Cut(strings.Trim(path, "/"), "/")
	collection = strings.ReplaceAll(collection, "-", "")
	if app == "virtualization" && collection == "interfaces" {
		collection = "vminterfaces"
	}
	for _, t := range objectTypes {
		typeApp, model, _ := strings.Cut(t, ".")
		if typeApp != app {
			continue
		}
		if collection == model || collection == model+"s" || collection == model+"es" || collection == strings.TrimSuffix(model, "y")+"ies" {
			return true
		}
	}
	return false
}
