package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/go-azure-sdk/sdk/auth"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"golang.org/x/oauth2"

	"github.com/y6vmeq/terraform-provider-office365/internal/clients"
	"github.com/y6vmeq/terraform-provider-office365/internal/exchange/exchangetest"
)

type staticToken struct{}

func (staticToken) Token(context.Context, *http.Request) (*oauth2.Token, error) {
	return &oauth2.Token{AccessToken: "test"}, nil
}
func (staticToken) AuxiliaryTokens(context.Context, *http.Request) ([]*oauth2.Token, error) {
	return nil, nil
}

type factories = map[string]func() (tfprotov6.ProviderServer, error)

// emulated returns the provider connected to an Exchange Online emulator.
func emulated(t *testing.T) (*exchangetest.Server, factories) {
	t.Helper()
	s := exchangetest.New()
	t.Cleanup(s.Close)
	p := &office365Provider{prepare: func(b *clients.Builder) {
		b.ExchangeEndpoint, b.Authorizer = s.URL, staticToken{}
		b.Credentials.TenantID = "00000000-0000-0000-0000-000000000001"
		b.PollInterval = 5 * time.Millisecond
	}}
	return s, factories{"office365": providerserver.NewProtocol6WithError(p)}
}

func TestProviderSchema(t *testing.T) {
	var resp provider.SchemaResponse
	New().Schema(context.Background(), provider.SchemaRequest{}, &resp)
	if d := resp.Schema.ValidateImplementation(context.Background()); d.HasError() {
		t.Fatal(d)
	}
	for _, name := range []string{"client_secret", "client_certificate", "client_certificate_password", "oidc_token", "oidc_request_token"} {
		if !resp.Schema.Attributes[name].IsSensitive() {
			t.Errorf("%s must be sensitive", name)
		}
	}
}

func clearAuthEnv(t *testing.T) {
	t.Helper()
	for _, e := range []string{"AZURE_CLIENT_ID", "AZURE_TENANT_ID", "AZURE_FEDERATED_TOKEN_FILE"} {
		t.Setenv(e, "")
	}
}

func values(text map[string]string, flags ...string) authValues {
	v := authValues{text: text, flag: map[string]bool{}}
	if v.text["environment"] == "" {
		v.text["environment"] = "global"
	}
	for _, f := range flags {
		v.flag[f] = true
	}
	return v
}

func TestCredentials(t *testing.T) {
	clearAuthEnv(t)
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	c, err := values(map[string]string{"client_id": "app", "tenant_id": "tenant", "client_secret_file_path": write("secret", "s3cret\n")}, "use_cli").credentials(context.Background())
	if err != nil || c.ClientSecret != "s3cret" || !c.EnableAuthenticatingUsingAzureCLI || c.EnableAuthenticationUsingOIDC {
		t.Fatalf("%v %+v", err, c)
	}
	c, err = values(map[string]string{"oidc_token": "token"}, "use_oidc").credentials(context.Background())
	if err != nil || !c.EnableAuthenticationUsingOIDC || !c.EnableAuthenticationUsingGitHubOIDC || !c.EnableAuthenticationUsingADOPipelineOIDC || c.OIDCAssertionToken != "token" {
		t.Fatalf("%v %+v", err, c)
	}

	t.Setenv("AZURE_CLIENT_ID", "aks-app")
	t.Setenv("AZURE_TENANT_ID", "aks-tenant")
	t.Setenv("AZURE_FEDERATED_TOKEN_FILE", write("token", "aks-token"))
	c, err = values(map[string]string{}, "use_aks_workload_identity").credentials(context.Background())
	if err != nil || c.ClientID != "aks-app" || c.TenantID != "aks-tenant" || c.OIDCAssertionToken != "aks-token" || !c.EnableAuthenticationUsingOIDC {
		t.Fatalf("%v %+v", err, c)
	}

	for name, v := range map[string]authValues{
		"two different client IDs": values(map[string]string{"client_id": "a", "client_id_file_path": write("id", "b")}),
		"missing file":             values(map[string]string{"oidc_token_file_path": filepath.Join(dir, "absent")}),
		"not base64":               values(map[string]string{"client_certificate": "%%%"}),
		"unknown cloud":            values(map[string]string{"environment": "mars"}),
		"different AKS tenant":     values(map[string]string{"tenant_id": "other"}, "use_aks_workload_identity"),
	} {
		if _, err := v.credentials(context.Background()); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

// The token must be requested for Exchange Online, with the flow that azuread uses.
func TestClientSecretSignIn(t *testing.T) {
	clearAuthEnv(t)
	var form string
	login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		form = r.URL.Path + " " + r.Form.Get("scope") + " " + r.Form.Get("client_id")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"x","token_type":"Bearer","expires_in":3600}`))
	}))
	defer login.Close()

	c, err := values(map[string]string{"client_id": "app", "tenant_id": "tenant", "client_secret": "secret"}).credentials(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	c.Environment.Authorization.LoginEndpoint = login.URL
	var used auth.Authorizer
	b := clients.Builder{Credentials: *c, OnAuthorizer: func(a auth.Authorizer) { used = a }}
	if _, err := b.Build(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := used.Token(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if want := "/tenant/oauth2/v2.0/token https://outlook.office365.com/.default app"; form != want {
		t.Fatalf("got %q, want %q", form, want)
	}
}

func lines(s ...string) string { return strings.Join(s, "\n") }
