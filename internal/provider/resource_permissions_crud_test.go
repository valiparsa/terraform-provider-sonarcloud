package provider

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/valiparsa/terraform-provider-sonarcloud/internal/sonarqube"
)

// fakePermAPI extends fakePermissionAPI with a stub for GetPermissionTemplate
// so Read can drive both success and NotFound paths.
type fakePermAPI struct {
	fakePermissionAPI
	getRes *sonarqube.PermissionTemplate
	getErr error
}

func (f *fakePermAPI) GetPermissionTemplate(_ context.Context, _, _ string) (*sonarqube.PermissionTemplate, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	if f.getRes != nil {
		return f.getRes, nil
	}
	return &sonarqube.PermissionTemplate{ID: "tpl"}, nil
}

func permissionsResourceState(t *testing.T) tfsdk.State {
	t.Helper()
	var resp resource.SchemaResponse
	(&PermissionsResource{}).Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", resp.Diagnostics)
	}
	return tfsdk.State{
		Schema: resp.Schema,
		Raw:    tftypes.NewValue(resp.Schema.Type().TerraformType(context.Background()), nil),
	}
}

func newPermissionsPlan(t *testing.T, m PermissionsResourceModel) tfsdk.Plan {
	t.Helper()
	var resp resource.SchemaResponse
	(&PermissionsResource{}).Schema(context.Background(), resource.SchemaRequest{}, &resp)
	p := tfsdk.Plan{Schema: resp.Schema}
	if d := p.Set(context.Background(), &m); d.HasError() {
		t.Fatalf("plan.Set: %v", d)
	}
	return p
}

func newPermissionsState(t *testing.T, m PermissionsResourceModel) tfsdk.State {
	t.Helper()
	s := permissionsResourceState(t)
	if d := s.Set(context.Background(), &m); d.HasError() {
		t.Fatalf("state.Set: %v", d)
	}
	return s
}

func permsSet(t *testing.T, values ...string) types.Set {
	t.Helper()
	elements := make([]attr.Value, len(values))
	for i, v := range values {
		elements[i] = types.StringValue(v)
	}
	set, diags := types.SetValue(types.StringType, elements)
	if diags.HasError() {
		t.Fatalf("SetValue: %v", diags)
	}
	return set
}

func TestPermissionsResource_Create_AddsEach(t *testing.T) {
	api := &fakePermAPI{}
	r := &PermissionsResource{client: api}

	plan := newPermissionsPlan(t, PermissionsResourceModel{
		TemplateID:   types.StringValue("tpl"),
		GroupName:    types.StringValue("grp"),
		Permissions:  permsSet(t, "admin", "user"),
		Organization: types.StringValue("org"),
	})
	resp := resource.CreateResponse{State: permissionsResourceState(t)}
	r.Create(context.Background(), resource.CreateRequest{Plan: plan}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Create diags: %v", resp.Diagnostics)
	}
	got := make([]string, 0, len(api.addCalls))
	for _, c := range api.addCalls {
		got = append(got, c.permission)
	}
	sort.Strings(got)
	if len(got) != 2 || got[0] != "admin" || got[1] != "user" {
		t.Errorf("Create granted %v, want [admin user]", got)
	}

	var out PermissionsResourceModel
	if d := resp.State.Get(context.Background(), &out); d.HasError() {
		t.Fatalf("state.Get: %v", d)
	}
	if out.ID.ValueString() != "tpl:grp" {
		t.Errorf("composite id = %q, want tpl:grp", out.ID.ValueString())
	}
}

func TestPermissionsResource_Read_RemovesWhenTemplateNotFound(t *testing.T) {
	api := &fakePermAPI{getErr: &sonarqube.NotFoundError{Resource: "permission_template", Key: "tpl"}}
	r := &PermissionsResource{client: api}

	state := newPermissionsState(t, PermissionsResourceModel{
		ID:          types.StringValue("tpl:grp"),
		TemplateID:  types.StringValue("tpl"),
		GroupName:   types.StringValue("grp"),
		Permissions: permsSet(t, "admin"),
	})
	resp := resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Read diags: %v", resp.Diagnostics)
	}
	if !resp.State.Raw.IsNull() {
		t.Error("state should be removed when parent template is NotFound")
	}
	if api.getPermsCalls != 0 {
		t.Errorf("GetTemplateGroupPermissions should not be called when the template is gone, got %d call(s)", api.getPermsCalls)
	}
}

