package fwresource

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/MrKeiKun/terraform-provider-netbox/internal/netboxapi"
	"github.com/MrKeiKun/terraform-provider-netbox/internal/providerstate"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// New returns the constructor of a resource described by spec.
func New(spec *Spec) func() resource.Resource {
	spec = spec.withWriteOnlyTwins().withZeroDefaults()
	query := spec.readQuery()
	return func() resource.Resource {
		return &Resource{spec: spec, query: query}
	}
}

// Resource is a NetBox object managed through the REST API.
type Resource struct {
	spec  *Spec
	state *providerstate.State
	// query is sent with every request for the object, see readQuery.
	query url.Values
}

var (
	_ resource.Resource                     = &Resource{}
	_ resource.ResourceWithConfigure        = &Resource{}
	_ resource.ResourceWithImportState      = &Resource{}
	_ resource.ResourceWithModifyPlan       = &Resource{}
	_ resource.ResourceWithUpgradeState     = &Resource{}
	_ resource.ResourceWithConfigValidators = &Resource{}
	_ resource.ConfigValidator              = requiredWith{}
)

func (r *Resource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = r.spec.TypeName
}

func (r *Resource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = r.spec.buildSchema()
}

func (r *Resource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	state, ok := req.ProviderData.(*providerstate.State)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("expected *providerstate.State, got %T", req.ProviderData))
		return
	}
	r.state = state
}

// notConfigured adds an error when the provider could not be configured, for example because its
// settings are not known yet, and tells whether it did.
func notConfigured(diags *diag.Diagnostics, s *providerstate.State) bool {
	if s != nil {
		return false
	}
	diags.AddError("The provider is not configured", "The provider settings are not known yet, for example because they come from another resource. Set them in the provider configuration or the environment.")
	return true
}

// UpgradeState upgrades the state of older versions of the schema.
func (r *Resource) UpgradeState(_ context.Context) map[int64]resource.StateUpgrader {
	out := map[int64]resource.StateUpgrader{}
	for version, fn := range r.spec.Upgraders {
		out[version] = resource.StateUpgrader{
			StateUpgrader: func(ctx context.Context, req resource.UpgradeStateRequest, resp *resource.UpgradeStateResponse) {
				if req.RawState == nil || req.RawState.JSON == nil {
					resp.Diagnostics.AddError("Cannot upgrade the state", "the state has no JSON representation")
					return
				}
				var state map[string]any
				if err := json.Unmarshal(req.RawState.JSON, &state); err != nil {
					resp.Diagnostics.AddError("Cannot upgrade the state", err.Error())
					return
				}
				upgraded, err := fn(ctx, state)
				if err != nil {
					resp.Diagnostics.AddError("Cannot upgrade the state", err.Error())
					return
				}
				b, err := json.Marshal(upgraded)
				if err != nil {
					resp.Diagnostics.AddError("Cannot upgrade the state", err.Error())
					return
				}
				resp.DynamicValue = &tfprotov6.DynamicValue{JSON: b}
			},
		}
	}
	return out
}

func (r *Resource) ConfigValidators(_ context.Context) []resource.ConfigValidator {
	zero := map[string]bool{}
	for _, a := range r.spec.Attrs {
		// the value an attribute has while it is not set does not count as set: its zero value, or a
		// default that is the zero value (auto_sync_enabled = false)
		if a.zero || defaultIsZero(a.Default) {
			zero[a.Name] = true
		}
	}
	var v []resource.ConfigValidator
	for _, g := range r.spec.ExactlyOneOf {
		v = append(v, groupValidator{kind: groupExactlyOne, names: g, zero: zero})
	}
	for _, g := range r.spec.AtLeastOneOf {
		v = append(v, groupValidator{kind: groupAtLeastOne, names: g, zero: zero})
	}
	for _, g := range r.spec.Conflicts {
		v = append(v, groupValidator{kind: groupConflicts, names: g, zero: zero})
	}
	for _, g := range r.spec.RequiredWith {
		if len(g) == 2 {
			v = append(v, requiredWith{attr: g[0], other: g[1], zero: zero, realOther: r.spec.zeroIsUnset(g[1])})
		}
	}
	for _, g := range r.spec.SameValues {
		if len(g) == 2 {
			v = append(v, sameValues{a: g[0], b: g[1]})
		}
	}
	if r.spec.ValidateConfig != nil {
		v = append(v, specValidator{spec: r.spec})
	}
	return v
}

