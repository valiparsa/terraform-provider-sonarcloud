package provider

import (
	"context"
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/valiparsa/terraform-provider-sonarcloud/internal/sonarqube"
)

var (
	_ resource.Resource                = &GroupResource{}
	_ resource.ResourceWithConfigure   = &GroupResource{}
	_ resource.ResourceWithImportState = &GroupResource{}
)

// groupAPI is the subset of the SonarQube client used by GroupResource.
// Extracted so resource methods can be exercised with a fake client.
type groupAPI interface {
	CreateGroup(ctx context.Context, in sonarqube.GroupInput) (*sonarqube.Group, error)
	GetGroup(ctx context.Context, name, organization string) (*sonarqube.Group, error)
	UpdateGroup(ctx context.Context, groupID string, in sonarqube.GroupInput) error
	DeleteGroup(ctx context.Context, groupID string) error
}

type GroupResource struct {
	client groupAPI
}

type GroupResourceModel struct {
	ID           types.String `tfsdk:"id"`
	Name         types.String `tfsdk:"name"`
	Description  types.String `tfsdk:"description"`
	Organization types.String `tfsdk:"organization"`
	Default      types.Bool   `tfsdk:"default"`
}

func NewGroupResource() resource.Resource {
	return &GroupResource{}
}

func (r *GroupResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_group"
}

func (r *GroupResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description:         "Manages a SonarCloud user group.",
		MarkdownDescription: "Manages a SonarCloud user group.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Server-assigned group id.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Group display name. Renaming is applied in place via `/api/user_groups/update`.",
				Required:            true,
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "Human-readable description.",
				Optional:            true,
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"organization": schema.StringAttribute{
				MarkdownDescription: "Override the provider's default organization for this resource. Changing this forces a new resource. " +
					"Replace is only triggered when this attribute is *configured*; toggling between unset (i.e. using the provider default) and an explicit value does not force replacement.",
				Optional: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplaceIfConfigured(),
				},
			},
			"default": schema.BoolAttribute{
				MarkdownDescription: "Whether this group is the organization's default group (the one auto-assigned to new members).",
				Computed:            true,
			},
		},
	}
}

func (r *GroupResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*sonarqube.Client)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected resource Configure type",
			fmt.Sprintf("Expected *sonarqube.Client, got %T.", req.ProviderData),
		)
		return
	}
	r.client = client
}

func (r *GroupResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan GroupResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Creating SonarCloud user group", map[string]any{
		"name":         plan.Name.ValueString(),
		"organization": plan.Organization.ValueString(),
	})

	g, err := r.client.CreateGroup(ctx, sonarqube.GroupInput{
		Name:         plan.Name.ValueString(),
		Description:  strPtrIfKnown(plan.Description),
		Organization: plan.Organization.ValueString(),
	})
	if err != nil {
		resp.Diagnostics.AddError("Error creating SonarCloud user group", err.Error())
		return
	}

	applyGroupToState(&plan, g)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *GroupResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state GroupResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// SonarCloud has no "get group by id" endpoint, only search-by-name.
	// We tracked the canonical name in state, so look up by that.
	g, err := r.client.GetGroup(ctx, state.Name.ValueString(), state.Organization.ValueString())
	if err != nil {
		if _, ok := errors.AsType[*sonarqube.NotFoundError](err); ok {
			tflog.Warn(ctx, "User group not found, removing from state", map[string]any{
				"name": state.Name.ValueString(),
			})
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading SonarCloud user group", err.Error())
		return
	}

	applyGroupToState(&state, g)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *GroupResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan GroupResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Updating SonarCloud user group", map[string]any{
		"id":   plan.ID.ValueString(),
		"name": plan.Name.ValueString(),
	})

	if err := r.client.UpdateGroup(ctx, plan.ID.ValueString(), sonarqube.GroupInput{
		Name:        plan.Name.ValueString(),
		Description: strPtrIfKnown(plan.Description),
	}); err != nil {
		resp.Diagnostics.AddError("Error updating SonarCloud user group", err.Error())
		return
	}

	// The update endpoint returns 204; re-read so computed attributes (default)
	// are refreshed and Description converges to the server-side value.
	g, err := r.client.GetGroup(ctx, plan.Name.ValueString(), plan.Organization.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Error reading user group after update", err.Error())
		return
	}

	applyGroupToState(&plan, g)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *GroupResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state GroupResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Deleting SonarCloud user group", map[string]any{
		"id":   state.ID.ValueString(),
		"name": state.Name.ValueString(),
	})

	err := r.client.DeleteGroup(ctx, state.ID.ValueString())
	if err != nil {
		if _, ok := errors.AsType[*sonarqube.NotFoundError](err); ok {
			return
		}
		resp.Diagnostics.AddError("Error deleting SonarCloud user group", err.Error())
	}
}

// ImportState supports `terraform import sonarqube_group.example <organization>/<name>`.
// The id is resolved server-side via search-by-name in the next Read.
func (r *GroupResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	org, name, ok := splitImportID(req.ID)
	if !ok {
		resp.Diagnostics.AddError(
			"Invalid import ID",
			"Expected '<organization>/<group_name>'.",
		)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), name)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("organization"), org)...)
}

func applyGroupToState(state *GroupResourceModel, g *sonarqube.Group) {
	state.ID = types.StringValue(g.ID.String())
	state.Name = types.StringValue(g.Name)
	state.Description = types.StringValue(g.Description)
	state.Default = types.BoolValue(g.Default)
}
