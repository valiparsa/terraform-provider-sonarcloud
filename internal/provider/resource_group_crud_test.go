package provider

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/valiparsa/terraform-provider-sonarcloud/internal/sonarqube"
)

// fakeGroupAPI records calls and returns canned values to drive CRUD tests
// without standing up an HTTP server. Mirrors the fakeProjectAPI /
// fakeTemplateAPI pattern used by the other resources.
type fakeGroupAPI struct {
	createCalls []sonarqube.GroupInput
	getCalls    []getGroupCall
	updateCalls []updateGroupCall
	deleteCalls []string
	createRes   *sonarqube.Group
	getRes      *sonarqube.Group
	createErr   error
	getErr      error
	updateErr   error
	deleteErr   error
}

type getGroupCall struct{ name, org string }
type updateGroupCall struct {
	id string
	in sonarqube.GroupInput
}

func (f *fakeGroupAPI) CreateGroup(_ context.Context, in sonarqube.GroupInput) (*sonarqube.Group, error) {
	f.createCalls = append(f.createCalls, in)
	if f.createErr != nil {
		return nil, f.createErr
	}
	if f.createRes != nil {
		return f.createRes, nil
	}
	return &sonarqube.Group{ID: json.Number("1"), Name: in.Name}, nil
}

func (f *fakeGroupAPI) GetGroup(_ context.Context, name, org string) (*sonarqube.Group, error) {
	f.getCalls = append(f.getCalls, getGroupCall{name, org})
	if f.getErr != nil {
		return nil, f.getErr
	}
	if f.getRes != nil {
		return f.getRes, nil
	}
	return &sonarqube.Group{ID: json.Number("1"), Name: name}, nil
}

func (f *fakeGroupAPI) UpdateGroup(_ context.Context, id string, in sonarqube.GroupInput) error {
	f.updateCalls = append(f.updateCalls, updateGroupCall{id, in})
	return f.updateErr
}

func (f *fakeGroupAPI) DeleteGroup(_ context.Context, id string) error {
	f.deleteCalls = append(f.deleteCalls, id)
	return f.deleteErr
}

func groupResourceState(t *testing.T) tfsdk.State {
	t.Helper()
	var resp resource.SchemaResponse
	(&GroupResource{}).Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", resp.Diagnostics)
	}
	return tfsdk.State{
		Schema: resp.Schema,
		Raw:    tftypes.NewValue(resp.Schema.Type().TerraformType(context.Background()), nil),
	}
}

func newGroupPlan(t *testing.T, m GroupResourceModel) tfsdk.Plan {
	t.Helper()
	var resp resource.SchemaResponse
	(&GroupResource{}).Schema(context.Background(), resource.SchemaRequest{}, &resp)
	p := tfsdk.Plan{Schema: resp.Schema}
	if d := p.Set(context.Background(), &m); d.HasError() {
		t.Fatalf("plan.Set: %v", d)
	}
	return p
}

func newGroupState(t *testing.T, m GroupResourceModel) tfsdk.State {
	t.Helper()
	s := groupResourceState(t)
	if d := s.Set(context.Background(), &m); d.HasError() {
		t.Fatalf("state.Set: %v", d)
	}
	return s
}

func TestGroupResource_Create_PassesDescriptionPointer(t *testing.T) {
	api := &fakeGroupAPI{createRes: &sonarqube.Group{ID: json.Number("42"), Name: "g", Description: "d"}}
	r := &GroupResource{client: api}

	plan := newGroupPlan(t, GroupResourceModel{
		Name:         types.StringValue("g"),
		Description:  types.StringValue("d"),
		Organization: types.StringValue("org"),
	})
	resp := resource.CreateResponse{State: groupResourceState(t)}
	r.Create(context.Background(), resource.CreateRequest{Plan: plan}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Create diags: %v", resp.Diagnostics)
	}
	if len(api.createCalls) != 1 {
		t.Fatalf("expected 1 Create call, got %d", len(api.createCalls))
	}
	if api.createCalls[0].Description == nil || *api.createCalls[0].Description != "d" {
		t.Errorf("Description pointer = %v, want non-nil 'd'", api.createCalls[0].Description)
	}
	if api.createCalls[0].Organization != "org" {
		t.Errorf("organization = %q, want org", api.createCalls[0].Organization)
	}

	var out GroupResourceModel
	if d := resp.State.Get(context.Background(), &out); d.HasError() {
		t.Fatalf("state.Get: %v", d)
	}
	if out.ID.ValueString() != "42" {
		t.Errorf("id = %q, want 42", out.ID.ValueString())
	}
}