// specValidator runs the ValidateConfig check of a spec.
type specValidator struct {
	spec *Spec
}

func (v specValidator) Description(context.Context) string { return "the configuration is valid" }

func (v specValidator) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (v specValidator) ValidateResource(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	cfg, diags := v.spec.load(ctx, req.Config)
	if diags.HasError() {
		// the attribute validators report what is wrong with the values
		return
	}
	resp.Diagnostics.Append(v.spec.ValidateConfig(ctx, cfg)...)
}

type getter interface {
	GetAttribute(ctx context.Context, p path.Path, target any) diag.Diagnostics
}

type setter interface {
	SetAttribute(ctx context.Context, p path.Path, val any) diag.Diagnostics
}

// emptyValue returns a null value of the type of the attribute.
func (a Attr) target() any {
	switch a.Kind {
	case Int:
		return &types.Int64{}
	case Float:
		return &types.Float64{}
	case Bool:
		return &types.Bool{}
	case StringSet, IntSet, NestedSet:
		return &types.Set{}
	case StringList, IntList, NestedList, IntLists, StringLists:
		return &types.List{}
	case StringMap:
		return &types.Map{}
	}
	return &types.String{}
}

func deref(t any) attr.Value {
	switch v := t.(type) {
	case *types.String:
		return *v
	case *types.Int64:
		return *v
	case *types.Float64:
		return *v
	case *types.Bool:
		return *v
	case *types.Set:
		return *v
	case *types.List:
		return *v
	case *types.Map:
		return *v
	}
	return nil
}

// load reads the values of all attributes.
func (s *Spec) load(ctx context.Context, g getter) (Values, diag.Diagnostics) {
	var diags diag.Diagnostics
	out := Values{}
	get := func(name string, target any) {
		diags.Append(g.GetAttribute(ctx, path.Root(name), target)...)
		out[name] = deref(target)
	}
	get("id", &types.String{})
	for _, a := range s.Attrs {
		get(a.Name, a.target())
	}
	if s.Tags {
		get(tagsKey, &types.Set{})
		get(tagsAllKey, &types.Set{})
	}
	if s.CustomFields {
		get(customFieldsKey, &types.Map{})
	}
	return out, diags
}

// store writes the values to the state.
func (s *Spec) store(ctx context.Context, st setter, vals Values) diag.Diagnostics {
	var diags diag.Diagnostics
	for name, v := range vals {
		diags.Append(st.SetAttribute(ctx, path.Root(name), v)...)
	}
	return diags
}

func stringSetValues(v attr.Value) []string {
	set, ok := v.(types.Set)
	if !ok || set.IsNull() || set.IsUnknown() {
		return nil
	}
	var out []string
	for _, e := range set.Elements() {
		if s, ok := e.(types.String); ok {
			out = append(out, s.ValueString())
		}
	}
	return out
}

func stringMapValues(v attr.Value) (map[string]string, bool) {
	m, ok := v.(types.Map)
	if !ok || m.IsNull() || m.IsUnknown() {
		return nil, false
	}
	out := make(map[string]string, len(m.Elements()))
	for k, e := range m.Elements() {
		if s, ok := e.(types.String); ok && !s.IsNull() {
			out[k] = s.ValueString()
		}
	}
	return out, true
}

var (
	slugSpecial    = regexp.MustCompile(`[^\w\s-]`)
	slugWhitespace = regexp.MustCompile(`[\s-]+`)
)

// Slug turns a name into a slug the way NetBox does.
func Slug(name string) string {
	result := slugSpecial.ReplaceAllString(name, "")
	result = slugWhitespace.ReplaceAllString(result, "-")
	return strings.ToLower(strings.Trim(result, "-"))
}

