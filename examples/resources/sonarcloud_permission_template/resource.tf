resource "sonarcloud_permission_template" "finance" {
  name                = "Finance"
  description         = "Permissions for finance projects"
  project_key_pattern = "^my-org_finance_.*"
}
