package netboxapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func TestTypedCustomFieldValue(t *testing.T) {
	tests := []struct {
		typ, in string
		want    any
	}{
		{"integer", "5", int64(5)},
		{"integer", "abc", "abc"},
		{"integer", "", nil},
		{"boolean", "true", true},
		{"boolean", "false", false},
		{"decimal", "1.50", json.Number("1.50")},
		{"text", "hello", "hello"},
		{"text", "", nil},
		{"select", "a", "a"},
		{"select", `{"value":"a","label":"A"}`, "a"},
		{"multiselect", `["a","b"]`, []any{"a", "b"}},
		{"multiselect", "a, b", []any{"a", "b"}},
		{"multiselect", `[{"value":"a","label":"A"}]`, []any{"a"}},
		{"object", "12", int64(12)},
		{"object", `{"id":12,"url":"u"}`, int64(12)},
		{"multiobject", `[1,2]`, []any{int64(1), int64(2)}},
		{"multiobject", "1,2", []any{int64(1), int64(2)}},
		{"multiobject", `[{"id":3,"url":"u"}]`, []any{int64(3)}},
		{"json", `{"a": 1}`, json.RawMessage(`{"a": 1}`)},
		{"json", `not json`, "not json"},
		{"decimal", ".5", json.Number("0.5")},
		{"decimal", "+1.5", json.Number("1.5")},
		{"decimal", "NaN", "NaN"},
		{"integer", "12345678901234567890", json.Number("12345678901234567890")},
		{"multiselect", "[1,true]", []any{"1", "true"}},
		{"unknown", "x", "x"},
	}
	for _, tt := range tests {
		t.Run(tt.typ+"/"+tt.in, func(t *testing.T) {
			got := TypedCustomFieldValue(tt.typ, tt.in)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestClientTypesCustomFieldsInRequests(t *testing.T) {
	var lookups int32
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/extras/custom-fields/":
			atomic.AddInt32(&lookups, 1)
			_, _ = w.Write([]byte(`{"count":2,"next":null,"results":[
				{"name":"num","type":{"value":"integer"}},
				{"name":"flag","type":{"value":"boolean"}}]}`))
		default:
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()

	c, err := New(srv.URL, "token", nil)
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"name": "x", "custom_fields": map[string]any{"num": "5", "flag": "true", "other": "s"}}
	for i := 0; i < 2; i++ {
		if _, err := Create[map[string]any](context.Background(), c, "dcim/sites/", body); err != nil {
			t.Fatal(err)
		}
	}
	// "other" has no definition, so it triggers a refresh the first time only
	// per request; the definitions are not cached for unknown names.
	cf := gotBody["custom_fields"].(map[string]any)
	if cf["num"] != float64(5) || cf["flag"] != true || cf["other"] != "s" {
		t.Errorf("custom_fields not typed: %v", cf)
	}
	if atomic.LoadInt32(&lookups) == 0 {
		t.Error("expected the custom field definitions to be fetched")
	}
}

// A list of objects, as sent when NetBox allocates addresses, gets typed custom fields too.
func TestClientTypesCustomFieldsInListBodies(t *testing.T) {
	var got []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"count":1,"next":null,"results":[{"name":"num","type":{"value":"integer"}}]}`))
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	c, err := New(srv.URL, "token", nil)
	if err != nil {
		t.Fatal(err)
	}
	body := []any{map[string]any{"custom_fields": map[string]any{"num": "5"}}}
	if _, err := Request[[]map[string]any](context.Background(), c, http.MethodPost, "ipam/prefixes/1/available-ips/", nil, body); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %v", got)
	}
	if cf := got[0]["custom_fields"].(map[string]any); cf["num"] != float64(5) {
		t.Errorf("custom field was not typed: %v", cf)
	}
}

func TestEncodeBodyLeavesOtherBodiesAlone(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	ctx := context.Background()
	for name, tt := range map[string]struct {
		method, url string
		body        any
	}{
		"a get":                {http.MethodGet, "http://x/api/dcim/sites/", map[string]any{"custom_fields": map[string]any{"a": "1"}}},
		"a custom field":       {http.MethodPost, "http://x/api/extras/custom-fields/", map[string]any{"custom_fields": map[string]any{"a": "1"}}},
		"not an object":        {http.MethodPost, "http://x/api/dcim/sites/", "text"},
		"no custom fields":     {http.MethodPost, "http://x/api/dcim/sites/", map[string]any{"name": "n"}},
		"custom fields no map": {http.MethodPost, "http://x/api/dcim/sites/", map[string]any{"custom_fields": "text"}},
		"empty custom fields":  {http.MethodPost, "http://x/api/dcim/sites/", map[string]any{"custom_fields": map[string]any{}}},
		"only typed values":    {http.MethodPost, "http://x/api/dcim/sites/", map[string]any{"custom_fields": map[string]any{"a": 5}}},
	} {
		want, _ := json.Marshal(tt.body)
		got, err := c.encodeBody(ctx, tt.method, tt.url, tt.body)
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if string(got) != string(want) {
			t.Errorf("%s: body changed to %s", name, got)
		}
	}

	// the types cannot be looked up
	if _, err := c.encodeBody(ctx, http.MethodPost, "http://x/api/dcim/sites/", map[string]any{"custom_fields": map[string]any{"a": "1"}}); err == nil {
		t.Error("a failing lookup of the custom field types was ignored")
	}
	if _, err := c.encodeBody(ctx, http.MethodPost, "http://x/api/dcim/sites/", []any{map[string]any{"custom_fields": map[string]any{"a": "1"}}}); err == nil {
		t.Error("a failing lookup in a list body was ignored")
	}
	if _, err := c.encodeBody(ctx, http.MethodPost, "http://x/api/dcim/sites/", make(chan int)); err == nil {
		t.Error("a body that cannot be encoded was accepted")
	}
}

func TestTypedCustomFieldValueFallsBack(t *testing.T) {
	for _, tt := range []struct{ fieldType, in string }{
		{"integer", "x"}, {"decimal", "x"}, {"boolean", "maybe"}, {"json", "{"},
		{"select", `{"label":"only"}`}, {"object", "{bad"}, {"object", "abc"},
		{"multiselect", `[{"label":"x"}]`}, {"multiselect", "[bad"},
		{"multiobject", `[{"name":"x"}]`}, {"multiobject", "a,b"},
	} {
		if got := TypedCustomFieldValue(tt.fieldType, tt.in); got != tt.in {
			t.Errorf("%s %q = %v, want the string back", tt.fieldType, tt.in, got)
		}
	}
	if got := TypedCustomFieldValue("object", `{"id": 4}`); got != int64(4) {
		t.Errorf("object = %v", got)
	}
	if got := TypedCustomFieldValue("multiobject", "1, 2"); !reflect.DeepEqual(got, []any{int64(1), int64(2)}) {
		t.Errorf("multiobject = %v", got)
	}
	if toIDOK := func() bool { _, ok := toID(true); return ok }; toIDOK() {
		t.Error("a bool is not an id")
	}
}

// A token that may not view custom fields gets an error that names the missing permission.
func TestCustomFieldDefinitionsForbidden(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "custom-fields") {
			http.Error(w, `{"detail":"You do not have permission to perform this action."}`, http.StatusForbidden)
			return
		}
		t.Errorf("the object was sent although the custom field types are not known")
	}))
	defer srv.Close()
	c, err := New(srv.URL, "token", nil)
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"name": "a", "custom_fields": map[string]any{"rack_units": "4"}}
	_, err = Create[Ref](context.Background(), c, "dcim/sites/", body)
	if err == nil || !strings.Contains(err.Error(), "view permission") || !strings.Contains(err.Error(), "403") {
		t.Fatalf("got %v, want an error that names the missing permission", err)
	}
}

// customFieldServer lists one custom field, whose type can change, and one site that uses it.
func customFieldServer(t *testing.T, fieldType *string, lookups *int) *Client {
	t.Helper()
	return newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/extras/custom-fields/" && r.Method == http.MethodGet:
			*lookups++
			if *fieldType == "" {
				http.Error(w, "{}", http.StatusForbidden)
				return
			}
			_, _ = w.Write([]byte(`{"count":1,"results":[{"name":"n","type":{"value":"` + *fieldType + `"},"object_types":["dcim.site"],"filter_logic":{"value":"loose"}}]}`))
		case strings.HasSuffix(r.URL.Path, "/sites/"):
			_, _ = w.Write([]byte(`{"count":2,"results":[{"id":1,"custom_fields":{"n":1}},{"id":2,"custom_fields":{"n":9007199254740993,"d":{"x":[1.5,9007199254740995]}}}]}`))
		default:
			_, _ = w.Write([]byte(`{"id":2,"custom_fields":{"n":9007199254740993,"small":7}}`))
		}
	}))
}

// A field that is replaced in the same run can come back with another type.
func TestCustomFieldsAreReadAgainAfterAChange(t *testing.T) {
	ctx, fieldType, lookups := context.Background(), "integer", 0
	c := customFieldServer(t, &fieldType, &lookups)
	typeOf := func() string {
		defs, err := c.CustomFields(ctx, []string{"n"})
		if err != nil {
			t.Fatal(err)
		}
		return defs["n"].Type
	}
	if first, second := typeOf(), typeOf(); first != "integer" || second != "integer" || lookups != 1 {
		t.Errorf("want one lookup, got %d", lookups)
	}
	fieldType = "text"
	if err := Delete(ctx, c, "extras/custom-fields/", 1); err != nil {
		t.Fatal(err)
	}
	if got := typeOf(); got != "text" {
		t.Errorf("type is %s after the field was replaced, want text", got)
	}
}

func TestCustomFieldTypesForReading(t *testing.T) {
	ctx, fieldType, lookups := context.Background(), "integer", 0
	c := customFieldServer(t, &fieldType, &lookups)
	for range 3 {
		got, err := c.CustomFieldTypes(ctx, []string{"n", "not listed"})
		if err != nil || got["n"] != "integer" || len(got) != 1 {
			t.Fatalf("got %v %v", got, err)
		}
	}
	if lookups > 2 {
		t.Errorf("a field that is not listed was asked for %d times", lookups)
	}

	// a token that may not see the definitions can still read objects
	fieldType, lookups = "", 0
	c = customFieldServer(t, &fieldType, &lookups)
	for range 3 {
		if got, err := c.CustomFieldTypes(ctx, []string{"n"}); err != nil || len(got) != 0 {
			t.Fatalf("got %v %v", got, err)
		}
	}
	if lookups != 1 {
		t.Errorf("the definitions were asked for %d times without permission", lookups)
	}
}

// Whole numbers in custom fields keep their digits when a float64 cannot hold them.
func TestLargeCustomFieldNumbers(t *testing.T) {
	ctx, fieldType, lookups := context.Background(), "integer", 0
	c := customFieldServer(t, &fieldType, &lookups)
	want := json.Number("9007199254740993")
	obj, err := Get[map[string]any](ctx, c, "dcim/sites/", 2)
	if err != nil {
		t.Fatal(err)
	}
	cf := (*obj)["custom_fields"].(map[string]any)
	if cf["n"] != want || cf["small"] != float64(7) || (*obj)["id"] != float64(2) {
		t.Errorf("object: got %#v", *obj)
	}
	page, err := ListPage[map[string]any](ctx, c, "dcim/sites/", nil)
	if err != nil {
		t.Fatal(err)
	}
	cf = page.Results[1]["custom_fields"].(map[string]any)
	if cf["n"] != want || !reflect.DeepEqual(cf["d"], map[string]any{"x": []any{1.5, json.Number("9007199254740995")}}) {
		t.Errorf("list: got %#v", cf)
	}
	if page.Results[0]["custom_fields"].(map[string]any)["n"] != float64(1) {
		t.Errorf("a small number changed: %#v", page.Results[0])
	}
}

func TestDecodeLargeNumbersInAList(t *testing.T) {
	var obj map[string]any
	if err := decode([]byte(`{"custom_fields":{"small":[1],"list":[1,9007199254740993]}}`), &obj); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"small": []any{1.0}, "list": []any{1.0, json.Number("9007199254740993")}}
	if !reflect.DeepEqual(obj["custom_fields"], want) {
		t.Errorf("got %#v, want %#v", obj["custom_fields"], want)
	}
	if err := decode([]byte(`<html>`), &obj); err == nil {
		t.Error("a response that is not JSON gave no error")
	}
}
