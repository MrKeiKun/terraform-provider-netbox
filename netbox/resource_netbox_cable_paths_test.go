package netbox

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/MrKeiKun/terraform-provider-netbox/internal/netboxapi"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// Two cables of the same path are created in one apply: interface a, front port, rear port,
// interface b. NetBox stores an incomplete path when it gets both at the same moment, so the provider
// sends them one after another. Every interface must reach the other end of its chain.
func TestAccNetboxCable_pathsAreComplete(t *testing.T) {
	testName := testAccGetTestName("cable_paths")
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		PreCheck:                 func() { testAccPreCheck(t) },
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
locals {
  chains = 5
}

resource "netbox_site" "test" {
  name = "%[1]s"
}

resource "netbox_manufacturer" "test" {
  name = "%[1]s"
}

resource "netbox_device_type" "test" {
  model           = "%[1]s"
  manufacturer_id = netbox_manufacturer.test.id
}

resource "netbox_device_role" "test" {
  name      = "%[1]s"
  color_hex = "123456"
}

resource "netbox_device" "test" {
  name           = "%[1]s"
  device_type_id = netbox_device_type.test.id
  role_id        = netbox_device_role.test.id
  site_id        = netbox_site.test.id
}

resource "netbox_device_interface" "a" {
  count     = local.chains
  device_id = netbox_device.test.id
  name      = "a${count.index}"
  type      = "1000base-t"
}

resource "netbox_device_interface" "b" {
  count     = local.chains
  device_id = netbox_device.test.id
  name      = "b${count.index}"
  type      = "1000base-t"
}

resource "netbox_device_rear_port" "test" {
  count     = local.chains
  device_id = netbox_device.test.id
  name      = "r${count.index}"
  type      = "8p8c"
  positions = 1
}

resource "netbox_device_front_port" "test" {
  count              = local.chains
  device_id          = netbox_device.test.id
  name               = "f${count.index}"
  type               = "8p8c"
  rear_port_id       = netbox_device_rear_port.test[count.index].id
  rear_port_position = 1
}

# the cables start together, when all the ports are there
resource "netbox_cable" "front" {
  count      = local.chains
  depends_on = [netbox_device_front_port.test, netbox_device_interface.a, netbox_device_interface.b]
  status     = "connected"
  a_termination {
    object_type = "dcim.interface"
    object_id   = netbox_device_interface.a[count.index].id
  }
  b_termination {
    object_type = "dcim.frontport"
    object_id   = netbox_device_front_port.test[count.index].id
  }
}

resource "netbox_cable" "rear" {
  count      = local.chains
  depends_on = [netbox_device_front_port.test, netbox_device_interface.a, netbox_device_interface.b]
  status     = "connected"
  a_termination {
    object_type = "dcim.rearport"
    object_id   = netbox_device_rear_port.test[count.index].id
  }
  b_termination {
    object_type = "dcim.interface"
    object_id   = netbox_device_interface.b[count.index].id
  }
}
`, testName),
			Check: testAccCheckCablePathsComplete,
		}},
	})
}

func testAccCheckCablePathsComplete(s *terraform.State) error {
	client, err := testAccClient()
	if err != nil {
		return err
	}
	type iface struct {
		Name      string `json:"name"`
		Endpoints []struct {
			Name string `json:"name"`
		} `json:"connected_endpoints"`
	}
	checked := 0
	for addr, rs := range s.RootModule().Resources {
		if rs.Type != "netbox_device_interface" {
			continue
		}
		id, err := strconv.ParseInt(rs.Primary.ID, 10, 64)
		if err != nil {
			return err
		}
		got, err := netboxapi.Get[iface](context.Background(), client, "dcim/interfaces/", id)
		if err != nil {
			return err
		}
		want := strings.NewReplacer("a", "b", "b", "a").Replace(got.Name)
		if len(got.Endpoints) != 1 || got.Endpoints[0].Name != want {
			return fmt.Errorf("%s reaches %v, want %s", addr, got.Endpoints, want)
		}
		checked++
	}
	if checked != 10 {
		return fmt.Errorf("checked %d interfaces, want 10", checked)
	}
	return nil
}
