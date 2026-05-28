package provider

import (
	"fmt"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// TestAccPermissions_basic creates a template + permissions binding for a
// SonarCloud group and walks through an add/remove cycle. The `group_name`
// must reference an existing SonarCloud group (SonarCloud doesn't provide a
// "create group" API).
//
// Required env: TF_ACC=1, SONARCLOUD_TOKEN, SONARCLOUD_ORGANIZATION, plus
// SONARCLOUD_TEST_GROUP for the group name (defaults to "Members" which exists
// by default in every SonarCloud organization).
func TestAccPermissions_basic(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance test; set TF_ACC=1 to run")
	}
	testAccPreCheck(t)

	group := os.Getenv("SONARCLOUD_TEST_GROUP")
	if group == "" {
		group = "Members"
	}
	templateName := fmt.Sprintf("tf-acc-perms-%d", os.Getpid())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccPermissionsConfig(templateName, group, `["user", "codeviewer"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("sonarcloud_permissions.test", "permissions.#", "2"),
					resource.TestCheckResourceAttr("sonarcloud_permissions.test", "group_name", group),
				),
			},
			{
				// Add and remove in a single update to exercise the diff logic.
				Config: testAccPermissionsConfig(templateName, group, `["user", "issueadmin", "scan"]`),
				Check: resource.TestCheckResourceAttr(
					"sonarcloud_permissions.test", "permissions.#", "3"),
			},
		},
	})
}

func testAccPermissionsConfig(templateName, group, permissions string) string {
	return fmt.Sprintf(`
resource "sonarcloud_permission_template" "test" {
  name = %q
}

resource "sonarcloud_permissions" "test" {
  template_id = sonarcloud_permission_template.test.id
  group_name  = %q
  permissions = %s
}
`, templateName, group, permissions)
}
