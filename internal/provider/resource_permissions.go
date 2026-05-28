package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/valiparsa/terraform-provider-sonarcloud/internal/sonarqube"
)

// validPermissions is the project-scope permission enum per
// /api/permissions/{add,remove}_group_to_template on SonarCloud.
// Source: https://sonarcloud.io/api/webservices/list — possibleValues for
// the `permission` parameter.
var validPermissions = []string{
	"admin",
	"architectureadmin",
	"codeviewer",
	"issueadmin",
	"scan",
	"securityhotspotadmin",
	"user",
}

var (
	_ resource.Resource                = &PermissionsResource{}
	_ resource.ResourceWithConfigure   = &PermissionsResource{}
	_ resource.ResourceWithImportState = &PermissionsResource{}
)

// permissionAPI is the subset of the SonarQube client used by the permissions
// resource. Extracted so business logic can be exercised with a fake client.
type permissionAPI interface {
	AddGroupToTemplate(ctx context.Context, templateID, groupName, permission, organization string) error
	RemoveGroupFromTemplate(ctx context.Context, templateID, groupName, permission, organization string) error
	GetPermissionTemplate(ctx context.Context, templateID, organization string) (*sonarqube.PermissionTemplate, error)
	GetTemplateGroupPermissions(ctx context.Context, templateID, groupName, organization string) ([]string, error)
}

type PermissionsResource struct {
	client permissionAPI
}

type PermissionsResourceModel struct {
	ID           types.String `tfsdk:"id"`
	GroupName    types.String `tfsdk:"group_name"`
	TemplateID   types.String `tfsdk:"template_id"`
	Permissions  types.Set    `tfsdk:"permissions"`
	Organization types.String `tfsdk:"organization"`
}

func NewPermissionsResource() resource.Resource {
	return &PermissionsResource{}
}

func (r *PermissionsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_permissions"
}

func (r *PermissionsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description:         "Manages the set of permissions granted to a group on a SonarCloud permission template.",
		MarkdownDescription: "Manages the set of permissions granted to a group on a SonarCloud permission template.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Composite id: `<template_id>:<group_name>`.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"group_name": schema.StringAttribute{
				MarkdownDescription: "Group to grant permissions to. Changing this forces a new resource.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"template_id": schema.StringAttribute{
				MarkdownDescription: "Permission template id to apply the permissions on. Changing this forces a new resource.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"permissions": schema.SetAttribute{
				MarkdownDescription: fmt.Sprintf(
					"Permissions to grant. Valid values: %s.",
					joinQuoted(validPermissions),
				),
				Required:    true,
				ElementType: types.StringType,
				Validators: []validator.Set{
					setvalidator.SizeAtLeast(1),
					setvalidator.ValueStringsAre(stringvalidator.OneOf(validPermissions...)),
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

func (r *PermissionsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *PermissionsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan PermissionsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	planPerms, diags := extractPermissions(ctx, plan.Permissions)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Granting permissions to group", map[string]any{
		"template_id": plan.TemplateID.ValueString(),
		"group":       plan.GroupName.ValueString(),
		"permissions": planPerms,
	})

	if err := addGroupPermissions(ctx, r.client,
		plan.TemplateID.ValueString(),
		plan.GroupName.ValueString(),
		plan.Organization.ValueString(),
		planPerms,
	); err != nil {
		resp.Diagnostics.AddError("Error granting permissions to group", err.Error())
		return
	}

	plan.ID = types.StringValue(permissionsID(plan.TemplateID.ValueString(), plan.GroupName.ValueString()))
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *PermissionsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state PermissionsResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Verify the template still exists; if not, drop the resource from state so
	// the next plan recreates it (or no-ops if the user removed it on purpose).
	_, err := r.client.GetPermissionTemplate(ctx, state.TemplateID.ValueString(), state.Organization.ValueString())
	if err != nil {
		if _, ok := errors.AsType[*sonarqube.NotFoundError](err); ok {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading SonarCloud permission template", err.Error())
		return
	}

	// Reconcile the permissions set against what SonarCloud actually has.
	// An out-of-band removal (or a Create that didn't fully stick) must surface
	// to the next plan as drift; previously this method trusted prior state and
	// silently masked the divergence.
	serverPerms, err := r.client.GetTemplateGroupPermissions(ctx,
		state.TemplateID.ValueString(),
		state.GroupName.ValueString(),
		state.Organization.ValueString(),
	)
	if err != nil {
		resp.Diagnostics.AddError("Error reading SonarCloud template group permissions", err.Error())
		return
	}

	permsValue, diags := types.SetValueFrom(ctx, types.StringType, serverPerms)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	state.Permissions = permsValue

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *PermissionsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state PermissionsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	currentPerms, d := extractPermissions(ctx, state.Permissions)
	resp.Diagnostics.Append(d...)
	desiredPerms, d := extractPermissions(ctx, plan.Permissions)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}

	toAdd, toRemove := sonarqube.DiffPermissions(currentPerms, desiredPerms)

	tflog.Debug(ctx, "Reconciling group permissions", map[string]any{
		"template_id": plan.TemplateID.ValueString(),
		"group":       plan.GroupName.ValueString(),
		"add":         toAdd,
		"remove":      toRemove,
	})

	if err := addGroupPermissions(ctx, r.client,
		plan.TemplateID.ValueString(),
		plan.GroupName.ValueString(),
		plan.Organization.ValueString(),
		toAdd,
	); err != nil {
		resp.Diagnostics.AddError("Error granting permissions to group", err.Error())
		return
	}
	if err := removeGroupPermissions(ctx, r.client,
		plan.TemplateID.ValueString(),
		plan.GroupName.ValueString(),
		plan.Organization.ValueString(),
		toRemove,
		false,
	); err != nil {
		resp.Diagnostics.AddError("Error revoking permissions from group", err.Error())
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *PermissionsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state PermissionsResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	perms, diags := extractPermissions(ctx, state.Permissions)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := removeGroupPermissions(ctx, r.client,
		state.TemplateID.ValueString(),
		state.GroupName.ValueString(),
		state.Organization.ValueString(),
		perms,
		true,
	); err != nil {
		resp.Diagnostics.AddError("Error revoking permissions from group", err.Error())
	}
}

// ImportState supports `terraform import sonarcloud_permissions.example <organization>/<template_id>:<group_name>`.
// Permissions are seeded empty here; the framework's follow-up Read populates
// them from the server.
func (r *PermissionsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	org, rest, ok := splitImportID(req.ID)
	if !ok {
		resp.Diagnostics.AddError("Invalid import ID", "Expected '<organization>/<template_id>:<group_name>'.")
		return
	}
	templateID, groupName, ok := splitPermissionsID(rest)
	if !ok {
		resp.Diagnostics.AddError("Invalid import ID", "Expected '<organization>/<template_id>:<group_name>'.")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), permissionsID(templateID, groupName))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("organization"), org)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("template_id"), templateID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("group_name"), groupName)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("permissions"), []string{})...)
}

