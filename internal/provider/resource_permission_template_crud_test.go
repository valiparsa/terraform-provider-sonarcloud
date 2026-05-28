package provider

import (
	"context"
	"errors"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/valiparsa/terraform-provider-sonarcloud/internal/sonarqube"
)

type fakeTemplateAPI struct {
	createCalls []sonarqube.PermissionTemplateInput
	updateCalls []updateTemplateCall
	deleteCalls []deleteTemplateCall
	getCalls    []getTemplateCall
	createRes   *sonarqube.PermissionTemplate
	updateRes   *sonarqube.PermissionTemplate
	getRes      *sonarqube.PermissionTemplate
	createErr   error
	updateErr   error
	deleteErr   error
	getErr      error
}

type updateTemplateCall struct {
	id string
	in sonarqube.PermissionTemplateInput
}
type deleteTemplateCall struct{ id, org string }
type getTemplateCall struct{ id, org string }

func (f *fakeTemplateAPI) CreatePermissionTemplate(_ context.Context, in sonarqube.PermissionTemplateInput) (*sonarqube.PermissionTemplate, error) {
	f.createCalls = append(f.createCalls, in)
	if f.createErr != nil {
		return nil, f.createErr
	}
	if f.createRes != nil {
		return f.createRes, nil
	}
	return &sonarqube.PermissionTemplate{ID: "tpl-1", Name: in.Name}, nil
}

func (f *fakeTemplateAPI) UpdatePermissionTemplate(_ context.Context, id string, in sonarqube.PermissionTemplateInput) (*sonarqube.PermissionTemplate, error) {
	f.updateCalls = append(f.updateCalls, updateTemplateCall{id, in})
	if f.updateErr != nil {
		return nil, f.updateErr
	}
	if f.updateRes != nil {
		return f.updateRes, nil
	}
	return &sonarqube.PermissionTemplate{ID: id, Name: in.Name}, nil
}

func (f *fakeTemplateAPI) DeletePermissionTemplate(_ context.Context, id, org string) error {
	f.deleteCalls = append(f.deleteCalls, deleteTemplateCall{id, org})
	return f.deleteErr
}

func (f *fakeTemplateAPI) GetPermissionTemplate(_ context.Context, id, org string) (*sonarqube.PermissionTemplate, error) {
	f.getCalls = append(f.getCalls, getTemplateCall{id, org})
	if f.getErr != nil {
		return nil, f.getErr
	}
	if f.getRes != nil {
		return f.getRes, nil
	}
	return &sonarqube.PermissionTemplate{ID: id, Name: "n"}, nil
}

func templateResourceState(t *testing.T) tfsdk.State {
	t.Helper()
	var resp resource.SchemaResponse
	(&PermissionTemplateResource{}).Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", resp.Diagnostics)
	}
	return tfsdk.State{
		Schema: resp.Schema,
		Raw:    tftypes.NewValue(resp.Schema.Type().TerraformType(context.Background()), nil),
	}
}

func newTemplatePlan(t *testing.T, m PermissionTemplateResourceModel) tfsdk.Plan {
	t.Helper()
	var resp resource.SchemaResponse
	(&PermissionTemplateResource{}).Schema(context.Background(), resource.SchemaRequest{}, &resp)
	p := tfsdk.Plan{Schema: resp.Schema}
	if d := p.Set(context.Background(), &m); d.HasError() {
		t.Fatalf("plan.Set: %v", d)
	}
	return p
}

func newTemplateState(t *testing.T, m PermissionTemplateResourceModel) tfsdk.State {
	t.Helper()
	s := templateResourceState(t)
	if d := s.Set(context.Background(), &m); d.HasError() {
		t.Fatalf("state.Set: %v", d)
	}
	return s
}

func TestPermissionTemplateResource_Create_PassesNilForUnsetOptionals(t *testing.T) {
	api := &fakeTemplateAPI{createRes: &sonarqube.PermissionTemplate{ID: "tpl-1", Name: "n"}}
	r := &PermissionTemplateResource{client: api}

	plan := newTemplatePlan(t, PermissionTemplateResourceModel{
		Name:         types.StringValue("n"),
		Description:  types.StringNull(),
		Organization: types.StringValue("org"),
	})
	resp := resource.CreateResponse{State: templateResourceState(t)}
	r.Create(context.Background(), resource.CreateRequest{Plan: plan}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Create diags: %v", resp.Diagnostics)
	}
	if len(api.createCalls) != 1 {
		t.Fatalf("expected 1 Create call, got %d", len(api.createCalls))
	}
	if api.createCalls[0].Description != nil {
		t.Errorf("Description should be nil when state is null, got %v", *api.createCalls[0].Description)
	}
	if api.createCalls[0].Organization != "org" {
		t.Errorf("organization = %q, want org", api.createCalls[0].Organization)
	}
}