// body builds the request body from the planned values. prior is nil on create.
func (r *Resource) body(ctx context.Context, plan, prior Values) (map[string]any, error) {
	body := map[string]any{}
	virtual := r.spec.virtualAttrs()
	for _, a := range r.spec.Attrs {
		if virtual[a.Name] || a.NoSend || a.Local || (a.Computed && !a.Optional && !a.Required && a.Default == nil) {
			continue
		}
		if a.ephemeral && (plan[a.Name] == nil || plan[a.Name].IsNull() || plan[a.Name].IsUnknown()) {
			// a write-only value is only sent when it is configured, and never cleared
			continue
		}
		if a.WriteOnly && (plan[a.Name] == nil || plan[a.Name].IsNull()) {
			// NetBox rejects null for a write-only flag, and there is nothing to clear
			continue
		}
		var priorValue attr.Value
		if prior != nil {
			priorValue = prior[a.Name]
			if priorValue == nil {
				priorValue = types.StringNull()
			}
		}
		v, ok, err := a.toJSON(plan[a.Name], priorValue)
		if err != nil {
			return nil, err
		}
		if ok {
			body[a.key()] = v
		}
	}

	r.spec.scopeBody(plan, body)

	if r.spec.SlugFrom != "" {
		if slug, ok := plan["slug"].(types.String); ok && (slug.IsNull() || slug.IsUnknown()) {
			if name, ok := plan[r.spec.SlugFrom].(types.String); ok && !name.IsNull() && !name.IsUnknown() {
				body["slug"] = Slug(name.ValueString())
			}
		}
	}

	if r.spec.Tags {
		names := stringSetValues(plan[tagsAllKey])
		refs := make([]netboxapi.TagRef, 0, len(names))
		for _, n := range names {
			ref, err := r.state.TagRef(ctx, n)
			if err != nil {
				return nil, err
			}
			refs = append(refs, ref)
		}
		body["tags"] = refs
	}

	if r.spec.CustomFields {
		if cf, ok := stringMapValues(plan[customFieldsKey]); ok && len(cf) > 0 {
			m := make(map[string]any, len(cf))
			for k, v := range cf {
				m[k] = v
			}
			body["custom_fields"] = m
		}
		// A field that is only missing from the configuration is not managed any more and keeps its
		// value in NetBox. State written by older versions holds the values of fields the
		// configuration never mentioned, so clearing them would lose data. A field is cleared by
		// setting it to "".
	}

	if r.spec.ModifyBody != nil {
		if err := r.spec.ModifyBody(ctx, plan, prior, body); err != nil {
			return nil, err
		}
	}
	return body, nil
}

