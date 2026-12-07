package netbox

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// NetBox stores some values in its own form: an address without a prefix length gets /32 or /128,
// a date is written as YYYY-MM-DD, a MAC address in upper case, a JSON number and a time in their
// shortest form. Values written another way must apply without an inconsistent result and plan no
// change afterwards.
func TestAccNetboxNormalize_values(t *testing.T) {
	testName := testAccGetTestName("normalize")
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		PreCheck:                 func() { testAccPreCheck(t) },
		Steps: []resource.TestStep{
			{
				Config: testAccNetboxCircuitDependencies(testName, testName) + fmt.Sprintf(`
resource "netbox_rir" "test" {
  name = "%[1]s"
  slug = "%[1]s"
}

resource "netbox_ip_address" "v4" {
  ip_address = "198.51.100.71"
  status     = "active"
}

resource "netbox_ip_address" "v6" {
  ip_address = "2001:DB8:0:71::1"
  status     = "active"
}

resource "netbox_prefix" "test" {
  prefix = "198.51.100.72"
  status = "active"
}

resource "netbox_aggregate" "test" {
  prefix = "198.51.100.73"
  rir_id = netbox_rir.test.id
  date_added = "2026-3-9"
}

resource "netbox_ip_range" "test" {
  start_address = "198.51.100.80"
  end_address   = "198.51.100.89"
}

resource "netbox_circuit" "test" {
  cid              = "%[1]s"
  status           = "active"
  provider_id      = netbox_circuit_provider.test.id
  type_id          = netbox_circuit_type.test.id
  install_date     = "2026-1-5"
  termination_date = "2027-12-1"
}

resource "netbox_mac_address" "test" {
  mac_address = "02:aa:bb:cc:71:01"
}

resource "netbox_config_context" "test" {
  name = "%[1]s"
  # inactive, so that it does not reach the devices and VMs of other tests
  is_active = false
  data = "{\"mtu\": 1.50, \"vlan\": 10}"
}

resource "netbox_user" "test" {
  username = "%[1]s"
  password = "Abcdefghijkl1"
}

resource "netbox_token" "test" {
  user_id = netbox_user.test.id
  expires = "2030-01-01T02:00:00+02:00"
}
`, testName),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("netbox_ip_address.v4", "ip_address", "198.51.100.71"),
					resource.TestCheckResourceAttr("netbox_ip_address.v6", "ip_address", "2001:DB8:0:71::1"),
					resource.TestCheckResourceAttr("netbox_prefix.test", "prefix", "198.51.100.72"),
					resource.TestCheckResourceAttr("netbox_circuit.test", "install_date", "2026-1-5"),
				),
			},
		},
	})
}

func TestAccNetboxNormalize_portMappings(t *testing.T) {
	testAccSkipBelowVersion(t, "4.7.0")
	testName := testAccGetTestName("normalize_ports")
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		PreCheck:                 func() { testAccPreCheck(t) },
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "netbox_service_template" "test" {
  name          = "%s"
  port_mappings = ["TCP/22", "udp/53"]
}
`, testName),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("netbox_service_template.test", "port_mappings.#", "2"),
					resource.TestCheckTypeSetElemAttr("netbox_service_template.test", "port_mappings.*", "TCP/22"),
				),
			},
		},
	})
}

// NetBox does not let some fields be removed once they are set. The plan says so before anything
// is applied.
func TestAccNetboxNormalize_noClear(t *testing.T) {
	testName := testAccGetTestName("normalize_noclear")
	config := func(pfs string) string {
		return fmt.Sprintf(`
resource "netbox_ipsec_policy" "test" {
  name = "%s"
  %s
}
`, testName, pfs)
	}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		PreCheck:                 func() { testAccPreCheck(t) },
		Steps: []resource.TestStep{
			{Config: config("pfs_group = 14")},
			{Config: config(""), PlanOnly: true, ExpectError: regexp.MustCompile("NetBox cannot clear pfs_group")},
			{Config: config("pfs_group = 15")},
		},
	})
}

// A value NetBox would refuse is an error in the plan.
func TestAccNetboxNormalize_format(t *testing.T) {
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		PreCheck:                 func() { testAccPreCheck(t) },
		Steps: []resource.TestStep{
			{
				Config: `
resource "netbox_ip_address" "test" {
  ip_address = "198.51.100.256/24"
  status     = "active"
}
`,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile("is not an IP address or prefix"),
			},
		},
	})
}
