package applications

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/y6vmeq/terraform-provider-office365/internal/clients"
	"github.com/y6vmeq/terraform-provider-office365/internal/exchange"
	"github.com/y6vmeq/terraform-provider-office365/internal/tf"
)

var _ resource.ResourceWithImportState = &roleAssignmentResource{}

type roleAssignmentResource struct{ client *exchange.Client }

type roleAssignmentModel struct {
	ID                types.String   `tfsdk:"id"`
	Name              types.String   `tfsdk:"name"`
	RoleName          types.String   `tfsdk:"role_name"`
	PrincipalObjectID types.String   `tfsdk:"service_principal_object_id"`
	ManagementScopeID types.String   `tfsdk:"management_scope_id"`
	Timeouts          timeouts.Value `tfsdk:"timeouts"`
}

func (r *roleAssignmentResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_application_role_assignment"
}

func (r *roleAssignmentResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clients.Exchange(req.ProviderData, &resp.Diagnostics)
}

func (r *roleAssignmentResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Gives an application one role on the mailboxes of a management scope (RBAC for Applications). The application works without a signed-in user.\n\n" +
			"~> **Note** Permissions add up. If the same permission, for example `Mail.Read`, is also granted to the application in Microsoft Entra ID, it applies to every mailbox and the scope has no effect.\n\n" +
			"A change of permissions reaches a running application within 30 minutes to 2 hours.",
		Attributes: map[string]schema.Attribute{
			"id":   computedID("The ID of the role assignment."),
			"name": schema.StringAttribute{Required: true, PlanModifiers: replace(), Validators: objectName(), MarkdownDescription: "The name of the role assignment, unique in the organisation, up to 64 characters." + forceNew},
			"role_name": schema.StringAttribute{Required: true, PlanModifiers: replace(), Validators: []validator.String{stringvalidator.RegexMatches(regexp.MustCompile(`^Application \S.*$`), "must be an application role, for example \"Application Mail.Read\"")},
				MarkdownDescription: "The application role, for example `Application Mail.Read`. See [Supported Application Roles](https://learn.microsoft.com/exchange/permissions-exo/application-rbac#supported-application-roles)." + forceNew},
			"service_principal_object_id": schema.StringAttribute{Required: true, PlanModifiers: replace(), Validators: []validator.String{tf.UUID()},
				MarkdownDescription: "The object ID of the service principal. Exchange Online must know it, see `office365_service_principal`." + forceNew},
			"management_scope_id": schema.StringAttribute{Required: true, Validators: []validator.String{tf.UUID()},
				MarkdownDescription: "The ID of the management scope with the mailboxes. An assignment without a scope would cover every mailbox of the organisation, so it is not supported."},
		},
		Blocks: timeoutsBlock(ctx),
	}
}

// scope returns the scope. A missing one gets a few more attempts, it may be new.
func (r *roleAssignmentResource) scope(ctx context.Context, id string) (*exchange.ManagementScope, error) {
	s, err := r.client.GetManagementScope(ctx, id)
	if err == nil && s == nil {
		err = fmt.Errorf("management scope %s does not exist in Exchange Online", id)
	}
	return s, err
}

func (r *roleAssignmentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m roleAssignmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := limit(ctx, m.Timeouts.Create, 10*time.Minute, &resp.Diagnostics)
	defer cancel()

	name, app := m.Name.ValueString(), m.PrincipalObjectID.ValueString()
	s, err := r.scope(ctx, m.ManagementScopeID.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("management_scope_id"), "Retrieving management scope", err.Error())
		return
	}
	p, err := r.client.GetServicePrincipal(ctx, app)
	if err == nil && p == nil {
		err = fmt.Errorf("service principal %s is not known to Exchange Online, create it with office365_service_principal", app)
	}
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("service_principal_object_id"), "Retrieving service principal", err.Error())
		return
	}
	existing, err := r.client.GetRoleAssignment(ctx, name)
	if err != nil {
		resp.Diagnostics.AddError("Checking for an existing role assignment "+name, err.Error())
		return
	}
	if existing == nil { // the same permission under another name
		same, err := r.client.RoleAssignmentsOf(ctx, app)
		if err != nil {
			resp.Diagnostics.AddError("Checking for an existing role assignment "+name, err.Error())
			return
		}
		for i, a := range same {
			if a.Role == m.RoleName.ValueString() && a.Scoped() && a.CustomResourceScope == s.Name {
				existing = &same[i]
			}
		}
	}
	if existing != nil {
		resp.Diagnostics.AddError(tf.ImportAsExists("office365_application_role_assignment", existing.Name))
		return
	}
	made, err := r.client.CreateRoleAssignment(ctx, name, m.RoleName.ValueString(), app, s)
	if err != nil {
		resp.Diagnostics.AddError("Creating role assignment "+name, err.Error())
	}
	if made != nil {
		m.ID = types.StringValue(made.ExchangeObjectId)
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	}
}

func (r *roleAssignmentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m roleAssignmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := limit(ctx, m.Timeouts.Read, 5*time.Minute, &resp.Diagnostics)
	defer cancel()

	a, err := r.client.GetRoleAssignment(ctx, m.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Retrieving role assignment "+m.ID.ValueString(), err.Error())
		return
	}
	if a == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	// An assignment that lost its scope covers every mailbox: null shows up in the plan.
	scopeID := types.StringNull()
	if a.Scoped() {
		s, err := r.scope(ctx, a.CustomResourceScope)
		if err != nil {
			resp.Diagnostics.AddError("Retrieving the scope of role assignment "+a.Name, err.Error())
			return
		}
		scopeID = types.StringValue(s.ExchangeObjectId)
	}
	if !strings.EqualFold(m.PrincipalObjectID.ValueString(), a.RoleAssigneeName) {
		m.PrincipalObjectID = types.StringValue(a.RoleAssigneeName)
	}
	m.Name, m.RoleName, m.ManagementScopeID = types.StringValue(a.Name), types.StringValue(a.Role), scopeID
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *roleAssignmentResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m, old roleAssignmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &old)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := limit(ctx, m.Timeouts.Update, 10*time.Minute, &resp.Diagnostics)
	defer cancel()

	if !m.ManagementScopeID.Equal(old.ManagementScopeID) {
		s, err := r.scope(ctx, m.ManagementScopeID.ValueString())
		if err == nil {
			_, err = r.client.SetRoleAssignmentScope(ctx, m.ID.ValueString(), s)
		}
		if err != nil {
			resp.Diagnostics.AddError("Updating role assignment "+m.Name.ValueString(), err.Error())
			return
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *roleAssignmentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m roleAssignmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := limit(ctx, m.Timeouts.Delete, 10*time.Minute, &resp.Diagnostics)
	defer cancel()

	if err := r.client.DeleteRoleAssignment(ctx, m.ID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Deleting role assignment "+m.Name.ValueString(), err.Error())
	}
}

// ImportState accepts the ID or the name of the role assignment.
func (r *roleAssignmentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	a, err := r.client.GetRoleAssignment(ctx, req.ID)
	switch {
	case err != nil:
		resp.Diagnostics.AddError("Retrieving role assignment "+req.ID, err.Error())
	case a == nil:
		resp.Diagnostics.AddError("Role assignment was not found", fmt.Sprintf("No role assignment with the ID or name %q exists in Exchange Online.", req.ID))
	case a.RoleAssigneeType != "ServicePrincipal":
		resp.Diagnostics.AddError("Unsupported role assignment", fmt.Sprintf("%q gives a role to a %s, not to an application.", a.Name, a.RoleAssigneeType))
	default:
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), a.ExchangeObjectId)...)
	}
}
