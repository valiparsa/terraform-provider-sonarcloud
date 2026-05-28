package provider

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/valiparsa/terraform-provider-sonarcloud/internal/sonarqube"
)

func TestApplyGroupToState(t *testing.T) {
	state := &GroupResourceModel{
		Organization: types.StringValue("my-org"),
	}
	applyGroupToState(state, &sonarqube.Group{
		ID:          json.Number("42"),
		Name:        "developers",
		Description: "team",
		Default:     false,
	})
	if state.ID.ValueString() != "42" {
		t.Errorf("ID = %q, want 42", state.ID.ValueString())
	}
	if state.Name.ValueString() != "developers" {
		t.Errorf("Name = %q, want developers", state.Name.ValueString())
	}
	if state.Description.ValueString() != "team" {
		t.Errorf("Description = %q, want team", state.Description.ValueString())
	}
	if state.Default.ValueBool() {
		t.Errorf("Default = true, want false")
	}
	if state.Organization.ValueString() != "my-org" {
		t.Errorf("Organization should not be overwritten: got %q", state.Organization.ValueString())
	}
}

func TestGroupResourceSchema(t *testing.T) {
	var resp resource.SchemaResponse
	(&GroupResource{}).Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics: %v", resp.Diagnostics)
	}
	for _, attr := range []string{"id", "name", "description", "organization", "default"} {
		if _, ok := resp.Schema.Attributes[attr]; !ok {
			t.Errorf("schema missing attribute %q", attr)
		}
	}
}
