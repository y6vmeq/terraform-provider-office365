resource "azuread_application" "example" {
  display_name = "invoice-robot"
}

resource "azuread_service_principal" "example" {
  client_id = azuread_application.example.client_id
}

resource "office365_service_principal" "example" {
  object_id    = azuread_service_principal.example.object_id
  client_id    = azuread_service_principal.example.client_id
  display_name = azuread_application.example.display_name
}
