package fwresource

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// fakeConfig gives a write-only value and fails to read the custom fields.
type fakeConfig struct{}

func (fakeConfig) GetAttribute(_ context.Context, p path.Path, target any) diag.Diagnostics {
	var diags diag.Diagnostics
	if p.Equal(path.Root(customFieldsKey)) {
		diags.AddError("cannot read", p.String())
		return diags
	}
	*target.(*types.String) = types.StringValue("secret")
	return diags
}

// A write-only value is taken from the configuration, and the plan is kept when the custom fields
// cannot be read.
func TestConfiguredWriteOnlyAndCustomFieldsError(t *testing.T) {
	r := New(&Spec{TypeName: "netbox_thing", CustomFields: true, Attrs: []Attr{
		{Name: "password", Kind: String, Optional: true, Sensitive: true, WriteOnlyTwin: true},
	}})().(*Resource)
	plan := Values{"password": types.StringNull()}
	out := r.configured(context.Background(), fakeConfig{}, plan)
	if got, ok := out["password_wo"].(types.String); !ok || got.ValueString() != "secret" {
		t.Errorf("password_wo is %v, want the configured secret", out["password_wo"])
	}
	if _, ok := out[customFieldsKey]; ok {
		t.Errorf("custom fields were set although they could not be read")
	}
	if _, ok := plan["password_wo"]; ok {
		t.Errorf("the plan was changed")
	}
}