// stateFromObject converts an API response into attribute values. prior holds the values of the
// plan or state; adopt tells to take over values of attributes that were not set, as when reading
// the current state of the object.
func (r *Resource) stateFromObject(ctx context.Context, obj map[string]any, prior Values, adopt bool) (Values, error) {
	out := Values{}

	id, ok := intFromJSON(obj["id"])
	if !ok {
		return nil, fmt.Errorf("the response has no id")
	}
	out["id"] = types.StringValue(strconv.FormatInt(id, 10))

	virtual := r.spec.virtualAttrs()
	for _, a := range r.spec.Attrs {
		p := prior[a.Name]
		switch {
		case virtual[a.Name]:
			continue
		case a.ephemeral, woInUse(prior, a):
			// never kept in the state
			out[a.Name] = nullOf(a)
		case a.WriteOnly || a.Local:
			if p == nil || p.IsUnknown() {
				out[a.Name] = nullOf(a)
			} else {
				out[a.Name] = p
			}
		case !adopt && !a.Computed && a.Default == nil && (p == nil || p.IsNull()):
			out[a.Name] = nullOf(a)
		default:
			out[a.Name] = a.fromJSON(a.pick(obj), p)
		}
	}

	r.spec.scopeState(obj, prior, out)

	if r.spec.Tags {
		var names []string
		if list, ok := obj["tags"].([]any); ok {
			for _, t := range list {
				if m, ok := t.(map[string]any); ok {
					if n, ok := m["name"].(string); ok {
						names = append(names, n)
					}
				}
			}
		}
		configured := map[string]bool{}
		for _, n := range stringSetValues(prior[tagsKey]) {
			configured[n] = true
		}
		all := make([]attr.Value, 0, len(names))
		own := make([]attr.Value, 0, len(names))
		for _, n := range names {
			all = append(all, types.StringValue(n))
			if r.spec.NoDefaultTags || !r.state.DefaultTags[n] || configured[n] {
				own = append(own, types.StringValue(n))
			}
		}
		out[tagsAllKey], _ = types.SetValue(types.StringType, all)
		if len(own) == 0 && (prior[tagsKey] == nil || prior[tagsKey].IsNull()) {
			out[tagsKey] = types.SetNull(types.StringType)
		} else {
			out[tagsKey], _ = types.SetValue(types.StringType, own)
		}
	}

	if r.spec.CustomFields {
		only, set := stringMapValues(prior[customFieldsKey])
		fieldTypes, err := customFieldTypes(ctx, r.state, obj, only)
		if err != nil {
			return nil, err
		}
		fields := customFieldsFromObject(obj["custom_fields"], fieldTypes, only, !set, !adopt)
		out[customFieldsKey] = customFieldMap(fields, prior[customFieldsKey])
	}

	if r.spec.ModifyState != nil {
		if err := r.spec.ModifyState(ctx, obj, prior, out); err != nil {
			return nil, err
		}
	}
	if r.spec.Finish != nil {
		if err := r.spec.Finish(ctx, r.state, obj, prior, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func nullOf(a Attr) attr.Value {
	switch a.Kind {
	case Int:
		return types.Int64Null()
	case Float:
		return types.Float64Null()
	case Bool:
		return types.BoolNull()
	case StringSet, IntSet, StringList, IntList, NestedSet, NestedList, IntLists, StringLists:
		return a.nullCollection()
	case StringMap:
		return types.MapNull(types.StringType)
	}
	return types.StringNull()
}

func (r *Resource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || r.state == nil {
		return
	}
	if d := r.checkVersion(ctx, req); d.HasError() {
		resp.Diagnostics.Append(d...)
		return
	}
	if d := r.checkNoClear(ctx, req); d.HasError() {
		resp.Diagnostics.Append(d...)
		return
	}
	r.planWriteOnlyTwins(ctx, req, resp)
	if r.spec.ModifyPlan != nil {
		config, diags := r.spec.load(ctx, req.Config)
		resp.Diagnostics.Append(diags...)
		plan, diags := r.spec.load(ctx, req.Plan)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
		var prior Values
		if !req.State.Raw.IsNull() {
			if p, d := r.spec.load(ctx, req.State); !d.HasError() {
				prior = p
			}
		}
		for name, v := range r.spec.ModifyPlan(config, plan, prior) {
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root(name), v)...)
		}
	}
	if !r.spec.Tags {
		return
	}
	var tags types.Set
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root(tagsKey), &tags)...)
	if resp.Diagnostics.HasError() {
		return
	}
	unknownElem := false
	for _, e := range tags.Elements() {
		if e.IsUnknown() {
			unknownElem = true
		}
	}
	if tags.IsUnknown() || unknownElem {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root(tagsAllKey), types.SetUnknown(types.StringType))...)
		return
	}
	seen := map[string]bool{}
	var elems []attr.Value
	add := func(n string) {
		if !seen[n] {
			seen[n] = true
			elems = append(elems, types.StringValue(n))
		}
	}
	for _, n := range stringSetValues(tags) {
		add(n)
	}
	if !r.spec.NoDefaultTags {
		for n := range r.state.DefaultTags {
			add(n)
		}
	}
	all, _ := types.SetValue(types.StringType, elems)
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root(tagsAllKey), all)...)
}

