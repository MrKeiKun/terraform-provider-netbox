package fwresource

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestNormalizers(t *testing.T) {
	for _, tt := range []struct {
		name string
		f    func(string) string
		in   string
		want string
	}{
		{"address without length", NormalizeAddress, "10.0.0.1", "10.0.0.1/32"},
		{"address with length", NormalizeAddress, "10.0.0.1/24", "10.0.0.1/24"},
		{"ipv6 without length", NormalizeAddress, "2001:DB8:0::1", "2001:db8::1/128"},
		{"ipv6 with length", NormalizeAddress, "2001:db8::/64", "2001:db8::/64"},
		{"not an address", NormalizeAddress, "x", "x"},
		{"short date", NormalizeDate, "2026-1-5", "2026-01-05"},
		{"full date", NormalizeDate, "2026-01-05", "2026-01-05"},
		{"not a date", NormalizeDate, "soon", "soon"},
		{"upper case", NormalizeLower, "TCP/22", "tcp/22"},
	} {
		if got := tt.f(tt.in); got != tt.want {
			t.Errorf("%s: %q gives %q, want %q", tt.name, tt.in, got, tt.want)
		}
	}
}

func TestFromJSONNormalize(t *testing.T) {
	addr := Attr{Name: "ip_address", Kind: String, Required: true, Normalize: NormalizeAddress}
	if got := addr.fromJSON("10.0.0.1/32", types.StringValue("10.0.0.1")); got.(types.String).ValueString() != "10.0.0.1" {
		t.Errorf("the configured spelling is not kept: %v", got)
	}
	if got := addr.fromJSON("10.0.0.2/32", types.StringValue("10.0.0.1")); got.(types.String).ValueString() != "10.0.0.2/32" {
		t.Errorf("a changed address is hidden: %v", got)
	}
	if got := addr.fromJSON("10.0.0.1/32", nil); got.(types.String).ValueString() != "10.0.0.1/32" {
		t.Errorf("without a prior value NetBox's value is not taken: %v", got)
	}

	set := Attr{Name: "port_mappings", Kind: StringSet, Optional: true, Computed: true, Normalize: NormalizeLower}
	prior, _ := types.SetValue(types.StringType, []attr.Value{types.StringValue("TCP/22"), types.StringValue("udp/53")})
	got := set.fromJSON([]any{"tcp/22", "udp/53", "tcp/80"}, prior)
	want, _ := types.SetValue(types.StringType, []attr.Value{types.StringValue("TCP/22"), types.StringValue("udp/53"), types.StringValue("tcp/80")})
	if !got.Equal(want) {
		t.Errorf("got %v, want %v", got, want)
	}

	list := Attr{Name: "addresses", Kind: StringList, Optional: true, Normalize: NormalizeAddress}
	priorList, _ := types.ListValue(types.StringType, []attr.Value{types.StringValue("10.0.0.1")})
	gotList := list.fromJSON([]any{"10.0.0.1/32"}, priorList)
	wantList, _ := types.ListValue(types.StringType, []attr.Value{types.StringValue("10.0.0.1")})
	if !gotList.Equal(wantList) {
		t.Errorf("got %v, want %v", gotList, wantList)
	}
}

func TestFormatChecks(t *testing.T) {
	for _, tt := range []struct {
		f  func(string) error
		in string
		ok bool
	}{
		{CheckAddress, "10.0.0.1", true},
		{CheckAddress, "10.0.0.0/24", true},
		{CheckAddress, "2001:db8::1/64", true},
		{CheckAddress, "10.0.0.256", false},
		{CheckAddress, "10.0.0.1/33", false},
		{CheckDate, "2026-1-5", true},
		{CheckDate, "2026-02-30", false},
		{CheckDate, "05/01/2026", false},
		{CheckMAC, "02:aa:bb:cc:dd:01", true},
		{CheckMAC, "02-AA-BB-CC-DD-01", true},
		{CheckMAC, "02:aa:bb:cc:dd", false},
	} {
		if err := tt.f(tt.in); (err == nil) != tt.ok {
			t.Errorf("%q: got error %v, want ok=%v", tt.in, err, tt.ok)
		}
	}
}

func TestFormatValidator(t *testing.T) {
	v := formatValidator{check: CheckDate}
	ctx := context.Background()
	for _, tt := range []struct {
		in   types.String
		errs int
	}{
		{types.StringValue("2026-1-5"), 0},
		{types.StringValue("soon"), 1},
		{types.StringValue(""), 0},
		{types.StringNull(), 0},
		{types.StringUnknown(), 0},
	} {
		var resp validator.StringResponse
		v.ValidateString(ctx, validator.StringRequest{Path: path.Root("date"), ConfigValue: tt.in}, &resp)
		if got := resp.Diagnostics.ErrorsCount(); got != tt.errs {
			t.Errorf("%v: %d errors, want %d", tt.in, got, tt.errs)
		}
	}
	if v.Description(ctx) == "" || v.MarkdownDescription(ctx) != v.Description(ctx) {
		t.Errorf("description %q, markdown description %q", v.Description(ctx), v.MarkdownDescription(ctx))
	}
}
