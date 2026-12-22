package netbox

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// customFieldValue is a value for a custom field of one type, as HCL.
type customFieldValue struct {
	first, second string
	extra         string // more arguments of the custom field
	noFilter      bool
}

var customFieldValues = map[string]customFieldValue{
	"text":        {first: `"007"`, second: `"true"`},
	"longtext":    {first: `"a\nb\n"`, second: `"[1,2]"`},
	"integer":     {first: `"42"`, second: `"0"`},
	"decimal":     {first: `"3.50"`, second: `"-0.25"`},
	"boolean":     {first: `"true"`, second: `"false"`},
	"date":        {first: `"2026-01-02"`, second: `"2027-12-31"`},
	"datetime":    {first: `"2026-01-02T03:04:05Z"`, second: `"2027-12-31T23:59:59+08:00"`},
	"url":         {first: `"https://example.com/a?b=c"`, second: `"http://example.org"`},
	"json":        {first: `jsonencode({ b = null, a = [2, 1] })`, second: `jsonencode("text")`, noFilter: true},
	"select":      {first: `"1"`, second: `"b"`, extra: "choice_set_id = netbox_custom_field_choice_set.test.id"},
	"multiselect": {first: `jsonencode(["b", "1"])`, second: `jsonencode(["1"])`, extra: "choice_set_id = netbox_custom_field_choice_set.test.id"},
	"object":      {first: `netbox_tenant.one.id`, second: `netbox_tenant.two.id`, extra: `related_object_type = "tenancy.tenant"`},
	"multiobject": {first: `jsonencode([netbox_tenant.two.id, netbox_tenant.one.id])`, second: `jsonencode([netbox_tenant.two.id])`, extra: `related_object_type = "tenancy.tenant"`},
}

func customFieldTypeNames() []string {
	var names []string
	for name := range customFieldValues {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func testAccCustomFieldTypesConfig(testName string, value func(fieldType string) string, more string) string {
	prefix := strings.ReplaceAll(testName, "-", "_")
	var b, values strings.Builder
	fmt.Fprintf(&b, `
resource "netbox_custom_field_choice_set" "test" {
  name          = "%[1]s"
  extra_choices = [["1", "One"], ["b", "B"]]
}
resource "netbox_tenant" "one" {
  name = "%[1]s-1"
}
resource "netbox_tenant" "two" {
  name = "%[1]s-2"
}
`, testName)
	for _, fieldType := range customFieldTypeNames() {
		fmt.Fprintf(&b, `
resource "netbox_custom_field" "%[1]s" {
  name         = "%[2]s_%[1]s"
  type         = "%[1]s"
  object_types = ["tenancy.tenantgroup"]
  %[3]s
}
`, fieldType, prefix, customFieldValues[fieldType].extra)
		if v := value(fieldType); v != "" {
			fmt.Fprintf(&values, "    (netbox_custom_field.%s.name) = %s\n", fieldType, v)
		}
	}
	fmt.Fprintf(&b, `
resource "netbox_tenant_group" "test" {
  name = "%s"
  slug = "%[1]s"
  custom_fields = {
%s  }
}
`, testName, values.String())
	return b.String() + more
}

func TestAccNetboxCustomField_everyType(t *testing.T) {
	testName := testAccGetTestName("cf_types")
	first := func(fieldType string) string { return customFieldValues[fieldType].first }
	second := func(fieldType string) string { return customFieldValues[fieldType].second }
	empty := func(string) string { return `""` }

	var filters strings.Builder
	var found []resource.TestCheckFunc
	for _, fieldType := range customFieldTypeNames() {
		v := customFieldValues[fieldType]
		if v.noFilter {
			continue
		}
		fmt.Fprintf(&filters, `
data "netbox_tenant_groups" "%[1]s" {
  custom_fields = {
    (netbox_custom_field.%[1]s.name) = %[2]s
  }
  depends_on = [netbox_tenant_group.test]
}
`, fieldType, v.second)
		found = append(found,
			resource.TestCheckResourceAttr("data.netbox_tenant_groups."+fieldType, "tenant_groups.#", "1"),
			resource.TestCheckResourceAttrPair("data.netbox_tenant_groups."+fieldType, "tenant_groups.0.id", "netbox_tenant_group.test", "id"))
	}

	// every step also checks that a second plan is empty
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		PreCheck:                 func() { testAccPreCheck(t) },
		Steps: []resource.TestStep{
			{Config: testAccCustomFieldTypesConfig(testName, first, "")},
			{
				Config: testAccCustomFieldTypesConfig(testName, second, filters.String()),
				Check:  resource.ComposeTestCheckFunc(found...),
			},
			{
				Config: testAccCustomFieldTypesConfig(testName, second, `
data "netbox_tenant_groups" "json" {
  custom_fields = {
    (netbox_custom_field.json.name) = "1"
  }
}
`),
				ExpectError: regexp.MustCompile(`(?i)json`),
			},
			{Config: testAccCustomFieldTypesConfig(testName, empty, "")},
			{Config: testAccCustomFieldTypesConfig(testName, first, "")},
		},
	})
}

func TestAccNetboxCustomField_defaultsAndLimits(t *testing.T) {
	testName := strings.ReplaceAll(testAccGetTestName("cf_defaults"), "-", "_")
	config := func(limits string) string {
		return fmt.Sprintf(`
resource "netbox_custom_field" "text" {
  name         = "%[1]s_t"
  type         = "text"
  object_types = ["circuits.circuitgroup"]
  default      = "5"
}
resource "netbox_custom_field" "integer" {
  name         = "%[1]s_i"
  type         = "integer"
  object_types = ["circuits.circuitgroup"]
  default      = "007"
}
resource "netbox_custom_field" "limits" {
  name         = "%[1]s_l"
  type         = "decimal"
  object_types = ["circuits.circuitgroup"]
  %[2]s
}
resource "netbox_circuit_group" "test" {
  name       = "%[1]s"
  slug       = "%[1]s"
  depends_on = [netbox_custom_field.text, netbox_custom_field.integer]
}
`, testName, limits)
	}
	// older versions only take whole numbers
	half, minusHalf := "0.5", "-1.5"
	if !testAccNetboxVersionAtLeast(">= 4.4.1") {
		half, minusHalf = "5", "-15"
	}
	limits := func(minimum, maximum string) resource.TestCheckFunc {
		return resource.ComposeTestCheckFunc(
			resource.TestCheckResourceAttr("netbox_custom_field.limits", "validation_minimum", minimum),
			resource.TestCheckResourceAttr("netbox_custom_field.limits", "validation_maximum", maximum),
		)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		PreCheck:                 func() { testAccPreCheck(t) },
		Steps: []resource.TestStep{
			{
				Config: config("validation_minimum = 0\n  validation_maximum = " + half),
				Check: resource.ComposeTestCheckFunc(
					limits("0", half),
					resource.TestCheckResourceAttr("netbox_circuit_group.test", "custom_fields."+testName+"_t", "5"),
					resource.TestCheckResourceAttr("netbox_circuit_group.test", "custom_fields."+testName+"_i", "7"),
				),
			},
			{ResourceName: "netbox_custom_field.limits", ImportState: true, ImportStateVerify: true},
			{Config: config("validation_minimum = " + minusHalf + "\n  validation_maximum = 0"), Check: limits(minusHalf, "0")},
			{
				Config: config(""),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckNoResourceAttr("netbox_custom_field.limits", "validation_minimum"),
					resource.TestCheckNoResourceAttr("netbox_custom_field.limits", "validation_maximum"),
				),
			},
		},
	})
}
