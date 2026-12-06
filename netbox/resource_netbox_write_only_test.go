package netbox

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/MrKeiKun/terraform-provider-netbox/internal/netboxapi"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
)

// A secret set with its write-only twin reaches NetBox, but neither it nor the value NetBox returns
// is kept in the state. Changing the version sends a new value.
func TestAccNetboxWriteOnly_secrets(t *testing.T) {
	testName := testAccGetTestName("write_only")
	config := func(secret string, version int) string {
		return fmt.Sprintf(`
resource "netbox_wireless_lan" "test" {
  ssid                = "%[1]s"
  auth_type           = "wpa-personal"
  auth_cipher         = "aes"
  auth_psk_wo         = "%[2]s"
  auth_psk_wo_version = %[3]d
}

resource "netbox_user" "test" {
  username            = "%[1]s"
  password_wo         = "Abcdefghijkl1-%[2]s"
  password_wo_version = %[3]d
}
`, testName, secret, version)
	}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		PreCheck:                 func() { testAccPreCheck(t) },
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)},
		Steps: []resource.TestStep{
			{
				Config: config("one", 1),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckNoResourceAttr("netbox_wireless_lan.test", "auth_psk"),
					resource.TestCheckNoResourceAttr("netbox_wireless_lan.test", "auth_psk_wo"),
					resource.TestCheckNoResourceAttr("netbox_user.test", "password"),
					resource.TestCheckNoResourceAttr("netbox_user.test", "password_wo"),
					testAccCheckWirelessLANPSK("netbox_wireless_lan.test", "one"),
					testAccCheckUserCanLogIn(testName, "Abcdefghijkl1-one"),
				),
			},
			{
				Config: config("two", 2),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckNoResourceAttr("netbox_wireless_lan.test", "auth_psk"),
					testAccCheckWirelessLANPSK("netbox_wireless_lan.test", "two"),
					testAccCheckUserCanLogIn(testName, "Abcdefghijkl1-two"),
				),
			},
		},
	})
}

func testAccCheckWirelessLANPSK(name, want string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[name]
		if !ok {
			return fmt.Errorf("%s is not in the state", name)
		}
		id, err := strconv.ParseInt(rs.Primary.ID, 10, 64)
		if err != nil {
			return err
		}
		c, err := testAccClient()
		if err != nil {
			return err
		}
		obj, err := netboxapi.Get[map[string]any](context.Background(), c, "wireless/wireless-lans/", id)
		if err != nil {
			return err
		}
		if got, _ := (*obj)["auth_psk"].(string); got != want {
			return fmt.Errorf("NetBox has auth_psk %q, want %q", got, want)
		}
		return nil
	}
}

// testAccCheckUserCanLogIn asks NetBox for a token with the user's name and password, which only
// works with the right password.
func testAccCheckUserCanLogIn(username, password string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		c, err := netboxapi.New(os.Getenv("NETBOX_SERVER_URL"), os.Getenv("NETBOX_API_TOKEN"), nil)
		if err != nil {
			return err
		}
		url := strings.TrimRight(os.Getenv("NETBOX_SERVER_URL"), "/") + "/api/users/tokens/provision/"
		var out map[string]any
		if err := c.Do(context.Background(), "POST", url, map[string]any{"username": username, "password": password}, &out); err != nil {
			return fmt.Errorf("%s cannot log in with the configured password: %w", username, err)
		}
		if id, ok := out["id"].(float64); ok {
			_ = netboxapi.Delete(context.Background(), c, "users/tokens/", int64(id))
		}
		return nil
	}
}
