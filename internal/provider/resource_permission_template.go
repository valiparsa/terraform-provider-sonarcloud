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
	_ resource.Resource                = &PermissionTemplateResource{}
	_ resource.ResourceWithConfigure   = &PermissionTemplateResource{}
	_ resource.ResourceWithImportState = &PermissionTemplateResource{}
)

// permissionTemplateAPI is the subset of the SonarQube client used by
// PermissionTemplateResource. Extracted to keep resource methods testable.
type permissionTemplateAPI interface {
	CreatePermissionTemplate(ctx context.Context, in sonarqube.PermissionTemplateInput) (*sonarqube.PermissionTemplate, error)
	UpdatePermissionTemplate(ctx context.Context, templateID string, in sonarqube.PermissionTemplateInput) (*sonarqube.PermissionTemplate, error)
	DeletePermissionTemplate(ctx context.Context, templateID, organization string) error
	GetPermissionTemplate(ctx context.Context, templateID, organization string) (*sonarqube.PermissionTemplate, error)
}

type PermissionTemplateResource struct {
	client permissionTemplateAPI
}

type PermissionTemplateResourceModel struct {
	ID                types.String `tfsdk:"id"`
	Name              types.String `tfsdk:"name"`
	Description       types.String `tfsdk:"description"`
	ProjectKeyPattern types.String `tfsdk:"project_key_pattern"`
	Organization      types.String `tfsdk:"organization"`
}

func NewPermissionTemplateResource() resource.Resource {
	return &PermissionTemplateResource{}
}

func (r *PermissionTemplateResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_permission_template"
}

func (r *PermissionTemplateResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description:         "Manages a SonarCloud permission template.",
		MarkdownDescription: "Manages a SonarCloud permission template.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Server-assigned template id.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Display name of the template. Renaming is applied in place via `/api/permissions/update_template`.",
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
			"project_key_pattern": schema.StringAttribute{
				MarkdownDescription: "Java regular expression matching project keys the template applies to.",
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
		},
	}
}

func (r *PermissionTemplateResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *PermissionTemplateResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan PermissionTemplateResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Creating SonarCloud permission template", map[string]any{
		"name":         plan.Name.ValueString(),
		"organization": plan.Organization.ValueString(),
	})

	tpl, err := r.client.CreatePermissionTemplate(ctx, sonarqube.PermissionTemplateInput{
		Name:              plan.Name.ValueString(),
		Description:       strPtrIfKnown(plan.Description),
		ProjectKeyPattern: strPtrIfKnown(plan.ProjectKeyPattern),
		Organization:      plan.Organization.ValueString(),
	})
	if err != nil {
		resp.Diagnostics.AddError("Error creating SonarCloud permission template", err.Error())
		return
	}

	applyTemplateToState(&plan, tpl)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *PermissionTemplateResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state PermissionTemplateResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tpl, err := r.client.GetPermissionTemplate(ctx, state.ID.ValueString(), state.Organization.ValueString())
	if err != nil {
		if _, ok := errors.AsType[*sonarqube.NotFoundError](err); ok {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading SonarCloud permission template", err.Error())
		return
	}

	applyTemplateToState(&state, tpl)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *PermissionTemplateResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan PermissionTemplateResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Updating SonarCloud permission template", map[string]any{
		"id":   plan.ID.ValueString(),
		"name": plan.Name.ValueString(),
	})

	tpl, err := r.client.UpdatePermissionTemplate(ctx, plan.ID.ValueString(), sonarqube.PermissionTemplateInput{
		Name:              plan.Name.ValueString(),
		Description:       strPtrIfKnown(plan.Description),
		ProjectKeyPattern: strPtrIfKnown(plan.ProjectKeyPattern),
	})
	if err != nil {
		resp.Diagnostics.AddError("Error updating SonarCloud permission template", err.Error())
		return
	}

	applyTemplateToState(&plan, tpl)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *PermissionTemplateResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state PermissionTemplateResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Deleting SonarCloud permission template", map[string]any{
		"id": state.ID.ValueString(),
	})

	err := r.client.DeletePermissionTemplate(ctx, state.ID.ValueString(), state.Organization.ValueString())
	if err != nil {
		if _, ok := errors.AsType[*sonarqube.NotFoundError](err); ok {
			return
		}
		resp.Diagnostics.AddError("Error deleting SonarCloud permission template", err.Error())
	}
}

// ImportState supports `terraform import sonarcloud_permission_template.example <organization>/<template_id>`.
// Organization is required because the API is org-scoped.
func (r *PermissionTemplateResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	org, id, ok := splitImportID(req.ID)
	if !ok {
		resp.Diagnostics.AddError(
			"Invalid import ID",
			"Expected '<organization>/<template_id>'.",
		)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("organization"), org)...)
}

func applyTemplateToState(state *PermissionTemplateResourceModel, tpl *sonarqube.PermissionTemplate) {
	state.ID = types.StringValue(tpl.ID)
	state.Name = types.StringValue(tpl.Name)
	state.Description = types.StringValue(tpl.Description)
	state.ProjectKeyPattern = types.StringValue(tpl.ProjectKeyPattern)
}