func (r *Resource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if notConfigured(&resp.Diagnostics, r.state) {
		return
	}
	if r.spec.OneAtATime {
		defer r.state.LockWrites(r.spec.TypeName)()
	}
	plan, diags := r.spec.load(ctx, req.Plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	body, err := r.body(ctx, r.configured(ctx, req.Config, plan), nil)
	if err != nil {
		resp.Diagnostics.AddError("Could not build the request", err.Error())
		return
	}

	// Once the object exists its id goes into the state. When a later step fails Terraform then
	// knows the object (it is marked as tainted) and removes it, instead of leaving it behind.
	remember := func(id int64) {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), types.StringValue(strconv.FormatInt(id, 10)))...)
	}

	var obj *map[string]any
	if r.spec.Allocate != nil {
		obj, err = r.allocate(ctx, req.Config, plan, body, remember)
	} else {
		obj, err = netboxapi.Create[map[string]any](ctx, r.state.Rest, r.spec.Path, body, r.query)
		if err == nil {
			if id, ok := intFromJSON((*obj)["id"]); ok {
				remember(id)
			}
		}
	}
	if err != nil {
		detail := err.Error()
		if netboxapi.MaybeProcessed(err) {
			// Terraform does not know the object, so the next apply would create it a second time or
			// fail because it already exists.
			detail += "\n\nThe connection failed after the request was sent, so Netbox may have created the object anyway. Check Netbox before you apply again. When the object is there, import it with `terraform import` or delete it."
		}
		resp.Diagnostics.AddError("Could not create "+r.spec.TypeName, detail)
		return
	}

	if obj, err = r.afterWrite(ctx, obj, plan, nil); err != nil {
		resp.Diagnostics.AddError("Could not create "+r.spec.TypeName, err.Error())
		return
	}
	if obj, err = r.reload(ctx, obj); err != nil {
		resp.Diagnostics.AddError("Could not read the created object", err.Error())
		return
	}

	vals, err := r.stateFromObject(ctx, *obj, plan, false)
	if err != nil {
		resp.Diagnostics.AddError("Could not read the created object", err.Error())
		return
	}
	resp.Diagnostics.Append(r.spec.store(ctx, &resp.State, vals)...)
	resp.Diagnostics.Append(r.rememberCustomFields(ctx, req.Config, resp.Private)...)
	if r.spec.CheckWritten != nil {
		if err := r.spec.CheckWritten(plan, *obj); err != nil {
			resp.Diagnostics.AddError("NetBox changed what was written to "+r.spec.TypeName, err.Error())
		}
	}
}

// customFieldsReadKey is the private state that tells whether custom_fields is left out of the
// configuration, so that the state only shows what NetBox has.
const customFieldsReadKey = "custom_fields_read"

