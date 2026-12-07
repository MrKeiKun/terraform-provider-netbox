resource "netbox_user" "test" {
  username = "johndoe"
  password = "Abcdefghijkl1"
  active   = true
  staff    = true
}

# With Terraform 1.11 or later the password can stay out of the plan and the
# state. Change password_wo_version to send a new password.
resource "netbox_user" "write_only" {
  username            = "janedoe"
  password_wo         = var.jane_password
  password_wo_version = 1
}