// TestPermissionsResource_Read_SurfacesPermissionDrift is the regression for
// an observed production incident: state held the desired six permissions on
// a group, but SonarCloud actually had zero — and the old Read trusted state,
// so `terraform plan` reported "no changes" indefinitely. Read must now pull
// the server's permission list and overwrite state so the diff appears on the
// next plan.
func TestPermissionsResource_Read_SurfacesPermissionDrift(t *testing.T) {
	api := &fakePermAPI{}
	api.getPermsRes = []string{} // server returns "group is on the template with no perms"
	r := &PermissionsResource{client: api}

	state := newPermissionsState(t, PermissionsResourceModel{
		ID:          types.StringValue("tpl:grp"),
		TemplateID:  types.StringValue("tpl"),
		GroupName:   types.StringValue("grp"),
		Permissions: permsSet(t, "admin", "user", "scan", "codeviewer", "issueadmin", "securityhotspotadmin"),
	})
	resp := resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Read diags: %v", resp.Diagnostics)
	}
	if api.getPermsCalls != 1 {
		t.Errorf("expected exactly one GetTemplateGroupPermissions call, got %d", api.getPermsCalls)
	}

	var out PermissionsResourceModel
	if d := resp.State.Get(context.Background(), &out); d.HasError() {
		t.Fatalf("state.Get: %v", d)
	}
	got, dd := extractPermissions(context.Background(), out.Permissions)
	if dd.HasError() {
		t.Fatalf("extractPermissions: %v", dd)
	}
	if len(got) != 0 {
		t.Errorf("state permissions after refresh = %v, want empty (drift must surface)", got)
	}
}

// TestPermissionsResource_Read_OverwritesStateWithServerPermissions covers the
// general drift path: a partial out-of-band change leaves the server with a
// subset of the configured permissions. Read must mirror exactly that subset
// into state — not the union, not the prior state — so the next plan converges
// by adding only the missing ones.
func TestPermissionsResource_Read_OverwritesStateWithServerPermissions(t *testing.T) {
	api := &fakePermAPI{}
	api.getPermsRes = []string{"admin", "scan"}
	r := &PermissionsResource{client: api}

	state := newPermissionsState(t, PermissionsResourceModel{
		ID:          types.StringValue("tpl:grp"),
		TemplateID:  types.StringValue("tpl"),
		GroupName:   types.StringValue("grp"),
		Permissions: permsSet(t, "admin", "user"),
	})
	resp := resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Read diags: %v", resp.Diagnostics)
	}

	var out PermissionsResourceModel
	if d := resp.State.Get(context.Background(), &out); d.HasError() {
		t.Fatalf("state.Get: %v", d)
	}
	got, dd := extractPermissions(context.Background(), out.Permissions)
	if dd.HasError() {
		t.Fatalf("extractPermissions: %v", dd)
	}
	sort.Strings(got)
	want := []string{"admin", "scan"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("state permissions after refresh = %v, want %v", got, want)
	}
}

// TestPermissionsResource_Read_SurfacesPermissionAPIError ensures a failed
// group-permissions lookup is escalated rather than swallowed — the previous
// implementation simply returned the stale state, which is the failure mode we
// are most concerned about.
func TestPermissionsResource_Read_SurfacesPermissionAPIError(t *testing.T) {
	api := &fakePermAPI{}
	api.getPermsErr = errors.New("network blew up")
	r := &PermissionsResource{client: api}

	state := newPermissionsState(t, PermissionsResourceModel{
		ID:          types.StringValue("tpl:grp"),
		TemplateID:  types.StringValue("tpl"),
		GroupName:   types.StringValue("grp"),
		Permissions: permsSet(t, "admin"),
	})
	resp := resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("expected diagnostics when the permissions lookup fails")
	}
}