type privateSetter interface {
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

// rememberCustomFields records whether the configuration has custom_fields. The state alone does not
// tell, and a read needs to know: fields that are not in the configuration are only taken over when
// none are managed.
func (r *Resource) rememberCustomFields(ctx context.Context, cfg getter, private privateSetter) diag.Diagnostics {
	if !r.spec.CustomFields {
		return nil
	}
	var cf types.Map
	if diags := cfg.GetAttribute(ctx, path.Root(customFieldsKey), &cf); diags.HasError() {
		return diags
	}
	return private.SetKey(ctx, customFieldsReadKey, []byte(strconv.FormatBool(cf.IsNull())))
}

// afterWrite runs the hook that follows a write and reads the object again when it changed it.
func (r *Resource) afterWrite(ctx context.Context, obj *map[string]any, plan, prior Values) (*map[string]any, error) {
	if r.spec.AfterWrite == nil {
		return obj, nil
	}
	id, ok := intFromJSON((*obj)["id"])
	if !ok {
		return obj, nil
	}
	changed, err := r.spec.AfterWrite(ctx, r.state, id, plan, prior)
	if err != nil || !changed {
		return obj, err
	}
	return netboxapi.Get[map[string]any](ctx, r.state.Rest, r.spec.Path, id, r.query)
}

// reload reads the object again after it was written, when the spec asks for it. The response to a
// write is not always the same as what a read returns: NetBox 4.4 for example reports the end of every
// range of a VLAN group one too low. The state must hold what a read returns, or the next refresh
// shows a change.
func (r *Resource) reload(ctx context.Context, obj *map[string]any) (*map[string]any, error) {
	id, ok := intFromJSON((*obj)["id"])
	if !ok || (!r.spec.Reload && !r.missingReadOnly(*obj)) {
		return obj, nil
	}
	return netboxapi.Get[map[string]any](ctx, r.state.Rest, r.spec.Path, id, r.query)
}

// missingReadOnly reports whether the response to a write leaves out a read-only attribute. NetBox
// only adds some fields, for example the counts of related objects, to what it returns on a read.
func (r *Resource) missingReadOnly(obj map[string]any) bool {
	for _, a := range r.spec.Attrs {
		if !a.Computed || a.Optional || a.Required || a.Local || a.WriteOnly {
			continue
		}
		key := a.Key
		if key == "" {
			key = a.Name
		}
		if _, ok := obj[key]; !ok {
			return true
		}
	}
	return false
}

// allocate lets NetBox pick the object and then sets all attributes with an update.
func (r *Resource) allocate(ctx context.Context, cfg getter, plan Values, body map[string]any, remember func(id int64)) (*map[string]any, error) {
	picked, err := r.spec.Allocate(ctx, r.state, plan, body)
	if err != nil {
		return nil, err
	}
	id, ok := intFromJSON(picked["id"])
	if !ok {
		return nil, fmt.Errorf("the response has no id")
	}
	remember(id)
	prior, err := r.stateFromObject(ctx, picked, plan, true)
	if err != nil {
		return nil, err
	}
	update, err := r.body(ctx, r.configured(ctx, cfg, plan), prior)
	if err != nil {
		return nil, err
	}
	if r.spec.Put {
		return netboxapi.Update[map[string]any](ctx, r.state.Rest, r.spec.Path, id, update, r.query)
	}
	return netboxapi.Patch[map[string]any](ctx, r.state.Rest, r.spec.Path, id, update, r.query)
}

func (r *Resource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if notConfigured(&resp.Diagnostics, r.state) {
		return
	}
	prior, diags := r.spec.load(ctx, req.State)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	if r.spec.CustomFields {
		readOnly, diags := req.Private.GetKey(ctx, customFieldsReadKey)
		resp.Diagnostics.Append(diags...)
		if string(readOnly) == "true" {
			// nothing is managed, so the state shows every field that has a value now
			prior[customFieldsKey] = types.MapNull(types.StringType)
		}
	}

	id, err := strconv.ParseInt(prior["id"].(types.String).ValueString(), 10, 64)
	if err != nil {
		resp.Diagnostics.AddError("Invalid ID", fmt.Sprintf("%q is not a number", prior["id"]))
		return
	}

	obj, err := netboxapi.Get[map[string]any](ctx, r.state.Rest, r.spec.Path, id, r.query)
	if err != nil {
		if netboxapi.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Could not read "+r.spec.TypeName, err.Error())
		return
	}

	vals, err := r.stateFromObject(ctx, *obj, prior, true)
	if err != nil {
		resp.Diagnostics.AddError("Could not read the object", err.Error())
		return
	}
	resp.Diagnostics.Append(r.spec.store(ctx, &resp.State, vals)...)
}

func (r *Resource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if notConfigured(&resp.Diagnostics, r.state) {
		return
	}
	if r.spec.OneAtATime {
		defer r.state.LockWrites(r.spec.TypeName)()
	}
	plan, diags := r.spec.load(ctx, req.Plan)
	resp.Diagnostics.Append(diags...)
	prior, diags := r.spec.load(ctx, req.State)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	id, err := strconv.ParseInt(prior["id"].(types.String).ValueString(), 10, 64)
	if err != nil {
		resp.Diagnostics.AddError("Invalid ID", err.Error())
		return
	}

	body, err := r.body(ctx, r.configured(ctx, req.Config, plan), prior)
	if err != nil {
		resp.Diagnostics.AddError("Could not build the request", err.Error())
		return
	}

	var obj *map[string]any
	if r.spec.Put {
		obj, err = netboxapi.Update[map[string]any](ctx, r.state.Rest, r.spec.Path, id, body, r.query)
	} else {
		obj, err = netboxapi.Patch[map[string]any](ctx, r.state.Rest, r.spec.Path, id, body, r.query)
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not update "+r.spec.TypeName, err.Error())
		return
	}

	if obj, err = r.afterWrite(ctx, obj, plan, prior); err != nil {
		resp.Diagnostics.AddError("Could not update "+r.spec.TypeName, err.Error())
		return
	}
	if obj, err = r.reload(ctx, obj); err != nil {
		resp.Diagnostics.AddError("Could not read the updated object", err.Error())
		return
	}

	vals, err := r.stateFromObject(ctx, *obj, plan, false)
	if err != nil {
		resp.Diagnostics.AddError("Could not read the updated object", err.Error())
		return
	}
	resp.Diagnostics.Append(r.spec.store(ctx, &resp.State, vals)...)
	resp.Diagnostics.Append(r.rememberCustomFields(ctx, req.Config, resp.Private)...)
	if r.spec.CheckWritten != nil {
		if err := r.spec.CheckWritten(plan, *obj); err != nil {
			resp.Diagnostics.AddError("NetBox changed what was written to "+r.spec.TypeName, err.Error())
		}
	}
}

func (r *Resource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if notConfigured(&resp.Diagnostics, r.state) {
		return
	}
	if r.spec.OneAtATime {
		defer r.state.LockWrites(r.spec.TypeName)()
	}
	var idStr types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &idStr)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id, err := strconv.ParseInt(idStr.ValueString(), 10, 64)
	if err != nil {
		resp.Diagnostics.AddError("Invalid ID", err.Error())
		return
	}
	if r.spec.BeforeDelete != nil {
		state, diags := r.spec.load(ctx, req.State)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
		if err := r.spec.BeforeDelete(ctx, r.state, id, state); err != nil {
			resp.Diagnostics.AddError("Could not delete "+r.spec.TypeName, err.Error())
			return
		}
	}
	if err := netboxapi.Delete(ctx, r.state.Rest, r.spec.Path, id); err != nil && !netboxapi.IsNotFound(err) {
		resp.Diagnostics.AddError("Could not delete "+r.spec.TypeName, err.Error())
	}
}