func TestGroupResource_Create_OmitsDescriptionWhenNull(t *testing.T) {
	api := &fakeGroupAPI{}
	r := &GroupResource{client: api}

	plan := newGroupPlan(t, GroupResourceModel{
		Name:         types.StringValue("g"),
		Description:  types.StringNull(),
		Organization: types.StringValue("org"),
	})
	resp := resource.CreateResponse{State: groupResourceState(t)}
	r.Create(context.Background(), resource.CreateRequest{Plan: plan}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Create diags: %v", resp.Diagnostics)
	}
	if api.createCalls[0].Description != nil {
		t.Errorf("Description should be nil when state is null, got %q", *api.createCalls[0].Description)
	}
}

func TestGroupResource_Create_PropagatesError(t *testing.T) {
	api := &fakeGroupAPI{createErr: errors.New("boom")}
	r := &GroupResource{client: api}

	plan := newGroupPlan(t, GroupResourceModel{
		Name:         types.StringValue("g"),
		Organization: types.StringValue("org"),
	})
	resp := resource.CreateResponse{State: groupResourceState(t)}
	r.Create(context.Background(), resource.CreateRequest{Plan: plan}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("expected diagnostics when CreateGroup fails")
	}
}

func TestGroupResource_Read_RemovesOnNotFound(t *testing.T) {
	api := &fakeGroupAPI{getErr: &sonarqube.NotFoundError{Resource: "user_group", Key: "g"}}
	r := &GroupResource{client: api}

	state := newGroupState(t, GroupResourceModel{
		ID:           types.StringValue("42"),
		Name:         types.StringValue("g"),
		Organization: types.StringValue("org"),
	})
	resp := resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Read diags: %v", resp.Diagnostics)
	}
	if !resp.State.Raw.IsNull() {
		t.Error("state should be removed when group is NotFound")
	}
}

func TestGroupResource_Read_PropagatesOtherErrors(t *testing.T) {
	api := &fakeGroupAPI{getErr: errors.New("boom")}
	r := &GroupResource{client: api}

	state := newGroupState(t, GroupResourceModel{
		ID:   types.StringValue("42"),
		Name: types.StringValue("g"),
	})
	resp := resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("expected error diagnostics for non-NotFound error")
	}
}