// addGroupPermissions grants each permission to the group; aborts on the first
// error. The wrapped error names the offending permission for diagnostics.
func addGroupPermissions(ctx context.Context, api permissionAPI, templateID, groupName, organization string, perms []string) error {
	for _, p := range perms {
		if err := api.AddGroupToTemplate(ctx, templateID, groupName, p, organization); err != nil {
			return fmt.Errorf("granting permission %q to group %q: %w", p, groupName, err)
		}
	}
	return nil
}

// removeGroupPermissions revokes each permission from the group. When
// ignoreNotFound is true, a NotFoundError or 404 on the underlying API call is
// treated as success (used by Delete when the template has already been
// removed out-of-band).
func removeGroupPermissions(ctx context.Context, api permissionAPI, templateID, groupName, organization string, perms []string, ignoreNotFound bool) error {
	for _, p := range perms {
		err := api.RemoveGroupFromTemplate(ctx, templateID, groupName, p, organization)
		if err == nil {
			continue
		}
		if ignoreNotFound && isNotFound(err) {
			return nil
		}
		return fmt.Errorf("revoking permission %q from group %q: %w", p, groupName, err)
	}
	return nil
}

func isNotFound(err error) bool {
	if _, ok := errors.AsType[*sonarqube.NotFoundError](err); ok {
		return true
	}
	return sonarqube.IsAPIErrorWithStatus(err, http.StatusNotFound)
}

// extractPermissions reads a types.Set[String] into a sorted []string, preserving stable iteration.
func extractPermissions(ctx context.Context, set types.Set) ([]string, diag.Diagnostics) {
	if set.IsNull() || set.IsUnknown() {
		return nil, nil
	}
	var out []string
	diags := set.ElementsAs(ctx, &out, false)
	sort.Strings(out)
	return out, diags
}

func permissionsID(templateID, groupName string) string {
	return templateID + ":" + groupName
}

func splitPermissionsID(raw string) (templateID, groupName string, ok bool) {
	// Split on the first ':' so template_id (a UUID) stays intact even if the
	// group name happens to contain a colon.
	tpl, grp, found := strings.Cut(raw, ":")
	if !found || tpl == "" || grp == "" {
		return "", "", false
	}
	return tpl, grp, true
}

func joinQuoted(values []string) string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = fmt.Sprintf("%q", v)
	}
	return strings.Join(out, ", ")
}
