data "azuread_user" "example" {
  user_principal_name = "jdoe@example.com"
}

resource "office365_shared_mailbox" "example" {
  display_name         = "Support"
  mail_nickname        = "support"
  primary_smtp_address = "support@example.com"
}

resource "office365_mailbox_permission" "example" {
  mailbox_id          = office365_shared_mailbox.example.id
  principal_object_id = data.azuread_user.example.object_id
  automapping_enabled = false
}
