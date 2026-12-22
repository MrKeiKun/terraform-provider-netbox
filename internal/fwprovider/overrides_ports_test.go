package fwprovider

import (
	"context"
	"testing"

	"github.com/MrKeiKun/terraform-provider-netbox/internal/fwresource"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func portSet(vals ...string) types.Set {
	elems := make([]attr.Value, len(vals))
	for i, v := range vals {
		elems[i] = types.StringValue(v)
	}
	return types.SetValueMust(types.StringType, elems)
}

// NetBox rejects an update with both port_mappings and the older protocol and ports.
func TestLegacyPortsOrMappingsSendsOneFamily(t *testing.T) {
	ctx := context.Background()
	body := func() map[string]any {
		return map[string]any{"protocol": "tcp", "ports": []any{81}, "port_mappings": []any{"tcp/80"}}
	}

	// a new object with only the older fields
	b := body()
	if err := legacyPortsOrMappings(ctx, fwresource.Values{}, nil, b); err != nil || b["port_mappings"] != nil || b["ports"] == nil {
		t.Errorf("want ports only on create, got %v %v", b, err)
	}

	// a single port is sent as a list
	b = map[string]any{"protocol": "tcp", "ports": int64(80)}
	_ = legacyPortsOrMappings(ctx, fwresource.Values{}, nil, b)
	if l, ok := b["ports"].([]any); !ok || len(l) != 1 || l[0] != int64(80) {
		t.Errorf("want a list with one port, got %v", b)
	}

	// ports changed, port_mappings still holds the value of the state: send the ports
	port := func(n int64) attr.Value {
		return types.SetValueMust(types.Int64Type, []attr.Value{types.Int64Value(n)})
	}
	prior := fwresource.Values{"port_mappings": portSet("tcp/80"), "ports": port(80)}
	b = body()
	_ = legacyPortsOrMappings(ctx, fwresource.Values{"port_mappings": portSet("tcp/80"), "ports": port(81)}, prior, b)
	if _, has := b["port_mappings"]; has || b["ports"] == nil {
		t.Errorf("want ports only, got %v", b)
	}

	// the same with the single port of a service
	b = map[string]any{"protocol": "tcp", "ports": int64(81), "port_mappings": []any{"tcp/80"}}
	_ = legacyPortsOrMappings(ctx, fwresource.Values{"port_mappings": portSet("tcp/80"), "port": types.Int64Value(81)},
		fwresource.Values{"port_mappings": portSet("tcp/80"), "port": types.Int64Value(80)}, b)
	if _, has := b["port_mappings"]; has || b["ports"] == nil {
		t.Errorf("want the changed port only, got %v", b)
	}

	// something else changed: the mappings are sent, since protocol is empty with more than one
	b = body()
	_ = legacyPortsOrMappings(ctx, fwresource.Values{"port_mappings": portSet("tcp/80"), "ports": port(80)}, prior, b)
	if b["port_mappings"] == nil || b["ports"] != nil || b["protocol"] != nil {
		t.Errorf("want port_mappings only when nothing changed, got %v", b)
	}

	// ports were taken out of the configuration, port_mappings stayed
	b = body()
	_ = legacyPortsOrMappings(ctx, fwresource.Values{"port_mappings": portSet("tcp/80"), "ports": types.SetValueMust(types.Int64Type, nil)}, prior, b)
	if b["port_mappings"] == nil || b["ports"] != nil {
		t.Errorf("want port_mappings only without ports, got %v", b)
	}

	// port_mappings not known yet: the same
	b = body()
	_ = legacyPortsOrMappings(ctx, fwresource.Values{"port_mappings": types.SetUnknown(types.StringType)}, prior, b)
	if _, has := b["port_mappings"]; has || b["ports"] == nil {
		t.Errorf("want ports only while port_mappings is unknown, got %v", b)
	}

	// port_mappings changed: send the mappings and leave the older fields out
	b = body()
	_ = legacyPortsOrMappings(ctx, fwresource.Values{"port_mappings": portSet("udp/53")}, prior, b)
	if b["port_mappings"] == nil || b["ports"] != nil || b["protocol"] != nil {
		t.Errorf("want port_mappings only, got %v", b)
	}
}

func TestLegacyPortsPlanMarksMappingsUnknown(t *testing.T) {
	prior := fwresource.Values{"protocol": types.StringValue("tcp"), "ports": types.SetValueMust(types.Int64Type, []attr.Value{types.Int64Value(80)})}
	same := fwresource.Values{"protocol": types.StringValue("tcp"), "ports": types.SetValueMust(types.Int64Type, []attr.Value{types.Int64Value(80)})}
	changed := fwresource.Values{"protocol": types.StringValue("tcp"), "ports": types.SetValueMust(types.Int64Type, []attr.Value{types.Int64Value(81)})}
	unset := fwresource.Values{"port_mappings": types.SetNull(types.StringType)}
	set := fwresource.Values{"port_mappings": portSet("tcp/81")}

	if got := legacyPortsPlan("protocol", "ports")(unset, changed, prior); got["port_mappings"] == nil || !got["port_mappings"].IsUnknown() {
		t.Errorf("a change of ports did not mark port_mappings unknown: %v", got)
	}
	if got := legacyPortsPlan("protocol", "ports")(unset, same, prior); got != nil {
		t.Errorf("an unchanged plan was modified: %v", got)
	}
	got := legacyPortsPlan("protocol", "ports")(set, changed, prior)
	if len(got) != 2 || !got["protocol"].IsUnknown() || !got["ports"].IsUnknown() {
		t.Errorf("new port_mappings did not mark the older fields unknown: %v", got)
	}
	withProtocol := fwresource.Values{"port_mappings": portSet("tcp/81"), "protocol": types.StringValue("tcp")}
	if got := legacyPortsPlan("protocol", "ports")(withProtocol, changed, prior); len(got) != 1 || got["ports"] == nil {
		t.Errorf("a configured protocol was marked unknown: %v", got)
	}
	if got := legacyPortsPlan("protocol")(set, changed, fwresource.Values{"port_mappings": portSet("tcp/81")}); got != nil {
		t.Errorf("unchanged port_mappings modified the plan: %v", got)
	}
	if got := legacyPortsPlan("protocol", "ports")(unset, changed, nil); got != nil {
		t.Errorf("a new object was modified: %v", got)
	}
}

// The state of a service holds the ports the way they are configured.
func TestServicePortsState(t *testing.T) {
	ctx := context.Background()
	none := types.SetValueMust(types.Int64Type, nil)
	list := types.SetValueMust(types.Int64Type, []attr.Value{types.Int64Value(80)})
	obj := map[string]any{"ports": []any{float64(80)}}

	out := fwresource.Values{"ports": list}
	_ = servicePortsState(ctx, obj, fwresource.Values{"ports": none, "port_mappings": portSet("tcp/80")}, out)
	if !out["ports"].Equal(none) {
		t.Errorf("ports filled in next to port_mappings: %v", out)
	}

	out = fwresource.Values{"ports": list, "port": types.Int64Value(0)}
	_ = servicePortsState(ctx, obj, fwresource.Values{"ports": none, "port": types.Int64Value(81)}, out)
	if !out["ports"].Equal(none) || !out["port"].Equal(types.Int64Value(80)) {
		t.Errorf("want the single port of NetBox, got %v", out)
	}

	// an import has nothing to compare with and takes everything
	out = fwresource.Values{"ports": list}
	_ = servicePortsState(ctx, obj, fwresource.Values{"ports": types.SetNull(types.Int64Type)}, out)
	if !out["ports"].Equal(list) {
		t.Errorf("an import lost the ports: %v", out)
	}
}