func TestPermissionTemplateResource_Create_PassesEmptyPointerWhenSetEmpty(t *testing.T) {
	api := &fakeTemplateAPI{createRes: &sonarqube.PermissionTemplate{ID: "tpl-1", Name: "n", Description: ""}}
	r := &PermissionTemplateResource{client: api}

	plan := newTemplatePlan(t, PermissionTemplateResourceModel{
		Name:        types.StringValue("n"),
		Description: types.StringValue(""), // user explicitly cleared
	})
	resp := resource.CreateResponse{State: templateResourceState(t)}
	r.Create(context.Background(), resource.CreateRequest{Plan: plan}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Create diags: %v", resp.Diagnostics)
	}
	if api.createCalls[0].Description == nil {
		t.Fatal("Description should be non-nil pointer (empty string) when user set it to \"\"")
	}
	if *api.createCalls[0].Description != "" {
		t.Errorf("Description = %q, want empty", *api.createCalls[0].Description)
	}
}

func TestPermissionTemplateResource_Read_RemovesOnNotFound(t *testing.T) {
	api := &fakeTemplateAPI{getErr: &sonarqube.NotFoundError{Resource: "permission_template", Key: "tpl"}}
	r := &PermissionTemplateResource{client: api}

	state := newTemplateState(t, PermissionTemplateResourceModel{
		ID:   types.StringValue("tpl"),
		Name: types.StringValue("n"),
	})
	resp := resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Read diags: %v", resp.Diagnostics)
	}
	if !resp.State.Raw.IsNull() {
		t.Error("state should be removed on NotFound")
	}
}

func TestPermissionTemplateResource_Update_SendsNameChange(t *testing.T) {
	api := &fakeTemplateAPI{updateRes: &sonarqube.PermissionTemplate{ID: "tpl", Name: "renamed"}}
	r := &PermissionTemplateResource{client: api}

	state := newTemplateState(t, PermissionTemplateResourceModel{
		ID:   types.StringValue("tpl"),
		Name: types.StringValue("original"),
	})
	plan := newTemplatePlan(t, PermissionTemplateResourceModel{
		ID:   types.StringValue("tpl"),
		Name: types.StringValue("renamed"),
	})
	resp := resource.UpdateResponse{State: templateResourceState(t)}
	r.Update(context.Background(), resource.UpdateRequest{Plan: plan, State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Update diags: %v", resp.Diagnostics)
	}
	if len(api.updateCalls) != 1 || api.updateCalls[0].id != "tpl" || api.updateCalls[0].in.Name != "renamed" {
		t.Errorf("updateCalls = %+v", api.updateCalls)
	}
}

func TestPermissionTemplateResource_Delete_SwallowsNotFound(t *testing.T) {
	api := &fakeTemplateAPI{deleteErr: &sonarqube.NotFoundError{Resource: "permission_template", Key: "tpl"}}
	r := &PermissionTemplateResource{client: api}

	state := newTemplateState(t, PermissionTemplateResourceModel{
		ID:           types.StringValue("tpl"),
		Name:         types.StringValue("n"),
		Organization: types.StringValue("org"),
	})
	resp := resource.DeleteResponse{State: state}
	r.Delete(context.Background(), resource.DeleteRequest{State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Delete should swallow NotFound: %v", resp.Diagnostics)
	}
	if len(api.deleteCalls) != 1 || api.deleteCalls[0] != (deleteTemplateCall{"tpl", "org"}) {
		t.Errorf("deleteCalls = %+v", api.deleteCalls)
	}
}

func TestPermissionTemplateResource_Delete_PropagatesOtherErrors(t *testing.T) {
	api := &fakeTemplateAPI{deleteErr: errors.New("boom")}
	r := &PermissionTemplateResource{client: api}

	state := newTemplateState(t, PermissionTemplateResourceModel{
		ID: types.StringValue("tpl"),
	})
	resp := resource.DeleteResponse{State: state}
	r.Delete(context.Background(), resource.DeleteRequest{State: state}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("expected diagnostics for non-NotFound delete error")
	}
}

func TestPermissionTemplateResource_ImportState(t *testing.T) {
	r := &PermissionTemplateResource{}
	resp := resource.ImportStateResponse{State: templateResourceState(t)}
	r.ImportState(context.Background(), resource.ImportStateRequest{ID: "my-org/tpl-id"}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("ImportState diags: %v", resp.Diagnostics)
	}
	var out PermissionTemplateResourceModel
	if d := resp.State.Get(context.Background(), &out); d.HasError() {
		t.Fatalf("state.Get: %v", d)
	}
	if out.ID.ValueString() != "tpl-id" || out.Organization.ValueString() != "my-org" {
		t.Errorf("import set id=%q org=%q", out.ID.ValueString(), out.Organization.ValueString())
	}
}

func TestPermissionTemplateResource_Configure_RejectsWrongType(t *testing.T) {
	r := &PermissionTemplateResource{}
	resp := resource.ConfigureResponse{}
	r.Configure(context.Background(), resource.ConfigureRequest{ProviderData: 42}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("expected diagnostics when ProviderData is wrong type")
	}
}
