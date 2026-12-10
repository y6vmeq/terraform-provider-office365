resource "office365_shared_mailbox" "example" {
  display_name         = "Support"
  mail_nickname        = "support"
  primary_smtp_address = "support@example.com"
  email_aliases        = ["help@example.com"]

  message_copy_for_sent_as_enabled        = true
  message_copy_for_send_on_behalf_enabled = true

  timeouts {
    create = "20m"
  }
}
