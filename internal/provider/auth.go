package provider

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"strings"

	"github.com/hashicorp/go-azure-sdk/sdk/auth"
	"github.com/hashicorp/go-azure-sdk/sdk/environments"
)

type authValues struct {
	text map[string]string
	flag map[string]bool
}

// credentials turns the arguments into go-azure-sdk credentials by the rules of the
// azuread and azurerm providers.
func (v authValues) credentials(ctx context.Context) (*auth.Credentials, error) {
	aks := v.flag["use_aks_workload_identity"]

	clientID, err := fromFile("Client ID", v.text["client_id"], v.text["client_id_file_path"])
	if err != nil {
		return nil, err
	}
	clientSecret, err := fromFile("Client Secret", v.text["client_secret"], v.text["client_secret_file_path"])
	if err != nil {
		return nil, err
	}
	oidcToken, err := fromFile("OIDC token", v.text["oidc_token"], v.text["oidc_token_file_path"])
	if err != nil {
		return nil, err
	}
	tenantID := strings.TrimSpace(v.text["tenant_id"])
	if aks {
		if clientID, err = agree("Client ID", clientID, os.Getenv("AZURE_CLIENT_ID")); err != nil {
			return nil, err
		}
		if tenantID, err = agree("Tenant ID", tenantID, os.Getenv("AZURE_TENANT_ID")); err != nil {
			return nil, err
		}
		if oidcToken, err = fromFile("OIDC token", oidcToken, os.Getenv("AZURE_FEDERATED_TOKEN_FILE")); err != nil {
			return nil, err
		}
	}

	certificate, err := base64.StdEncoding.DecodeString(v.text["client_certificate"])
	if err != nil {
		return nil, fmt.Errorf("could not decode client certificate data: %w", err)
	}

	var env *environments.Environment
	if host := v.text["metadata_host"]; host != "" {
		env, err = environments.FromEndpoint(ctx, "https://"+host)
	} else {
		env, err = environments.FromName(v.text["environment"])
	}
	if err != nil {
		return nil, err
	}

	oidc := v.flag["use_oidc"] || aks
	return &auth.Credentials{
		Environment: *env,
		ClientID:    clientID,
		TenantID:    tenantID,

		ClientCertificateData:     certificate,
		ClientCertificatePassword: v.text["client_certificate_password"],
		ClientCertificatePath:     v.text["client_certificate_path"],
		ClientSecret:              clientSecret,

		OIDCAssertionToken:             oidcToken,
		OIDCTokenRequestURL:            v.text["oidc_request_url"],
		OIDCTokenRequestToken:          v.text["oidc_request_token"],
		ADOPipelineServiceConnectionID: v.text["ado_pipeline_service_connection_id"],

		CustomManagedIdentityEndpoint: v.text["msi_endpoint"],

		EnableAuthenticatingUsingAzureCLI:          v.flag["use_cli"],
		EnableAuthenticatingUsingClientCertificate: true,
		EnableAuthenticatingUsingClientSecret:      true,
		EnableAuthenticatingUsingManagedIdentity:   v.flag["use_msi"],
		EnableAuthenticationUsingGitHubOIDC:        oidc,
		EnableAuthenticationUsingADOPipelineOIDC:   oidc,
		EnableAuthenticationUsingOIDC:              oidc,
	}, nil
}

// fromFile returns the value or the content of the file. Both may be given only when they match.
func fromFile(what, value, file string) (string, error) {
	value = strings.TrimSpace(value)
	if file == "" {
		return value, nil
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("reading %s from file %q: %w", what, file, err)
	}
	content := strings.TrimSpace(string(raw))
	if value != "" && value != content {
		return "", fmt.Errorf("mismatch between supplied %s and supplied %s file contents - please either remove one or ensure they match", what, what)
	}
	return content, nil
}

func agree(what, value, aks string) (string, error) {
	if aks == "" {
		return value, nil
	}
	if value != "" && value != aks {
		return "", fmt.Errorf("mismatch between supplied %s and that provided by AKS Workload Identity - please remove, ensure they match, or disable use_aks_workload_identity", what)
	}
	return aks, nil
}
