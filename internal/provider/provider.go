// Package provider implements the office365 provider.
package provider

import (
	"context"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/y6vmeq/terraform-provider-office365/internal/clients"
	"github.com/y6vmeq/terraform-provider-office365/internal/services/applications"
	"github.com/y6vmeq/terraform-provider-office365/internal/services/mailboxes"
	"github.com/y6vmeq/terraform-provider-office365/version"
)

type office365Provider struct {
	// prepare lets tests replace the real service.
	prepare func(*clients.Builder)
}

// New returns the provider.
func New() provider.Provider { return &office365Provider{} }

// setting is an argument with the same name, meaning and environment variables as in the
// azuread and azurerm providers.
type setting struct {
	name        string
	env         []string
	fallback    string
	isBool      bool
	sensitive   bool
	description string
}

var settings = []setting{
	{name: "client_id", env: []string{"ARM_CLIENT_ID"}, description: "The Client ID which should be used for Service Principal authentication."},
	{name: "client_id_file_path", env: []string{"ARM_CLIENT_ID_FILE_PATH"}, description: "The path to a file containing the Client ID which should be used for Service Principal authentication."},
	{name: "tenant_id", env: []string{"ARM_TENANT_ID"}, description: "The Tenant ID which should be used. When it is not set, the tenant of the Azure CLI account or of the Managed Identity is used."},
	{name: "environment", env: []string{"ARM_ENVIRONMENT"}, fallback: "global", description: "The cloud environment which should be used. Possible values are: `global` (also `public`), `usgovernmentl4` (also `usgovernment`), `usgovernmentl5` (also `dod`), and `china`. Defaults to `global`. Not used and should not be specified when `metadata_host` is specified."},
	{name: "metadata_host", env: []string{"ARM_METADATA_HOSTNAME"}, description: "The Hostname which should be used for the Azure Metadata Service."},

	{name: "client_certificate", env: []string{"ARM_CLIENT_CERTIFICATE"}, sensitive: true, description: "Base64 encoded PKCS#12 certificate bundle to use when authenticating as a Service Principal using a Client Certificate."},
	{name: "client_certificate_password", env: []string{"ARM_CLIENT_CERTIFICATE_PASSWORD"}, sensitive: true, description: "The password to decrypt the Client Certificate. For use when authenticating as a Service Principal using a Client Certificate."},
	{name: "client_certificate_path", env: []string{"ARM_CLIENT_CERTIFICATE_PATH"}, description: "The path to the Client Certificate (PKCS#12) associated with the Service Principal for use when authenticating as a Service Principal using a Client Certificate."},

	{name: "client_secret", env: []string{"ARM_CLIENT_SECRET"}, sensitive: true, description: "The application password to use when authenticating as a Service Principal using a Client Secret."},
	{name: "client_secret_file_path", env: []string{"ARM_CLIENT_SECRET_FILE_PATH"}, description: "The path to a file containing the application password to use when authenticating as a Service Principal using a Client Secret."},

	{name: "use_oidc", env: []string{"ARM_USE_OIDC"}, isBool: true, fallback: "false", description: "Allow OpenID Connect to be used for authentication."},
	{name: "oidc_token", env: []string{"ARM_OIDC_TOKEN"}, sensitive: true, description: "The ID token for use when authenticating as a Service Principal using OpenID Connect."},
	{name: "oidc_token_file_path", env: []string{"ARM_OIDC_TOKEN_FILE_PATH"}, description: "The path to a file containing an ID token for use when authenticating as a Service Principal using OpenID Connect."},
	{name: "ado_pipeline_service_connection_id", env: []string{"ARM_ADO_PIPELINE_SERVICE_CONNECTION_ID", "ARM_OIDC_AZURE_SERVICE_CONNECTION_ID"}, description: "The Azure DevOps Pipeline Service Connection ID."},
	{name: "oidc_request_token", env: []string{"ARM_OIDC_REQUEST_TOKEN", "ACTIONS_ID_TOKEN_REQUEST_TOKEN", "SYSTEM_ACCESSTOKEN"}, sensitive: true, description: "The bearer token for the request to the OIDC provider. For use when authenticating as a Service Principal using OpenID Connect."},
	{name: "oidc_request_url", env: []string{"ARM_OIDC_REQUEST_URL", "ACTIONS_ID_TOKEN_REQUEST_URL", "SYSTEM_OIDCREQUESTURI"}, description: "The URL for the OIDC provider from which to request an ID token. For use when authenticating as a Service Principal using OpenID Connect."},
	{name: "use_aks_workload_identity", env: []string{"ARM_USE_AKS_WORKLOAD_IDENTITY"}, isBool: true, fallback: "false", description: "Allow Azure AKS Workload Identity to be used for Authentication."},

	{name: "use_cli", env: []string{"ARM_USE_CLI"}, isBool: true, fallback: "true", description: "Allow Azure CLI to be used for Authentication."},

	{name: "use_msi", env: []string{"ARM_USE_MSI"}, isBool: true, fallback: "false", description: "Allow Managed Identity to be used for Authentication."},
	{name: "msi_endpoint", env: []string{"ARM_MSI_ENDPOINT"}, description: "The path to a custom endpoint for Managed Identity - in most circumstances this should be detected automatically."},
}

