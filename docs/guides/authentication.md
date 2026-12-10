---
page_title: "Authenticating to Office 365"
subcategory: "Authentication"
---

# Authenticating to Office 365

The provider signs in with the same library as the `azuread` and `azurerm` providers, so the arguments, the `ARM_*` environment variables and the order of the methods are the same:

1. Service Principal with a Client Certificate
2. Service Principal with a Client Secret
3. Service Principal with OpenID Connect (Azure DevOps, GitHub Actions, AKS Workload Identity or a ready token)
4. Managed Identity
5. Azure CLI

We recommend a Service Principal or a Managed Identity in pipelines and the Azure CLI on a workstation. A Service Principal and a Managed Identity need [additional configuration](service_principal_configuration) in Exchange Online.

## Azure CLI

```shell
az login --tenant 00000000-0000-0000-0000-000000000000
```

```terraform
provider "office365" {
  tenant_id = "00000000-0000-0000-0000-000000000000"
}
```

## Client Certificate

The certificate must be a PKCS#12 bundle (`.pfx`).

```terraform
provider "office365" {
  tenant_id                   = "00000000-0000-0000-0000-000000000000"
  client_id                   = "00000000-0000-0000-0000-000000000000"
  client_certificate_path     = "/path/to/certificate.pfx"
  client_certificate_password = var.client_certificate_password
}
```

## Client Secret

```shell
export ARM_TENANT_ID="00000000-0000-0000-0000-000000000000"
export ARM_CLIENT_ID="00000000-0000-0000-0000-000000000000"
export ARM_CLIENT_SECRET="..."
```

## OpenID Connect

```terraform
provider "office365" {
  tenant_id = "00000000-0000-0000-0000-000000000000"
  client_id = "00000000-0000-0000-0000-000000000000"
  use_oidc  = true
}
```

* **GitHub Actions** needs the permission `id-token: write`. The request URL and token are read from the environment.
* **Azure DevOps** with `TerraformTask` and a service connection that uses Workload Identity Federation needs no arguments when `environmentAzureRmUseIdTokenGeneration: true` is set: the task exports `ARM_USE_OIDC`, `ARM_OIDC_TOKEN`, `ARM_CLIENT_ID` and `ARM_TENANT_ID`. The resulting access token is valid for about an hour and cannot be renewed, as with `azuread`. For longer runs use `ado_pipeline_service_connection_id` together with the variable `SYSTEM_ACCESSTOKEN: $(System.AccessToken)`.
* **AKS Workload Identity** needs only `use_aks_workload_identity = true`.

## Managed Identity

```terraform
provider "office365" {
  use_msi   = true
  tenant_id = "00000000-0000-0000-0000-000000000000"
}
```
