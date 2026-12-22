resource "office365_shared_mailbox" "example" {
  display_name         = "Support"
  mail_nickname        = "support"
  primary_smtp_address = "support@example.com"
}

resource "office365_management_scope" "example" {
  name             = "mailbox-support"
  recipient_filter = "Alias -eq '${office365_shared_mailbox.example.mail_nickname}'"
}
