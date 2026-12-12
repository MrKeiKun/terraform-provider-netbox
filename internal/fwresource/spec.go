// Package fwresource implements NetBox resources and data sources for the Terraform Plugin
// Framework from a declarative description. Nearly every NetBox object is created, read, updated and
// deleted the same way, so a Spec says which attributes there are and how they map to the REST API,
// and this package does the rest.
package fwresource

import (
	"context"
	"fmt"

	"github.com/MrKeiKun/terraform-provider-netbox/internal/providerstate"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
)

// Kind is the type of an attribute.
type Kind int

const (
	String Kind = iota
	Int
	Float
	Bool
	StringSet
	StringList
	IntSet
	IntList
	// JSON is a string attribute that holds a JSON document. It is sent as JSON and compared by content.
	JSON
	// NestedSet and NestedList hold objects whose attributes are described by Sub. Required nested
	// attributes are written as blocks, computed ones as attributes.
	NestedSet
	NestedList
	// StringMap is a map of strings.
	StringMap
	// IntLists and StringLists are lists of lists of numbers or strings.
	IntLists
	StringLists
)

// Attr describes one attribute of a resource and the field it maps to in the REST API.
type Attr struct {
	Name        string
	Kind        Kind
	Description string

	Required  bool
	Optional  bool
	Computed  bool
	Sensitive bool
	ForceNew  bool

	// Deprecated holds the deprecation message, if the attribute is deprecated.
	Deprecated string

	// Key is the field in the REST API. It defaults to Name.
	Key string
	// WriteOnly attributes are sent to NetBox but never read back, for example passwords.
	WriteOnly bool
	// Volatile marks an Optional and Computed attribute whose value is not kept from the state: it
	// is unknown in a plan with changes when it is not configured.
	Volatile bool
	// Local attributes only exist in Terraform: they are never sent to NetBox and never read back.
	Local bool
	// WriteOnlyTwin adds two attributes next to a secret: <name>_wo, which is sent to NetBox like the
	// secret but never kept in the plan or state (Terraform 1.11 or later), and <name>_wo_version,
	// which is changed to send a new value. While the version is set the secret is not kept in the
	// state either, even when NetBox returns it.
	WriteOnlyTwin bool
	// ephemeral is set on the <name>_wo attribute that WriteOnlyTwin adds.
	ephemeral bool
	// NoSend attributes are read from NetBox but never sent.
	NoSend bool

	// Ref marks an Int, IntSet or IntList that holds the IDs of other objects. 0 means no object.
	Ref bool
	// CaseInsensitive treats values that only differ in case as equal.
	CaseInsensitive bool
	// Normalize turns a String, or an element of a StringSet or StringList, into the form NetBox
	// stores. A value NetBox returns that has the same form as the configured one keeps the configured
	// spelling, so that NetBox writing it its own way is no change.
	Normalize func(string) string
	// Format checks a String in the plan, so that a value NetBox would refuse is an error before
	// anything is applied.
	Format func(string) error
	// NoClear marks an optional attribute that NetBox cannot clear once it is set. Removing it from
	// the configuration is an error in the plan instead of a failed apply. It is for Int and String
	// attributes.
	NoClear bool
	// LooseJSON sends a string that holds valid JSON as JSON and any other string as it is.
	LooseJSON bool
	// Zero makes a missing value read as the zero value instead of null (data sources).
	Zero bool
	// Time compares the value as a point in time, so that different spellings of it are the same.
	Time bool
	// OmitZero leaves the field out when the attribute is 0, for numbers where 0 is not a valid value.
	OmitZero bool
	// Nullable fields accept null, which is how they are cleared.
	Nullable bool
	// NoZero turns off the default of an optional attribute (empty string, 0, false, empty set).
	// Without it, an optional attribute that is not set reads as that zero value, like in the SDKv2 provider.
	NoZero bool

	// Default is the value used when the attribute is not set: a string, int64, float64 or bool.
	Default any

	OneOf  []string // allowed values of a String
	MinLen int      // minimal length of a String
	MaxLen int      // maximal length of a String
	Min    *int64   // minimal value of an Int
	Max    *int64   // maximal value of an Int
	Regex  string   // pattern a String must match

	// ElemOneOf lists the allowed values of the elements of a set or list of strings.
	ElemOneOf []string

	// Query is the query parameter a data source filter is sent as. It defaults to the API field.
	Query string
	// Path is the path to the field in the REST API, when it is not a field of the object itself: the
	// names of nested objects, and [0] for the first element of a list.
	Path []string
	// IPOnly strips the prefix length of an address.
	IPOnly bool
	// Pairs reads a list of [start, end] pairs as objects with a start and an end.
	Pairs bool
	// ElemKey is the field of the elements of a StringSet, StringList, IntSet or IntList to use when
	// the API returns objects, for example name for tags.
	ElemKey string

	// Sub describes the attributes of the objects in a NestedSet or NestedList.
	Sub []Attr

	// zero is set by withZeroDefaults.
	zero bool
}