func TestGroupResource_Update_CallsUpdateThenReread(t *testing.T) {
	api := &fakeGroupAPI{
		getRes: &sonarqube.Group{ID: json.Number("42"), Name: "renamed", Description: "new desc"},
	}
	r := &GroupResource{client: api}

	state := newGroupState(t, GroupResourceModel{
		ID:          types.StringValue("42"),
		Name:        types.StringValue("original"),
		Description: types.StringValue("old desc"),
	})
	plan := newGroupPlan(t, GroupResourceModel{
		ID:          types.StringValue("42"),
		Name:        types.StringValue("renamed"),
		Description: types.StringValue("new desc"),
	})
	resp := resource.UpdateResponse{State: groupResourceState(t)}
	r.Update(context.Background(), resource.UpdateRequest{Plan: plan, State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Update diags: %v", resp.Diagnostics)
	}
	if len(api.updateCalls) != 1 || api.updateCalls[0].id != "42" || api.updateCalls[0].in.Name != "renamed" {
		t.Errorf("updateCalls = %+v", api.updateCalls)
	}
	if len(api.getCalls) != 1 {
		t.Errorf("expected re-read after update, got %d GetGroup calls", len(api.getCalls))
	}
	var out GroupResourceModel
	if d := resp.State.Get(context.Background(), &out); d.HasError() {
		t.Fatalf("state.Get: %v", d)
	}
	if out.Description.ValueString() != "new desc" {
		t.Errorf("Description in state = %q, want 'new desc' (must reflect re-read)", out.Description.ValueString())
	}
}

func TestGroupResource_Update_PropagatesUpdateError(t *testing.T) {
	api := &fakeGroupAPI{updateErr: errors.New("boom")}
	r := &GroupResource{client: api}

	state := newGroupState(t, GroupResourceModel{
		ID:   types.StringValue("42"),
		Name: types.StringValue("g"),
	})
	plan := newGroupPlan(t, GroupResourceModel{
		ID:   types.StringValue("42"),
		Name: types.StringValue("renamed"),
	})
	resp := resource.UpdateResponse{State: groupResourceState(t)}
	r.Update(context.Background(), resource.UpdateRequest{Plan: plan, State: state}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("expected diagnostics when UpdateGroup fails")
	}
}

func TestGroupResource_Delete_SwallowsNotFound(t *testing.T) {
	api := &fakeGroupAPI{deleteErr: &sonarqube.NotFoundError{Resource: "user_group", Key: "42"}}
	r := &GroupResource{client: api}

	state := newGroupState(t, GroupResourceModel{
		ID:   types.StringValue("42"),
		Name: types.StringValue("g"),
	})
	resp := resource.DeleteResponse{State: state}
	r.Delete(context.Background(), resource.DeleteRequest{State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Delete should swallow NotFound: %v", resp.Diagnostics)
	}
	if len(api.deleteCalls) != 1 || api.deleteCalls[0] != "42" {
		t.Errorf("deleteCalls = %+v", api.deleteCalls)
	}
}

func TestGroupResource_Delete_PropagatesOtherErrors(t *testing.T) {
	api := &fakeGroupAPI{deleteErr: errors.New("boom")}
	r := &GroupResource{client: api}

	state := newGroupState(t, GroupResourceModel{
		ID:   types.StringValue("42"),
		Name: types.StringValue("g"),
	})
	resp := resource.DeleteResponse{State: state}
	r.Delete(context.Background(), resource.DeleteRequest{State: state}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("expected diagnostics for non-NotFound delete error")
	}
}

func TestGroupResource_ImportState_ParsesCompositeID(t *testing.T) {
	r := &GroupResource{client: &fakeGroupAPI{}}
	resp := resource.ImportStateResponse{State: groupResourceState(t)}
	r.ImportState(context.Background(), resource.ImportStateRequest{ID: "my-org/Finance Developers"}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("ImportState diags: %v", resp.Diagnostics)
	}
	var out GroupResourceModel
	if d := resp.State.Get(context.Background(), &out); d.HasError() {
		t.Fatalf("state.Get: %v", d)
	}
	if out.Name.ValueString() != "Finance Developers" {
		t.Errorf("name = %q, want 'Finance Developers'", out.Name.ValueString())
	}
	if out.Organization.ValueString() != "my-org" {
		t.Errorf("organization = %q, want my-org", out.Organization.ValueString())
	}
}

func TestGroupResource_ImportState_RejectsMalformedID(t *testing.T) {
	r := &GroupResource{}
	resp := resource.ImportStateResponse{State: groupResourceState(t)}
	r.ImportState(context.Background(), resource.ImportStateRequest{ID: "missing-slash"}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("expected error for malformed import ID")
	}
}

func TestGroupResource_Configure_RejectsWrongType(t *testing.T) {
	r := &GroupResource{}
	resp := resource.ConfigureResponse{}
	r.Configure(context.Background(), resource.ConfigureRequest{ProviderData: "not a client"}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("expected diagnostics when ProviderData is wrong type")
	}
}

func TestGroupResource_Configure_NilProviderDataIsNoOp(t *testing.T) {
	r := &GroupResource{}
	resp := resource.ConfigureResponse{}
	r.Configure(context.Background(), resource.ConfigureRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("nil ProviderData should be a no-op: %v", resp.Diagnostics)
	}
}

func TestGroupResource_Metadata(t *testing.T) {
	r := &GroupResource{}
	var resp resource.MetadataResponse
	r.Metadata(context.Background(), resource.MetadataRequest{ProviderTypeName: "sonarcloud"}, &resp)
	if resp.TypeName != "sonarcloud_group" {
		t.Errorf("TypeName = %q, want sonarcloud_group", resp.TypeName)
	}
}