func (p *office365Provider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "office365"
	resp.Version = version.ProviderVersion
}

func (p *office365Provider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages Microsoft 365 (Office 365) services that the AzureAD provider does not cover, starting with Exchange Online shared mailboxes.",
		Attributes:          map[string]schema.Attribute{},
	}
	for _, s := range settings {
		d := s.description + " This can also be sourced from the `" + strings.Join(s.env, "` or `") + "` environment variable."
		if s.isBool {
			d += " Defaults to `" + s.fallback + "`."
			resp.Schema.Attributes[s.name] = schema.BoolAttribute{Optional: true, MarkdownDescription: d}
		} else {
			resp.Schema.Attributes[s.name] = schema.StringAttribute{Optional: true, Sensitive: s.sensitive, MarkdownDescription: d}
		}
	}
}

func (p *office365Provider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	values := authValues{text: map[string]string{}, flag: map[string]bool{}}
	for _, s := range settings {
		at := path.Root(s.name)
		value := s.fallback
		for _, e := range s.env {
			if v := os.Getenv(e); v != "" {
				value = v
				break
			}
		}
		if s.isBool {
			var v types.Bool
			resp.Diagnostics.Append(req.Config.GetAttribute(ctx, at, &v)...)
			if v.IsUnknown() {
				resp.Diagnostics.AddAttributeError(at, "Unknown provider configuration value", "`"+s.name+"` depends on a value that is known only after apply.")
				continue
			}
			b, err := strconv.ParseBool(value)
			if err != nil && v.IsNull() {
				resp.Diagnostics.AddAttributeError(at, "Invalid environment variable", "`"+strings.Join(s.env, "` or `")+"` must be a boolean, got: "+value)
				continue
			}
			if !v.IsNull() {
				b = v.ValueBool()
			}
			values.flag[s.name] = b
			continue
		}
		var v types.String
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, at, &v)...)
		if v.IsUnknown() {
			resp.Diagnostics.AddAttributeError(at, "Unknown provider configuration value", "`"+s.name+"` depends on a value that is known only after apply.")
			continue
		}
		if !v.IsNull() {
			value = v.ValueString()
		}
		values.text[s.name] = value
	}
	if resp.Diagnostics.HasError() {
		return
	}

	builder := clients.Builder{TerraformVersion: req.TerraformVersion}
	if p.prepare != nil {
		p.prepare(&builder)
	} else {
		credentials, err := values.credentials(ctx)
		if err != nil {
			resp.Diagnostics.AddError("Invalid provider configuration", err.Error())
			return
		}
		builder.Credentials = *credentials
	}
	client, err := builder.Build(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to build the Microsoft 365 client", err.Error())
		return
	}
	resp.ResourceData, resp.DataSourceData = client, client
}

func (p *office365Provider) Resources(context.Context) []func() resource.Resource {
	return slices.Concat(mailboxes.Resources(), applications.Resources())
}

func (p *office365Provider) DataSources(context.Context) []func() datasource.DataSource {
	return mailboxes.DataSources()
}