func (r *Resource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if r.spec.ImportID != nil {
		id, attrs, err := r.spec.ImportID(req.ID)
		if err != nil {
			resp.Diagnostics.AddError("Invalid import ID", err.Error())
			return
		}
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
		for k, v := range attrs {
			resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(k), v)...)
		}
		return
	}
	if _, err := strconv.ParseInt(req.ID, 10, 64); err != nil {
		id, err := r.importByName(ctx, req.ID)
		if err != nil {
			resp.Diagnostics.AddError("Invalid import ID", err.Error())
			return
		}
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
}

// lookupField returns the API field that an import ID that is not a number is matched with: the
// slug when the object has one, otherwise the name.
func (s *Spec) lookupField() string {
	for _, want := range []string{"slug", "name"} {
		for _, a := range s.Attrs {
			if a.Name == want && a.Kind == String {
				if a.Key != "" {
					return a.Key
				}
				return a.Name
			}
		}
	}
	return ""
}

// importByName finds the numeric ID of the object whose slug or name is the import ID.
func (r *Resource) importByName(ctx context.Context, name string) (string, error) {
	field := r.spec.lookupField()
	if field == "" || r.state == nil {
		return "", fmt.Errorf("%q is not a number", name)
	}
	// Two results are enough to know that the name is not unique.
	found, err := netboxapi.List[map[string]any](ctx, r.state.Rest, r.spec.Path, url.Values{field: {name}, "limit": {"2"}})
	if err != nil {
		return "", fmt.Errorf("could not look up %s %q: %w", field, name, err)
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf("no %s found with %s %q", r.spec.TypeName, field, name)
	case 1:
		id, ok := intFromJSON(found[0]["id"])
		if !ok {
			return "", fmt.Errorf("the %s with %s %q has no ID", r.spec.TypeName, field, name)
		}
		return strconv.FormatInt(id, 10), nil
	default:
		return "", fmt.Errorf("more than one %s has %s %q, import it by its numeric ID", r.spec.TypeName, field, name)
	}
}

// requiredWith is the validator for an attribute that needs another one: when attr is set in the
// configuration, other has to be set too. Zero values do not count as set, on either side.
type requiredWith struct {
	attr, other string
	zero        map[string]bool
	// realOther is set when other cannot hold 0 or "" as a real value (an ID, a unit), so a zero value
	// does not satisfy the rule.
	realOther bool
}

func (v requiredWith) Description(context.Context) string {
	return fmt.Sprintf("%s requires %s", v.attr, v.other)
}

