// Package clients builds the API clients that resources use.
package clients

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/go-azure-sdk/sdk/auth"
	"github.com/hashicorp/go-azure-sdk/sdk/claims"
	"github.com/hashicorp/go-azure-sdk/sdk/environments"
	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/y6vmeq/terraform-provider-office365/internal/exchange"
	"github.com/y6vmeq/terraform-provider-office365/version"
)

// Client holds one API client per Microsoft 365 service.
type Client struct {
	TenantID string
	Exchange *exchange.Client
}

// Exchange returns the Exchange Online client from the data that the provider hands to a
// resource, or nil when the provider is not configured yet, for example during validation.
func Exchange(data any, diags *diag.Diagnostics) *exchange.Client {
	if data == nil {
		return nil
	}
	c, ok := data.(*Client)
	if !ok {
		diags.AddError("Unexpected provider data", fmt.Sprintf("Expected *clients.Client, got %T. This is a bug in the provider.", data))
		return nil
	}
	return c.Exchange
}

// Builder describes how to sign in.
type Builder struct {
	Credentials      auth.Credentials
	TerraformVersion string

	// The fields below are for tests: they replace the real service.
	ExchangeEndpoint string
	Authorizer       auth.Authorizer
	PollInterval     time.Duration
}

// exchangeEndpoints are the addresses that Connect-ExchangeOnline uses for each cloud.
var exchangeEndpoints = map[string]string{
	environments.AzurePublicCloud:       "https://outlook.office365.com",
	environments.AzureUSGovernmentCloud: "https://outlook.office365.us",
	"USGovernmentL5":                    "https://webmail.apps.mil",
	environments.AzureChinaCloud:        "https://partner.outlook.cn",
}

// Build signs in and returns the clients.
func (b Builder) Build(ctx context.Context) (*Client, error) {
	endpoint, authorizer := b.ExchangeEndpoint, b.Authorizer
	if endpoint == "" {
		var ok bool
		if endpoint, ok = exchangeEndpoints[b.Credentials.Environment.Name]; !ok {
			return nil, fmt.Errorf("the Exchange Online endpoint is not known for the cloud environment %q", b.Credentials.Environment.Name)
		}
	}
	if authorizer == nil {
		api := environments.NewApiEndpoint("ExchangeOnline", endpoint, nil).WithResourceIdentifier(endpoint)
		var err error
		if authorizer, err = auth.NewAuthorizerFromCredentials(ctx, b.Credentials, api); err != nil {
			return nil, fmt.Errorf("building the Exchange Online authorizer: %w", err)
		}
	}

	// Sign in now, as azuread and azurerm do. The ID token of a pipeline is valid for minutes,
	// and the first request to Exchange may come later than that.
	token, err := authorizer.Token(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("obtaining an access token for Exchange Online: %w", err)
	}
	tenantID := b.Credentials.TenantID
	if tenantID == "" { // Azure CLI and Managed Identity know the tenant, the configuration does not have to
		c, err := claims.ParseClaims(token)
		if err != nil {
			return nil, fmt.Errorf("reading the tenant ID from the access token: %w", err)
		}
		tenantID = c.TenantId
	}

	ex, err := exchange.NewClient(exchange.Options{
		Endpoint:   endpoint,
		TenantID:   strings.ToLower(tenantID),
		Authorizer: authorizer,
		UserAgent:  fmt.Sprintf("HashiCorp Terraform/%s terraform-provider-office365/%s", b.TerraformVersion, version.ProviderVersion),
	})
	if err != nil {
		return nil, err
	}
	if b.PollInterval > 0 {
		ex.PollInterval = b.PollInterval
	}
	return &Client{TenantID: tenantID, Exchange: ex}, nil
}
