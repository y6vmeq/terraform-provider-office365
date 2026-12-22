---
page_title: "Configuring a Service Principal"
subcategory: "Authentication"
---

# Configuring a Service Principal

A Service Principal needs two things: the permission to call Exchange Online and a role that says what it may do there.

## Permission to call Exchange Online

Assign the application role `Exchange.ManageAsApp` of the API `Office 365 Exchange Online`:

```terraform
data "azuread_service_principal" "exchange" {
  client_id = "00000002-0000-0ff1-ce00-000000000000" # Office 365 Exchange Online
}

resource "azuread_application_registration" "terraform" {
  display_name = "terraform-office365"
}

resource "azuread_service_principal" "terraform" {
  client_id = azuread_application_registration.terraform.client_id
}

resource "azuread_app_role_assignment" "exchange" {
  app_role_id         = data.azuread_service_principal.exchange.app_role_ids["Exchange.ManageAsApp"]
  principal_object_id = azuread_service_principal.terraform.object_id
  resource_object_id  = data.azuread_service_principal.exchange.object_id
}
```

## Role in Exchange Online

Without a role every change fails with `unexpected status 403`.

### Directory role

The simplest way is the Microsoft Entra role `Exchange Administrator`. It allows everything in Exchange Online, including access to every mailbox.

For `terraform plan` alone `Global Reader` is enough.

### Permissions of applications

`office365_service_principal`, `office365_management_scope` and `office365_application_role_assignment` change the roles of Exchange Online itself, so they need the Microsoft Entra role `Exchange Administrator`. `Exchange Recipient Administrator` is not enough.

### Role limited to shared mailboxes

~> This setup follows the Microsoft documentation but has not been tested with the provider yet.

Run once as an administrator, with the `ExchangeOnlineManagement` PowerShell module:

```powershell
New-ServicePrincipal -AppId <client ID> -ObjectId <object ID of the service principal> -DisplayName "terraform-office365"

New-ManagementScope -Name "Shared mailboxes" -RecipientRestrictionFilter "RecipientTypeDetails -eq 'SharedMailbox'"

New-RoleGroup -Name "Terraform shared mailboxes" `
  -Roles "Mail Recipient Creation", "Mail Recipients" `
  -CustomRecipientWriteScope "Shared mailboxes"

Add-RoleGroupMember -Identity "Terraform shared mailboxes" -Member <object ID of the service principal>
```