func (a Attr) key() string {
	if a.Key != "" {
		return a.Key
	}
	return a.Name
}

// Values holds the values of the attributes of an object by attribute name.
type Values map[string]attr.Value

// Spec describes a resource.
type Spec struct {
	// TypeName is the full name of the resource, for example netbox_manufacturer.
	TypeName    string
	Description string
	// Deprecated holds the deprecation message when the whole resource is deprecated.
	Deprecated string
	// MoveFrom lists the names of resources that have the same attributes, so that a moved block can turn
	// them into this one without replacing the object.
	MoveFrom []string
	// SinceVersion is the first NetBox version that has the object type, for example "4.5.0".
	SinceVersion string
	// Since maps attributes to the first NetBox version that has the field they map to. Setting such an
	// attribute on an older NetBox is an error, since NetBox would ignore the field.
	Since map[string]string
	// Path is the API collection, for example "dcim/manufacturers/".
	Path    string
	Version int64
	Attrs   []Attr

	// Tags adds the tags and tags_all attributes.
	Tags bool
	// CustomFields adds the custom_fields attribute.
	CustomFields bool
	// SlugFrom names the attribute a slug is generated from when none is given.
	SlugFrom string
	// Scopes map groups of attributes to the type and ID fields NetBox uses for an object of any type.
	Scopes []Scope

	// NoDefaultTags keeps the default tags of the provider off the object, as for tags themselves.
	NoDefaultTags bool
	// OneAtATime sends the creates, updates and deletes of this resource one after another. It is for
	// objects that NetBox gets wrong when several of them are written at the same moment.
	OneAtATime bool
	// Put updates with PUT instead of PATCH.
	Put bool

	ExactlyOneOf [][]string
	AtLeastOneOf [][]string
	// Conflicts lists groups of attributes of which at most one may be set.
	Conflicts [][]string
	// SameValues lists pairs of attributes that name the same thing, an old name and a new one. When
	// both are written they must have the same value.
	SameValues [][]string
	// RequiredWith lists pairs of attributes: when the first is set, the second must be set too.
	// Groups of any other size are ignored.
	RequiredWith [][]string

	// ModifyBody changes the request body, which already holds the fields of all attributes.
	// prior is nil on create.
	ModifyBody func(ctx context.Context, plan, prior Values, body map[string]any) error
	// Allocate replaces the POST of a create for objects that NetBox picks itself, for example the
	// next free IP address. It gets the request body of the attributes and returns the new object.
	// A normal update with all attributes follows.
	Allocate func(ctx context.Context, st *providerstate.State, plan Values, body map[string]any) (map[string]any, error)
	// Upgraders turn the raw state of an older schema version into the state of the current
	// version, keyed by the old version.
	Upgraders map[int64]func(ctx context.Context, state map[string]any) (map[string]any, error)
	// AfterWrite runs after an object was created (prior is nil) or updated. It tells whether it
	// changed the object, which is then read again.
	AfterWrite func(ctx context.Context, st *providerstate.State, id int64, plan, prior Values) (bool, error)
	// BeforeDelete runs before an object is deleted.
	BeforeDelete func(ctx context.Context, st *providerstate.State, id int64, state Values) error
	// Finish changes the values after they were taken from the API response. Unlike ModifyState it
	// can call the API.
	Finish func(ctx context.Context, st *providerstate.State, obj map[string]any, prior, out Values) error
	// ImportID splits an import ID into the ID of the object and the values of attributes that
	// cannot be read from the API (Int and String values only).
	ImportID func(id string) (objectID string, attrs map[string]any, err error)
	// Reload reads the object again after a write. The response to a write is the same as what a read
	// returns for almost every object, so the state is taken from it and the extra request is saved.
	// Set it for an object whose response differs, for example one that reports a value wrongly on
	// some NetBox versions. The state must hold what a read returns, or the next refresh shows a change.
	Reload bool
	// CheckWritten runs after an object was created or updated, with the plan and what NetBox returned. It
	// reports a value that NetBox changed, which the plan could not know. The state then holds what
	// NetBox has, and the error tells what to change in the configuration.
	CheckWritten func(plan Values, obj map[string]any) error
	// ValidateConfig checks the configuration as a whole, for a rule that the attribute validators cannot
	// say. Values that are not known yet are unknown in config, and the check has to leave them alone.
	ValidateConfig func(ctx context.Context, config Values) diag.Diagnostics
	// ModifyPlan returns planned values to replace, given the configuration, the plan and the state (nil while the object is created). It lets a
	// computed attribute become null when nothing in the configuration can set it any more.
	ModifyPlan func(config, plan, prior Values) map[string]attr.Value
	// ModifyState changes the values taken from the API response before they go into the state.
	ModifyState func(ctx context.Context, obj map[string]any, prior Values, out Values) error
}

