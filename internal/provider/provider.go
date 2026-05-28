// Package provider implements the SonarCloud Terraform provider on the
// terraform-plugin-framework protocol-v6 server.
package provider

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"os"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/valiparsa/terraform-provider-sonarcloud/internal/sonarqube"
)

const defaultBaseURL = "https://sonarcloud.io"

var _ provider.Provider = &SonarCloudProvider{}

type SonarCloudProvider struct {
	version string
}

type SonarCloudProviderModel struct {
	URL          types.String `tfsdk:"url"`
	Token        types.String `tfsdk:"token"`
	Organization types.String `tfsdk:"organization"`
}

// New constructs a provider factory. `version` is normally injected at build
// time via `-ldflags '-X main.version=...'` so the bundled User-Agent and
// Terraform diagnostics reflect the released binary.
func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &SonarCloudProvider{version: version}
	}
}

func (p *SonarCloudProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "sonarcloud"
	resp.Version = p.version
}

func (p *SonarCloudProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description:         "Manages SonarCloud (sonarcloud.io) resources.",
		MarkdownDescription: "Manages SonarCloud (sonarcloud.io) resources.",
		Attributes: map[string]schema.Attribute{
			"url": schema.StringAttribute{
				MarkdownDescription: "Base URL of the SonarCloud API. Defaults to `https://sonarcloud.io`. " +
					"HTTPS is required (loopback hosts are allowed for local proxies). " +
					"Can also be set via the `SONARCLOUD_URL` environment variable.",
				Optional: true,
			},
			"token": schema.StringAttribute{
				MarkdownDescription: "User authentication token. Can also be set via the `SONARCLOUD_TOKEN` environment variable.",
				Optional:            true,
				Sensitive:           true,
			},
			"organization": schema.StringAttribute{
				MarkdownDescription: "Default SonarCloud organization key. Used by resources that do not set their own. Can also be set via the `SONARCLOUD_ORGANIZATION` environment variable.",
				Optional:            true,
			},
		},
	}
}

func (p *SonarCloudProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var config SonarCloudProviderModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Reject unknown values up front so we never silently fall through to env
	// vars when a downstream data source hasn't been resolved yet (e.g. a token
	// sourced from `data.vault_*`). Terraform docs require this pattern.
	if config.URL.IsUnknown() {
		resp.Diagnostics.AddAttributeError(
			path.Root("url"),
			"Unknown SonarCloud URL",
			"The provider cannot proceed with an unknown 'url'. Set a known value "+
				"or unset the attribute to use SONARCLOUD_URL / the default.",
		)
	}
	if config.Token.IsUnknown() {
		resp.Diagnostics.AddAttributeError(
			path.Root("token"),
			"Unknown SonarCloud token",
			"The provider cannot proceed with an unknown 'token'. Set a known value "+
				"or unset the attribute to use SONARCLOUD_TOKEN.",
		)
	}
	if config.Organization.IsUnknown() {
		resp.Diagnostics.AddAttributeError(
			path.Root("organization"),
			"Unknown SonarCloud organization",
			"The provider cannot proceed with an unknown 'organization'. Set a "+
				"known value or unset the attribute to use SONARCLOUD_ORGANIZATION.",
		)
	}
	if resp.Diagnostics.HasError() {
		return
	}

	// Belt-and-braces: never let a token value appear in tflog output even if
	// future code accidentally logs the model. The schema's Sensitive flag
	// already masks it in Terraform diagnostics; this masks the field key in
	// SDK-level logs as well.
	ctx = tflog.MaskFieldValuesWithFieldKeys(ctx, "token")

	baseURL := cmp.Or(config.URL.ValueString(), os.Getenv("SONARCLOUD_URL"), defaultBaseURL)
	if err := validateBaseURL(baseURL); err != nil {
		resp.Diagnostics.AddAttributeError(
			path.Root("url"),
			"Invalid SonarCloud URL",
			err.Error(),
		)
		return
	}

	token := cmp.Or(config.Token.ValueString(), os.Getenv("SONARCLOUD_TOKEN"))
	if token == "" {
		resp.Diagnostics.AddError(
			"Missing SonarCloud token",
			"The provider requires an authentication token. "+
				"Set the 'token' attribute in the provider block or the SONARCLOUD_TOKEN environment variable.",
		)
	}

	organization := cmp.Or(config.Organization.ValueString(), os.Getenv("SONARCLOUD_ORGANIZATION"))

	if resp.Diagnostics.HasError() {
		return
	}

	client := sonarqube.NewClient(baseURL, token, organization)
	client.UserAgent = "terraform-provider-sonarcloud/" + p.version

	tflog.Debug(ctx, "Configured SonarCloud provider", map[string]any{
		"url":          baseURL,
		"organization": organization,
		"version":      p.version,
	})

	resp.DataSourceData = client
	resp.ResourceData = client
}

func (p *SonarCloudProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		NewGroupResource,
		NewPermissionTemplateResource,
		NewPermissionsResource,
	}
}

func (p *SonarCloudProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return nil
}

// validateBaseURL rejects non-https URLs so the bearer token is never sent in
// cleartext. Loopback hosts may use http — useful for local proxies and tests.
func validateBaseURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("could not parse %q: %w", raw, err)
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return fmt.Errorf("URL %q is missing a scheme or host", raw)
	}
	if parsed.Scheme == "https" {
		return nil
	}
	if parsed.Scheme == "http" && isLoopback(parsed.Hostname()) {
		return nil
	}
	return fmt.Errorf(
		"URL %q uses scheme %q; HTTPS is required so the bearer token is not transmitted in cleartext "+
			"(loopback hosts may use http)",
		raw, parsed.Scheme,
	)
}

func isLoopback(host string) bool {
	switch host {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}
