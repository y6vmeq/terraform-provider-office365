data "azuread_service_principal" "example" {
  display_name = "invoice-robot"
}

resource "office365_service_principal" "example" {
  object_id    = data.azuread_service_principal.example.object_id
  client_id    = data.azuread_service_principal.example.client_id
  display_name = "invoice-robot"
}

resource "office365_management_scope" "example" {
  name             = "mailbox-support"
  recipient_filter = "Alias -eq 'support'"
}

resource "office365_application_role_assignment" "example" {
  name                        = "invoice-robot-Mail.Read-support"
  role_name                   = "Application Mail.Read"
  service_principal_object_id = office365_service_principal.example.object_id
  management_scope_id         = office365_management_scope.example.id
}
