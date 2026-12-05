package fwresource

import (
	"context"
	"testing"

	"github.com/MrKeiKun/terraform-provider-netbox/internal/providerstate"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// Removing a field NetBox cannot clear is an error in the plan. Keeping it, changing it, setting it
// for the first time and creating the object are not.
func TestCheckNoClear(t *testing.T) {
	r := New(&Spec{TypeName: "netbox_thing", Attrs: []Attr{
		{Name: "group", Kind: Int, Optional: true, NoClear: true},
		{Name: "mode", Kind: String, Optional: true, NoClear: true},
		{Name: "note", Kind: String, Optional: true},
	}})().(*Resource)
	ctx := context.Background()
	schema := r.spec.buildSchema()
	typ := schema.Type().TerraformType(ctx).(tftypes.Object)
	object := func(set map[string]tftypes.Value) tftypes.Value {
		vals := map[string]tftypes.Value{}
		for name, at := range typ.AttributeTypes {
			vals[name] = tftypes.NewValue(at, nil)
		}
		for name, v := range set {
			vals[name] = v
		}
		return tftypes.NewValue(typ, vals)
	}
	set := map[string]tftypes.Value{
		"group": tftypes.NewValue(tftypes.Number, 14),
		"mode":  tftypes.NewValue(tftypes.String, "main"),
	}
	unknown := map[string]tftypes.Value{
		"group": tftypes.NewValue(tftypes.Number, tftypes.UnknownValue),
		"mode":  tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
	}
	for _, tt := range []struct {
		name          string
		state, config tftypes.Value
		errs          int
	}{
		{"create", tftypes.NewValue(typ, nil), object(nil), 0},
		{"kept", object(set), object(set), 0},
		{"set for the first time", object(nil), object(set), 0},
		{"not known yet", object(set), object(unknown), 0},
		{"removed", object(set), object(nil), 2},
	} {
		diags := r.checkNoClear(ctx, resource.ModifyPlanRequest{
			State:  tfsdk.State{Schema: schema, Raw: tt.state},
			Config: tfsdk.Config{Schema: schema, Raw: tt.config},
		})
		if got := diags.ErrorsCount(); got != tt.errs {
			t.Errorf("%s: %d errors, want %d: %v", tt.name, got, tt.errs, diags)
		}
	}

	// The plan of a removed field stops with the error.
	r.state = &providerstate.State{}
	resp := &resource.ModifyPlanResponse{}
	r.ModifyPlan(ctx, resource.ModifyPlanRequest{
		State:  tfsdk.State{Schema: schema, Raw: object(set)},
		Config: tfsdk.Config{Schema: schema, Raw: object(nil)},
		Plan:   tfsdk.Plan{Schema: schema, Raw: object(nil)},
	}, resp)
	if got := resp.Diagnostics.ErrorsCount(); got != 2 {
		t.Errorf("the plan has %d errors, want 2: %v", got, resp.Diagnostics)
	}
}
