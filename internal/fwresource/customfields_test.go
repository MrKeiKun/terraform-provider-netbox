package fwresource

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/MrKeiKun/terraform-provider-netbox/internal/netboxapi"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestCustomFieldValueToString(t *testing.T) {
	for _, tt := range []struct {
		name  string
		input any
		want  string
	}{
		{"null", nil, ""},
		{"string", "value", "value"},
		{"bool", true, "true"},
		{"integer valued float", float64(42), "42"},
		{"float", 3.14, "3.14"},
		{"int", 7, "7"},
		{"int64", int64(100), "100"},
		{"select", map[string]any{"value": "a", "label": "A"}, "a"},
		{"object reference", map[string]any{"id": float64(5), "url": "http://x/5/", "display": "five"}, "5"},
		{"json object stays json", map[string]any{"value": "a", "other": "b"}, `{"other":"b","value":"a"}`},
		{"list of scalars", []any{"a", "b"}, `["a","b"]`},
		{"multi select", []any{map[string]any{"value": "a", "label": "A"}, map[string]any{"value": "b", "label": "B"}}, `["a","b"]`},
		{"multi object", []any{map[string]any{"id": float64(1), "url": "u", "display": "d"}, map[string]any{"id": float64(2), "url": "u", "display": "d"}}, `[1,2]`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := customFieldValueToString(tt.input); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCustomFieldValuesEqual(t *testing.T) {
	for _, tt := range []struct {
		a, b string
		want bool
	}{
		{"a", "a", true},
		{" a ", "a", true},
		{"a", "b", false},
		{`{"a": 1}`, `{"a":1}`, true},
		{`["b","a"]`, `["a","b"]`, true},
		{`[1,2]`, `["1","2"]`, true},
		{`[1,2]`, `[1,3]`, false},
	} {
		if got := customFieldValuesEqual("", tt.a, tt.b); got != tt.want {
			t.Errorf("customFieldValuesEqual(%q, %q) = %v, want %v", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestCustomFieldsFromObject(t *testing.T) {
	cf := map[string]any{"managed": "1", "other": "x", "empty": nil}

	// only managed fields are kept when some are configured
	got := customFieldsFromObject(cf, nil, map[string]string{"managed": "1"}, false, true)
	if want := map[string]string{"managed": "1"}; !reflect.DeepEqual(got, want) {
		t.Errorf("managed only: got %v, want %v", got, want)
	}

	// everything that is set is taken over when nothing was configured, e.g. after an import
	got = customFieldsFromObject(cf, nil, nil, true, false)
	if want := map[string]string{"managed": "1", "other": "x"}; !reflect.DeepEqual(got, want) {
		t.Errorf("adopt all: got %v, want %v", got, want)
	}

	// the formatting of the configuration is kept when the content is the same
	got = customFieldsFromObject(map[string]any{"j": map[string]any{"a": float64(1)}}, nil, map[string]string{"j": `{ "a": 1 }`}, false, true)
	if got["j"] != `{ "a": 1 }` {
		t.Errorf("formatting not kept: %v", got)
	}

	// a configured field that NetBox does not report keeps its value
	got = customFieldsFromObject(map[string]any{}, nil, map[string]string{"gone": "v"}, false, true)
	if got["gone"] != "v" {
		t.Errorf("missing field dropped: %v", got)
	}
}

func TestCustomFieldValueToStringEdgeCases(t *testing.T) {
	if got := customFieldValueToString(json.Number("12")); got != "12" {
		t.Errorf("json number = %q", got)
	}
	if got := customFieldValueToString([]any{map[string]any{"value": "a", "label": "A"}, map[string]any{"id": float64(3), "name": "n"}, "plain"}); got != `["a",{"id":3,"name":"n"},"plain"]` {
		t.Errorf("list of choices = %q", got)
	}
	if got := customFieldValueToString([]any{make(chan int)}); got == "" {
		t.Error("an unencodable list gave nothing")
	}
	if got := customFieldValueToString(make(chan int)); got == "" {
		t.Error("an unencodable value gave nothing")
	}
	if !customFieldValuesEqual("", "1", "1.0") {
		t.Error("1 and 1.0 should be the same number")
	}
}

// Every type compares its values by what they mean to NetBox.
func TestTypedCustomFieldValuesEqual(t *testing.T) {
	for _, tt := range []struct {
		fieldType, a, b string
		want            bool
	}{
		{"text", "1", "1.0", false},
		{"text", "[1,2]", "[2,1]", false},
		{"text", " a ", "a", true},
		{"text", "", "a", false},
		{"longtext", "a\nb\n", "a\r\nb", true},
		{"integer", "007", "7", true},
		{"integer", "+5", "5", true},
		{"integer", "9007199254740993", "9007199254740992", false},
		{"integer", "123456789012345678901234567890", "0123456789012345678901234567890", true},
		{"decimal", "3.50", "3.5", true},
		{"decimal", ".5", "0.5", true},
		{"decimal", "1e3", "1000", true},
		{"decimal", "-0", "0", true},
		{"decimal", "1.5", "1.51", false},
		{"boolean", "True", "true", true},
		{"boolean", "0", "false", true},
		{"boolean", "1", "false", false},
		{"date", "20260102", "2026-01-02", true},
		{"date", "2026-01-02", "2026-01-03", false},
		{"datetime", "2026-01-02 03:04:05", "2026-01-02T03:04:05", true},
		{"datetime", "2026-01-02T03:04:05+00:00", "2026-01-02T03:04:05Z", true},
		{"datetime", "2026-01-02T03:04:05+08:00", "2026-01-01T19:04:05Z", true},
		{"datetime", "2026-01-02T03:04:05+0800", "2026-01-01T19:04:05Z", true},
		{"datetime", "2026-01-02T03:04:05.5Z", "2026-01-02T03:04:05.500000Z", true},
		{"datetime", "2026-01-02T03:04Z", "2026-01-02T03:04:00Z", true},
		{"datetime", "2026-01-02", "2026-01-02T00:00:00", true},
		{"datetime", "2026-01-02T03:04:05", "2026-01-02T03:04:05Z", false},
		{"datetime", "not a time", "2026-01-02T03:04:05Z", false},
		{"url", "example.com/a", "https://example.com/a", true},
		{"url", "//example.com", "https://example.com", true},
		{"url", "example.com", "http://example.com", false},
		{"json", `{"a": 1, "b": 2}`, `{"b":2,"a":1}`, true},
		{"json", "[1,2]", "[2,1]", false},
		{"json", `["1"]`, "[1]", false},
		{"json", `{"n":9007199254740993}`, `{"n":9007199254740992}`, false},
		{"json", `{"n":1.50}`, `{"n":1.5}`, true},
		{"json", "null", "", true},
		{"json", `""`, "", false},
		{"json", "not json", `"not json"`, true},
		{"select", `{"value":"a","label":"A"}`, "a", true},
		{"select", "1", "1.0", false},
		{"multiselect", "b, a", `["a","b"]`, true},
		{"multiselect", "[1]", `["1"]`, true},
		{"multiselect", "[]", "", true},
		{"multiselect", `["a"]`, `["a","b"]`, false},
		{"object", `{"id":4}`, "4", true},
		{"object", "04", "4", true},
		{"multiobject", "2,1,2", "[1,2]", true},
		{"multiobject", "[]", "", true},
		{"multiobject", "[1]", "[1,2]", false},
	} {
		if got := customFieldValuesEqual(tt.fieldType, tt.a, tt.b); got != tt.want {
			t.Errorf("%s: %q and %q equal = %v, want %v", tt.fieldType, tt.a, tt.b, got, tt.want)
		}
		if got := customFieldValuesEqual(tt.fieldType, tt.b, tt.a); got != tt.want {
			t.Errorf("%s: %q and %q equal = %v, want %v", tt.fieldType, tt.b, tt.a, got, tt.want)
		}
	}
}

// A JSON field keeps documents that look like a choice or a reference.
func TestJSONCustomFieldsKeepTheirShape(t *testing.T) {
	fieldTypes := map[string]string{"doc": "json"}
	for _, tt := range []struct {
		value any
		want  string
	}{
		{map[string]any{"id": float64(5), "url": "x"}, `{"id":5,"url":"x"}`},
		{map[string]any{"value": "a", "label": "A"}, `{"label":"A","value":"a"}`},
		{[]any{map[string]any{"id": float64(1), "display": "d"}}, `[{"display":"d","id":1}]`},
		{"5", `"5"`},
		{"", `""`},
		{json.Number("9007199254740993"), "9007199254740993"},
	} {
		got := customFieldsFromObject(map[string]any{"doc": tt.value}, fieldTypes, nil, true, false)
		if got["doc"] != tt.want {
			t.Errorf("%v became %s, want %s", tt.value, got["doc"], tt.want)
		}
	}
}

// A null value is not managed, and stays null in the state.
func TestCustomFieldMapKeepsNull(t *testing.T) {
	prior := types.MapValueMust(types.StringType, map[string]attr.Value{"a": types.StringNull(), "b": types.StringValue("x")})
	got := customFieldMap(map[string]string{"b": "x"}, prior)
	if !got.Equal(prior) {
		t.Errorf("got %v, want %v", got, prior)
	}
}

func TestHasObjectType(t *testing.T) {
	for _, tt := range []struct {
		objectType, path string
		want             bool
	}{
		{"dcim.site", "dcim/sites/", true},
		{"dcim.sitegroup", "dcim/sites/", false},
		{"dcim.interface", "virtualization/interfaces/", false},
		{"virtualization.vminterface", "virtualization/interfaces/", true},
		{"dcim.virtualchassis", "dcim/virtual-chassis/", true},
		{"ipam.ipaddress", "ipam/ip-addresses/", true},
		{"vpn.ikepolicy", "vpn/ike-policies/", true},
		{"ipam.role", "ipam/roles/", true},
	} {
		if got := hasObjectType([]string{"extras.other", tt.objectType}, tt.path); got != tt.want {
			t.Errorf("%s in %s = %v, want %v", tt.objectType, tt.path, got, tt.want)
		}
	}
}

func TestCustomFieldDefault(t *testing.T) {
	for _, tt := range []struct {
		fieldType, in string
		want          any
	}{
		{"text", "5", "5"},
		{"text", "true", "true"},
		{"text", "null", "null"},
		{"text", "[1]", "[1]"},
		{"text", `"quoted"`, "quoted"},
		{"select", "1", "1"},
		{"integer", "007", int64(7)},
		{"decimal", ".5", json.Number("0.5")},
		{"boolean", "True", true},
		{"multiselect", "a,1", []any{"a", "1"}},
		{"object", "4", int64(4)},
		{"json", `"s"`, json.RawMessage(`"s"`)},
	} {
		got := CustomFieldDefault(tt.fieldType, tt.in)
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s %s = %#v, want %#v", tt.fieldType, tt.in, got, tt.want)
		}
		// what NetBox returns for it is no change
		var back any
		b, _ := json.Marshal(got)
		_ = json.Unmarshal(b, &back)
		if s := CustomFieldDefaultState(tt.fieldType, back, types.StringValue(tt.in)); s.ValueString() != tt.in {
			t.Errorf("%s %s came back as %s", tt.fieldType, tt.in, s.ValueString())
		}
	}
	if s := CustomFieldDefaultState("text", "6", types.StringValue("5")); s.ValueString() != "6" {
		t.Errorf("a changed default is hidden: %s", s)
	}
	if s := CustomFieldDefaultState("text", nil, types.StringNull()); s.ValueString() != "" {
		t.Errorf("no default = %s", s)
	}
}

func TestCustomFieldQuery(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		field := func(name, fieldType, logic string) map[string]any {
			return map[string]any{"name": name, "type": map[string]any{"value": fieldType}, "object_types": []string{"dcim.site"}, "filter_logic": map[string]any{"value": logic}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"count": 4, "results": []any{
			field("txt", "text", "loose"), field("num", "integer", "exact"), field("many", "multiselect", "loose"), field("off", "text", "disabled"),
		}})
	}))
	defer srv.Close()
	client := func() *netboxapi.Client {
		c, err := netboxapi.New(srv.URL, "token", nil)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}

	query := url.Values{}
	fields := map[string]string{"txt": "007", "num": "007", "many": `["b","a"]`, "off": ""}
	if err := customFieldQuery(context.Background(), client(), "dcim/sites/", fields, query); err != nil {
		t.Fatal(err)
	}
	if got, want := query.Encode(), "cf_many=b&cf_many=a&cf_num=7&cf_txt=007"; got != want {
		t.Errorf("query = %s, want %s", got, want)
	}

	// NetBox would ignore the filter and return every object
	err := customFieldQuery(context.Background(), client(), "dcim/sites/", map[string]string{"off": "x"}, url.Values{})
	if err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Errorf("a field that cannot be filtered on: got %v", err)
	}
	status = http.StatusForbidden
	if err := customFieldQuery(context.Background(), client(), "dcim/sites/", map[string]string{"txt": "x"}, url.Values{}); err == nil {
		t.Error("definitions that cannot be read gave no error")
	}
}

func TestCanonicalNumber(t *testing.T) {
	for in, want := range map[string]string{"1.50": "1.5", "1e3": "1000", "0.0": "0", "-0.0": "0", "9007199254740993": "9007199254740993", "1e999": "1e999"} {
		if got := canonicalNumber(json.Number(in)); got != want {
			t.Errorf("%s = %s, want %s", in, got, want)
		}
	}
}
