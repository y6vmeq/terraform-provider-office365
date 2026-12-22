# Terraform Provider for Office 365

Manages Microsoft 365 services that the AzureAD provider does not cover. It covers Exchange Online shared mailboxes (the mailbox itself, its addresses and its permissions) and RBAC for Applications (which mailboxes an application may access).

```hcl
provider "office365" {
  tenant_id = "00000000-0000-0000-0000-000000000000"
}

resource "office365_shared_mailbox" "support" {
  display_name         = "Support"
  mail_nickname        = "support"
  primary_smtp_address = "support@example.com"
}

resource "office365_mailbox_permission" "support_jane" {
  mailbox_id          = office365_shared_mailbox.support.id
  principal_object_id = azuread_user.jane.object_id
}
```

Authentication is the same as in `azuread` and `azurerm`, including the `ARM_*` variables. Documentation is in [docs](docs/index.md).

> Exchange Online has no documented REST API for shared mailboxes. The provider calls the endpoint that Microsoft's own `ExchangeOnlineManagement` PowerShell module uses. It can change without notice.

## Status

Early release: the interface can still change before 1.0. The tests run real Terraform against an emulator of Exchange Online. The whole life cycle has also been checked by hand on a real tenant, signed in with the Azure CLI.

## Development

Requires Go 1.26 and Terraform.

```shell
make test     # unit tests and provider tests, no tenant needed
make docs     # regenerate docs/ from the schema, examples/ and templates/
make install  # build into $GOPATH/bin
```

To try a local build, point Terraform at it in `~/.terraformrc`:

```hcl
provider_installation {
  dev_overrides {
    "y6vmeq/office365" = "/home/me/go/bin"
  }
  direct {}
}
```

Layout:

| Path | Content |
|---|---|
| `internal/provider` | provider configuration and tests |
| `internal/clients` | sign-in, one API client per service |
| `internal/exchange` | Exchange Online client: retries, replication, locking |
| `internal/exchange/exchangetest` | emulator for tests |
| `internal/services/<service>` | resources and data sources |

To add a service, create a package in `internal/services` and list its resources in `internal/provider/provider.go`.

A release needs the repository secrets `GPG_PRIVATE_KEY` and `PASSPHRASE` and a tag such as `v0.1.0`.

## License

[MPL-2.0](LICENSE). A community project, not affiliated with or supported by Microsoft or HashiCorp.
