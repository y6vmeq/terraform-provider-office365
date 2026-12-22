// Package applications implements RBAC for Applications in Exchange Online: which mailboxes
// an application may access without a signed-in user.
package applications

import (
	"context"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
)

const forceNew = " Changing this forces a new resource to be created."

// Resources lists the resources of this service.
func Resources() []func() resource.Resource {
	return []func() resource.Resource{
		func() resource.Resource { return &servicePrincipalResource{} },
		func() resource.Resource { return &managementScopeResource{} },
		func() resource.Resource { return &roleAssignmentResource{} },
	}
}

func replace() []planmodifier.String {
	return []planmodifier.String{stringplanmodifier.RequiresReplace()}
}

func computedID(description string) schema.StringAttribute {
	return schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}, MarkdownDescription: description}
}

func timeoutsBlock(ctx context.Context) map[string]schema.Block {
	return map[string]schema.Block{"timeouts": timeouts.Block(ctx, timeouts.Opts{Create: true, Read: true, Update: true, Delete: true,
		CreateDescription: "(Defaults to 10 minutes) Used when creating the resource.",
		ReadDescription:   "(Defaults to 5 minutes) Used when retrieving the resource.",
		UpdateDescription: "(Defaults to 10 minutes) Used when updating the resource.",
		DeleteDescription: "(Defaults to 10 minutes) Used when deleting the resource."})}
}

// limit applies one of the configured timeouts to the context.
func limit(ctx context.Context, get func(context.Context, time.Duration) (time.Duration, diag.Diagnostics), fallback time.Duration, diags *diag.Diagnostics) (context.Context, context.CancelFunc) {
	d, more := get(ctx, fallback)
	diags.Append(more...)
	return context.WithTimeout(ctx, d)
}
