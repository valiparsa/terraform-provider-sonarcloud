resource "sonarcloud_permission_template" "finance" {
  name                = "Finance"
  project_key_pattern = "^my-org_finance_.*"
}

resource "sonarcloud_permissions" "finance_developers" {
  template_id = sonarcloud_permission_template.finance.id
  group_name  = "Finance Developers"

  # Valid values: admin, architectureadmin, codeviewer, issueadmin, scan,
  # securityhotspotadmin, user.
  permissions = ["user", "codeviewer", "issueadmin"]
}
