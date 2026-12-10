# Configure Terraform
terraform {
  required_providers {
    office365 = {
      source  = "y6vmeq/office365"
      version = "~> 0.1"
    }
    azuread = {
      source  = "hashicorp/azuread"
      version = "~> 3.0"
    }
  }
}

# Configure the Office 365 Provider
provider "office365" {
  tenant_id = "00000000-0000-0000-0000-000000000000"
}

# Create a shared mailbox
resource "office365_shared_mailbox" "example" {
  display_name         = "Support"
  mail_nickname        = "support"
  primary_smtp_address = "support@example.com"
}

# Let a user open it
data "azuread_user" "example" {
  user_principal_name = "jdoe@example.com"
}

resource "office365_mailbox_permission" "example" {
  mailbox_id          = office365_shared_mailbox.example.id
  principal_object_id = data.azuread_user.example.object_id
}
