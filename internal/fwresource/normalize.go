package fwresource

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// NormalizeAddress writes an IP address or prefix the way NetBox stores it: an address without a
// prefix length gets /32 or /128. A value that is not an address is returned as it is.
func NormalizeAddress(s string) string {
	s = strings.TrimSpace(s)
	if p, err := netip.ParsePrefix(s); err == nil {
		return p.String()
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return netip.PrefixFrom(a, a.BitLen()).String()
	}
	return s
}

// NormalizeDate writes a date as YYYY-MM-DD, as NetBox returns it, so that 2026-1-5 is the same as
// 2026-01-05. A value that is not a date is returned as it is.
func NormalizeDate(s string) string {
	s = strings.TrimSpace(s)
	if t, err := time.Parse("2006-1-2", s); err == nil {
		return t.Format("2006-01-02")
	}
	return s
}

// NormalizeLower writes a value in lower case, for values NetBox stores in lower case.
func NormalizeLower(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// stringElems returns the strings of a set or list of strings.
func stringElems(v attr.Value) []string {
	var elems []attr.Value
	switch c := v.(type) {
	case types.Set:
		elems = c.Elements()
	case types.List:
		elems = c.Elements()
	}
	out := make([]string, 0, len(elems))
	for _, e := range elems {
		if s, ok := e.(types.String); ok && !s.IsNull() && !s.IsUnknown() {
			out = append(out, s.ValueString())
		}
	}
	return out
}

// CheckAddress accepts an IP address with or without a prefix length.
func CheckAddress(s string) error {
	s = strings.TrimSpace(s)
	if _, err := netip.ParsePrefix(s); err == nil {
		return nil
	}
	if _, err := netip.ParseAddr(s); err == nil {
		return nil
	}
	return fmt.Errorf("%q is not an IP address or prefix, for example 192.0.2.1/24", s)
}

// CheckDate accepts a date written as YYYY-MM-DD.
func CheckDate(s string) error {
	if _, err := time.Parse("2006-1-2", strings.TrimSpace(s)); err != nil {
		return fmt.Errorf("%q is not a date written as YYYY-MM-DD", s)
	}
	return nil
}

// CheckMAC accepts a MAC address of six bytes, for example 00:1A:2B:3C:4D:5E.
func CheckMAC(s string) error {
	if hw, err := net.ParseMAC(strings.TrimSpace(s)); err != nil || len(hw) != 6 {
		return fmt.Errorf("%q is not a MAC address, for example 00:1A:2B:3C:4D:5E", s)
	}
	return nil
}

// formatValidator runs the Format check of an attribute in the plan. An empty value is left to the
// other rules of the attribute.
type formatValidator struct {
	check func(string) error
}

func (v formatValidator) Description(context.Context) string {
	return "the value must be written in the form NetBox accepts"
}

func (v formatValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v formatValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() || req.ConfigValue.ValueString() == "" {
		return
	}
	if err := v.check(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid value", err.Error())
	}
}
