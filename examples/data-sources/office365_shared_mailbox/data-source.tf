data "office365_shared_mailbox" "example" {
  primary_smtp_address = "info@example.com"
}

output "object_id" {
  value = data.office365_shared_mailbox.example.object_id
}
