package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/valiparsa/terraform-provider-sonarcloud/internal/sonarqube"
)

func TestApplyTemplateToState(t *testing.T) {
	state := &PermissionTemplateResourceModel{
		Organization: types.StringValue("my-org"),
	}
	applyTemplateToState(state, &sonarqube.PermissionTemplate{
		ID:                "abc-123",
		Name:              "Finance",
		Description:       "Finance template",
		ProjectKeyPattern: "^my-org_finance_.*",
	})
	if state.ID.ValueString() != "abc-123" {
		t.Errorf("ID = %q, want abc-123", state.ID.ValueString())
	}
	if state.Name.ValueString() != "Finance" {
		t.Errorf("Name = %q, want Finance", state.Name.ValueString())
	}
	if state.Description.ValueString() != "Finance template" {
		t.Errorf("Description = %q, want Finance template", state.Description.ValueString())
	}
	if state.ProjectKeyPattern.ValueString() != "^my-org_finance_.*" {
		t.Errorf("ProjectKeyPattern = %q, want ^my-org_finance_.*", state.ProjectKeyPattern.ValueString())
	}
	if state.Organization.ValueString() != "my-org" {
		t.Errorf("Organization should not be overwritten: got %q", state.Organization.ValueString())
	}
}

func TestPermissionTemplateResourceSchema(t *testing.T) {
	var resp resource.SchemaResponse
	(&PermissionTemplateResource{}).Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics: %v", resp.Diagnostics)
	}
	for _, attr := range []string{"id", "name", "description", "project_key_pattern", "organization"} {
		if _, ok := resp.Schema.Attributes[attr]; !ok {
			t.Errorf("schema missing attribute %q", attr)
		}
	}
}

func TestPermissionsResourceSchema(t *testing.T) {
	var resp resource.SchemaResponse
	(&PermissionsResource{}).Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics: %v", resp.Diagnostics)
	}
	for _, attr := range []string{"id", "group_name", "template_id", "permissions", "organization"} {
		if _, ok := resp.Schema.Attributes[attr]; !ok {
			t.Errorf("schema missing attribute %q", attr)
		}
	}
}
