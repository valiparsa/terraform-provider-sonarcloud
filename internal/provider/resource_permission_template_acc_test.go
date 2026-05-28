package provider

import (
	"fmt"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// TestAccPermissionTemplate_basic creates a template, updates its description,
// and imports it. Run with `TF_ACC=1`, `SONARCLOUD_TOKEN`, `SONARCLOUD_ORGANIZATION`.
func TestAccPermissionTemplate_basic(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance test; set TF_ACC=1 to run")
	}
	testAccPreCheck(t)

	name := fmt.Sprintf("tf-acc-%d", os.Getpid())
	org := os.Getenv("SONARCLOUD_ORGANIZATION")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccPermissionTemplateConfig(name, "first description"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("sonarcloud_permission_template.test", "name", name),
					resource.TestCheckResourceAttr("sonarcloud_permission_template.test", "description", "first description"),
					resource.TestCheckResourceAttrSet("sonarcloud_permission_template.test", "id"),
				),
			},
			{
				// In-place description update (proves UpdatePermissionTemplate is wired correctly).
				Config: testAccPermissionTemplateConfig(name, "updated description"),
				Check: resource.TestCheckResourceAttr(
					"sonarcloud_permission_template.test", "description", "updated description"),
			},
			{
				// In-place rename. With RequiresReplace dropped this should not
				// destroy the resource — the test framework would flag a replace.
				Config: testAccPermissionTemplateConfig(name+"-renamed", "updated description"),
				Check: resource.TestCheckResourceAttr(
					"sonarcloud_permission_template.test", "name", name+"-renamed"),
			},
			{
				ResourceName:      "sonarcloud_permission_template.test",
				ImportState:       true,
				ImportStateVerify: true,
				ImportStateIdFunc: importIDFunc("sonarcloud_permission_template.test", org),
				// `organization` is set explicitly by the import ID but the
				// resource config relies on the provider default, so the
				// attribute legitimately differs between create and import.
				ImportStateVerifyIgnore: []string{"organization"},
			},
		},
	})
}

func testAccPermissionTemplateConfig(name, description string) string {
	return fmt.Sprintf(`
resource "sonarcloud_permission_template" "test" {
  name        = %q
  description = %q
}
`, name, description)
}

// importIDFunc constructs the "<organization>/<id>" import ID at run time so
// tests don't need to hard-code organization keys.
func importIDFunc(resourceName, org string) resource.ImportStateIdFunc {
	return func(s *terraform.State) (string, error) {
		rs, ok := s.RootModule().Resources[resourceName]
		if !ok {
			return "", fmt.Errorf("resource %s not found in state", resourceName)
		}
		return org + "/" + rs.Primary.ID, nil
	}
}
