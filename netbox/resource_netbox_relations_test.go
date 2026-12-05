package netbox

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// A relation that both objects can list is set on one side. The other side must keep it, and the
// plan after the apply must be empty, so that the next apply does not remove the relation again.
func TestAccNetboxRelations_asnSites(t *testing.T) {
	// netbox_asn.sites needs NetBox 4.5.0 or later
	testAccSkipBelowVersion(t, "4.5.0")
	testName := testAccGetTestName("relations_asn")
	config := fmt.Sprintf(`
resource "netbox_rir" "test" {
  name = "%[1]s"
  slug = "%[1]s"
}

resource "netbox_site" "test" {
  name = "%[1]s"
  slug = "%[1]s"
}

resource "netbox_asn" "test" {
  asn    = 4222000123
  rir_id = netbox_rir.test.id
  sites  = [netbox_site.test.id]
}
`, testName)
	// An empty list on the other side still removes the relation.
	cleared := strings.Replace(strings.Replace(config,
		"  sites  = [netbox_site.test.id]\n", "", 1),
		"resource \"netbox_site\" \"test\" {\n", "resource \"netbox_site\" \"test\" {\n  asn_ids = []\n", 1)
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		PreCheck:                 func() { testAccPreCheck(t) },
		Steps: []resource.TestStep{
			{Config: config},
			// The refresh after the first apply shows the relation on the other side.
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("netbox_site.test", "asn_ids.#", "1"),
					resource.TestCheckResourceAttrPair("netbox_site.test", "asn_ids.0", "netbox_asn.test", "id"),
				),
			},
			{
				Config: cleared,
				Check:  resource.TestCheckResourceAttr("netbox_site.test", "asn_ids.#", "0"),
			},
			{
				Config: cleared,
				Check:  resource.TestCheckResourceAttr("netbox_asn.test", "sites.#", "0"),
			},
		},
	})
}

func TestAccNetboxRelations_permissions(t *testing.T) {
	testName := testAccGetTestName("relations_perms")
	config := fmt.Sprintf(`
resource "netbox_user" "test" {
  username = "%[1]s"
  password = "Abcdefghijkl1"
}

resource "netbox_group" "test" {
  name = "%[1]s"
}

resource "netbox_permission" "test" {
  name         = "%[1]s"
  object_types = ["dcim.site"]
  actions      = ["view"]
  users        = [netbox_user.test.id]
  groups       = [netbox_group.test.id]
}

resource "netbox_permission" "reverse" {
  name         = "%[1]s-reverse"
  object_types = ["dcim.site"]
  actions      = ["view"]
}

resource "netbox_user" "reverse" {
  username    = "%[1]s-reverse"
  password    = "Abcdefghijkl1"
  permissions = [netbox_permission.reverse.id]
}

resource "netbox_group" "reverse" {
  name        = "%[1]s-reverse"
  permissions = [netbox_permission.reverse.id]
}
`, testName)
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		PreCheck:                 func() { testAccPreCheck(t) },
		Steps: []resource.TestStep{
			{Config: config},
			// The refresh after the first apply shows the relations on the other side.
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("netbox_user.test", "permissions.#", "1"),
					resource.TestCheckResourceAttrPair("netbox_user.test", "permissions.0", "netbox_permission.test", "id"),
					resource.TestCheckResourceAttr("netbox_group.test", "permissions.#", "1"),
					resource.TestCheckResourceAttr("netbox_permission.reverse", "users.#", "1"),
					resource.TestCheckResourceAttrPair("netbox_permission.reverse", "users.0", "netbox_user.reverse", "id"),
					resource.TestCheckResourceAttr("netbox_permission.reverse", "groups.#", "1"),
					resource.TestCheckResourceAttrPair("netbox_permission.reverse", "groups.0", "netbox_group.reverse", "id"),
				),
			},
		},
	})
}