func TestPermissionsResource_Update_AppliesDiff(t *testing.T) {
	api := &fakePermAPI{}
	r := &PermissionsResource{client: api}

	state := newPermissionsState(t, PermissionsResourceModel{
		ID:          types.StringValue("tpl:grp"),
		TemplateID:  types.StringValue("tpl"),
		GroupName:   types.StringValue("grp"),
		Permissions: permsSet(t, "admin", "user"),
	})
	plan := newPermissionsPlan(t, PermissionsResourceModel{
		ID:          types.StringValue("tpl:grp"),
		TemplateID:  types.StringValue("tpl"),
		GroupName:   types.StringValue("grp"),
		Permissions: permsSet(t, "user", "scan"),
	})
	resp := resource.UpdateResponse{State: permissionsResourceState(t)}
	r.Update(context.Background(), resource.UpdateRequest{Plan: plan, State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Update diags: %v", resp.Diagnostics)
	}
	if len(api.addCalls) != 1 || api.addCalls[0].permission != "scan" {
		t.Errorf("expected single add for 'scan', got %+v", api.addCalls)
	}
	if len(api.removeCalls) != 1 || api.removeCalls[0].permission != "admin" {
		t.Errorf("expected single remove for 'admin', got %+v", api.removeCalls)
	}
}

func TestPermissionsResource_Delete_RemovesAll(t *testing.T) {
	api := &fakePermAPI{}
	r := &PermissionsResource{client: api}

	state := newPermissionsState(t, PermissionsResourceModel{
		ID:          types.StringValue("tpl:grp"),
		TemplateID:  types.StringValue("tpl"),
		GroupName:   types.StringValue("grp"),
		Permissions: permsSet(t, "admin", "user"),
	})
	resp := resource.DeleteResponse{State: state}
	r.Delete(context.Background(), resource.DeleteRequest{State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Delete diags: %v", resp.Diagnostics)
	}
	if len(api.removeCalls) != 2 {
		t.Errorf("expected 2 remove calls, got %d (%+v)", len(api.removeCalls), api.removeCalls)
	}
}

func TestPermissionsResource_Delete_SwallowsNotFound(t *testing.T) {
	api := &fakePermAPI{}
	api.removeErr = &sonarqube.NotFoundError{Resource: "permission_template", Key: "tpl"}
	r := &PermissionsResource{client: api}

	state := newPermissionsState(t, PermissionsResourceModel{
		TemplateID:  types.StringValue("tpl"),
		GroupName:   types.StringValue("grp"),
		Permissions: permsSet(t, "admin"),
	})
	resp := resource.DeleteResponse{State: state}
	r.Delete(context.Background(), resource.DeleteRequest{State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Errorf("Delete should swallow NotFound during teardown: %v", resp.Diagnostics)
	}
}

func TestPermissionsResource_Delete_PropagatesOtherErrors(t *testing.T) {
	api := &fakePermAPI{}
	api.removeErr = errors.New("boom")
	r := &PermissionsResource{client: api}

	state := newPermissionsState(t, PermissionsResourceModel{
		TemplateID:  types.StringValue("tpl"),
		GroupName:   types.StringValue("grp"),
		Permissions: permsSet(t, "admin"),
	})
	resp := resource.DeleteResponse{State: state}
	r.Delete(context.Background(), resource.DeleteRequest{State: state}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("expected diagnostics for non-NotFound delete error")
	}
}

func TestPermissionsResource_ImportState(t *testing.T) {
	r := &PermissionsResource{}
	resp := resource.ImportStateResponse{State: permissionsResourceState(t)}
	r.ImportState(context.Background(), resource.ImportStateRequest{ID: "my-org/tpl-id:grp-name"}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("ImportState diags: %v", resp.Diagnostics)
	}
	var out PermissionsResourceModel
	if d := resp.State.Get(context.Background(), &out); d.HasError() {
		t.Fatalf("state.Get: %v", d)
	}
	if out.TemplateID.ValueString() != "tpl-id" ||
		out.GroupName.ValueString() != "grp-name" ||
		out.Organization.ValueString() != "my-org" {
		t.Errorf("import set unexpected: %+v", out)
	}
}

func TestPermissionsResource_ImportState_RejectsMalformedID(t *testing.T) {
	for _, raw := range []string{"missing-slash", "org/no-colon", "org/:grp", "org/tpl:"} {
		r := &PermissionsResource{}
		resp := resource.ImportStateResponse{State: permissionsResourceState(t)}
		r.ImportState(context.Background(), resource.ImportStateRequest{ID: raw}, &resp)
		if !resp.Diagnostics.HasError() {
			t.Errorf("import ID %q should be rejected", raw)
		}
	}
}