// emptyCollection marks the default of a set or list attribute: the empty collection.
type emptyCollection struct{}

// zeroDefault tells whether an attribute reads as its zero value while it is not set.
func (a Attr) zeroDefault() bool {
	return a.Optional && !a.Required && !a.Computed && a.Default == nil && !a.NoZero && !a.WriteOnly && !a.Local && !a.ephemeral && a.Kind != JSON && a.Kind != NestedSet && a.Kind != NestedList
}

// zeroIsUnset tells whether the attribute with this name reads as 0 or "" while it is not set and
// cannot have that as a real value: an ID of another object, or a text such as a unit.
func (s *Spec) zeroIsUnset(name string) bool {
	for _, a := range s.Attrs {
		if a.Name == name {
			return a.zero && (a.Kind == String || (a.Kind == Int && a.Ref))
		}
	}
	return false
}

// withZeroDefaults returns a copy of the spec in which optional attributes that are not set read as
// their zero value: an empty string, 0, false or an empty set. Terraform could not tell these from
// unset attributes with the SDKv2 provider either, and the API reports them this way.
func (s *Spec) withZeroDefaults() *Spec {
	c := *s
	c.Attrs = make([]Attr, len(s.Attrs))
	for i, a := range s.Attrs {
		if a.zeroDefault() {
			a.Computed = true
			switch a.Kind {
			case String:
				a.Default = ""
			case Int:
				a.Default = int64(0)
			case Float:
				a.Default = float64(0)
			case Bool:
				a.Default = false
			default:
				a.Default = emptyCollection{}
			}
			a.zero = true
		}
		c.Attrs[i] = a
	}
	return &c
}

// woSuffix and woVersionSuffix name the attributes WriteOnlyTwin adds.
const (
	woSuffix        = "_wo"
	woVersionSuffix = "_wo_version"
)

// withWriteOnlyTwins adds the <name>_wo and <name>_wo_version attributes of every attribute with
// WriteOnlyTwin. They come after all other attributes, so that a configured <name>_wo is what is sent.
func (s *Spec) withWriteOnlyTwins() *Spec {
	c := *s
	c.Attrs = append([]Attr(nil), s.Attrs...)
	c.Conflicts = append([][]string(nil), s.Conflicts...)
	c.RequiredWith = append([][]string(nil), s.RequiredWith...)
	for _, a := range s.Attrs {
		if !a.WriteOnlyTwin {
			continue
		}
		c.Attrs = append(c.Attrs,
			Attr{
				Name:        a.Name + woSuffix,
				Kind:        String,
				Optional:    true,
				Sensitive:   true,
				Key:         a.key(),
				ephemeral:   true,
				Description: fmt.Sprintf("The same as `%s`, but Terraform never keeps it in the plan or the state. Needs Terraform 1.11 or later. Set `%s` with it, and change that to send a new value.", a.Name, a.Name+woVersionSuffix),
			},
			Attr{
				Name:        a.Name + woVersionSuffix,
				Kind:        Int,
				Optional:    true,
				Local:       true,
				Description: fmt.Sprintf("A number that goes with `%s`. Change it to send a new value. While it is set, `%s` is not kept in the state.", a.Name+woSuffix, a.Name),
			},
		)
		c.Conflicts = append(c.Conflicts, []string{a.Name, a.Name + woSuffix})
		c.RequiredWith = append(c.RequiredWith, []string{a.Name + woSuffix, a.Name + woVersionSuffix}, []string{a.Name + woVersionSuffix, a.Name + woSuffix})
	}
	return &c
}

// woInUse tells whether the write-only twin of a secret is in use, from the plan or state.
func woInUse(values Values, a Attr) bool {
	if !a.WriteOnlyTwin {
		return false
	}
	v := values[a.Name+woVersionSuffix]
	return v != nil && !v.IsNull()
}
