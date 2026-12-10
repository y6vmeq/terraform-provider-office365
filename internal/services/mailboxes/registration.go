// Package mailboxes implements Exchange Online shared mailboxes and their permissions.
package mailboxes

import (
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/y6vmeq/terraform-provider-office365/internal/clients"
	"github.com/y6vmeq/terraform-provider-office365/internal/exchange"
)

// Resources lists the resources of this service.
func Resources() []func() resource.Resource {
	return []func() resource.Resource{
		func() resource.Resource { return &sharedMailboxResource{} },
		func() resource.Resource { return &permissionResource{kind: fullAccess} },
		func() resource.Resource { return &permissionResource{kind: sendAs} },
		func() resource.Resource { return &permissionResource{kind: sendOnBehalf} },
	}
}

// DataSources lists the data sources of this service.
func DataSources() []func() datasource.DataSource {
	return []func() datasource.DataSource{
		func() datasource.DataSource { return &sharedMailboxDataSource{} },
	}
}

func client(data any, diags *diag.Diagnostics) *exchange.Client {
	if data == nil { // the provider is not configured yet, for example during validation
		return nil
	}
	c, ok := data.(*clients.Client)
	if !ok {
		diags.AddError("Unexpected provider data", fmt.Sprintf("Expected *clients.Client, got %T. This is a bug in the provider.", data))
		return nil
	}
	return c.Exchange
}