func (v requiredWith) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v requiredWith) ValidateResource(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var obj map[string]tftypes.Value
	if err := req.Config.Raw.As(&obj); err != nil {
		return
	}
	a, b := obj[v.attr], obj[v.other]
	if !a.IsKnown() || !isSetValue(a, v.zero[v.attr]) {
		return
	}
	// a switch that is off needs nothing else
	if a.Type().Is(tftypes.Bool) {
		var on bool
		if a.As(&on) == nil && !on {
			return
		}
	}
	if !b.IsKnown() {
		return
	}
	if b.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root(v.attr), "Missing attribute configuration", fmt.Sprintf("Attribute %q must be specified when %q is specified", v.other, v.attr))
		return
	}
	// An ID of 0 or an empty unit does not satisfy the rule. The API treats it as not set, so NetBox
	// would clear what needs it, and the next plan would differ. A configuration generated from an
	// object that has none writes exactly this. A number such as a length can really be 0, so it is
	// left alone.
	if v.realOther && !isSetValue(b, true) {
		resp.Diagnostics.AddAttributeError(path.Root(v.attr), "Missing attribute configuration", fmt.Sprintf("Attribute %q must be set to a real value (not 0 or \"\") when %q is specified", v.other, v.attr))
	}
}

// configured returns the planned values, except that custom fields are the ones in the
// configuration. Custom fields that only exist in the state were not asked for, and the field
// may not exist any more.
func (r *Resource) configured(ctx context.Context, cfg getter, plan Values) Values {
	out := make(Values, len(plan))
	for k, v := range plan {
		out[k] = v
	}
	// write-only values are only in the configuration
	for _, a := range r.spec.Attrs {
		if !a.ephemeral {
			continue
		}
		var v types.String
		if diags := cfg.GetAttribute(ctx, path.Root(a.Name), &v); !diags.HasError() {
			out[a.Name] = v
		}
	}
	if !r.spec.CustomFields {
		return out
	}
	var cf types.Map
	if diags := cfg.GetAttribute(ctx, path.Root(customFieldsKey), &cf); diags.HasError() {
		return out
	}
	out[customFieldsKey] = cf
	return out
}

// defaultIsZero tells whether the default of an attribute is the zero value of its type.
func defaultIsZero(d any) bool {
	switch x := d.(type) {
	case bool:
		return !x
	case string:
		return x == ""
	case int64:
		return x == 0
	case int:
		return x == 0
	case float64:
		return x == 0
	}
	return false
}

// checkNoClear refuses a plan that removes an attribute NetBox cannot clear once it is set, so that
// the error comes before anything is applied.
func (r *Resource) checkNoClear(ctx context.Context, req resource.ModifyPlanRequest) diag.Diagnostics {
	var diags diag.Diagnostics
	if req.State.Raw.IsNull() {
		return diags
	}
	for _, a := range r.spec.Attrs {
		if !a.NoClear {
			continue
		}
		var config, state attr.Value
		var read diag.Diagnostics
		switch a.Kind {
		case Int:
			var c, s types.Int64
			read.Append(req.Config.GetAttribute(ctx, path.Root(a.Name), &c)...)
			read.Append(req.State.GetAttribute(ctx, path.Root(a.Name), &s)...)
			config, state = c, s
		default: // String
			var c, s types.String
			read.Append(req.Config.GetAttribute(ctx, path.Root(a.Name), &c)...)
			read.Append(req.State.GetAttribute(ctx, path.Root(a.Name), &s)...)
			config, state = c, s
		}
		diags.Append(read...)
		if read.HasError() || config.IsUnknown() || isZero(state) || !isZero(config) {
			continue
		}
		diags.AddAttributeError(path.Root(a.Name), "NetBox cannot clear "+a.Name,
			fmt.Sprintf("NetBox does not let %s be removed once it is set. Keep a value for it, or replace the object to remove it.", a.Name))
	}
	return diags
}

// planWriteOnlyTwins plans a secret as null while its write-only twin is in use, because then the
// state never holds it.
func (r *Resource) planWriteOnlyTwins(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	for _, a := range r.spec.Attrs {
		if !a.WriteOnlyTwin {
			continue
		}
		var version types.Int64
		resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root(a.Name+woVersionSuffix), &version)...)
		if resp.Diagnostics.HasError() || version.IsNull() {
			continue
		}
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root(a.Name), nullOf(a))...)
	}
}
