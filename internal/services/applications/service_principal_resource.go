package applications

import (
	"context"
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

var _ resource.ResourceWithImportState = &servicePrincipalResource{}

type servicePrincipalResource struct{ client *exchange.Client }

type servicePrincipalModel struct {
	ID          types.String   `tfsdk:"id"`
	ObjectID    types.String   `tfsdk:"object_id"`
	ClientID    types.String   `tfsdk:"client_id"`
	DisplayName types.String   `tfsdk:"display_name"`
	Timeouts    timeouts.Value `tfsdk:"timeouts"`
}

// fill copies the answer. Exchange may change the letter case of IDs, the state keeps the
// one from the configuration.
func (m *servicePrincipalModel) fill(p *exchange.ServicePrincipal) {
	if !strings.EqualFold(m.ObjectID.ValueString(), p.ObjectId) {
		m.ObjectID = types.StringValue(p.ObjectId)
	}
	if !strings.EqualFold(m.ClientID.ValueString(), p.AppId) {
		m.ClientID = types.StringValue(p.AppId)
	}
	m.ID, m.DisplayName = m.ObjectID, types.StringValue(p.DisplayName)
}

func (r *servicePrincipalResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_service_principal"
}

func (r *servicePrincipalResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clients.Exchange(req.ProviderData, &resp.Diagnostics)
}

func (r *servicePrincipalResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Makes an existing service principal of Microsoft Entra ID known to Exchange Online, so that it can receive a role with `office365_application_role_assignment`.\n\n" +
			"This resource does not create an application or a service principal. Create them with the AzureAD provider (`azuread_application`, `azuread_service_principal`) and pass their IDs here.",
		Attributes: map[string]schema.Attribute{
			"id": computedID("The ID of the service principal. It is the same as `object_id`."),
			"object_id": schema.StringAttribute{Required: true, PlanModifiers: replace(), Validators: []validator.String{tf.UUID()},
				MarkdownDescription: "The object ID of the service principal in Microsoft Entra ID. It is not the object ID of the application registration." + forceNew},
			"client_id": schema.StringAttribute{Required: true, PlanModifiers: replace(), Validators: []validator.String{tf.UUID()},
				MarkdownDescription: "The client ID (application ID) of the application." + forceNew},
			"display_name": schema.StringAttribute{Required: true, Validators: []validator.String{stringvalidator.LengthBetween(1, 256)},
				MarkdownDescription: "The display name in Exchange Online. It may differ from the name in Microsoft Entra ID."},
		},
		Blocks: timeoutsBlock(ctx),
	}
}

func (r *servicePrincipalResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m servicePrincipalModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := limit(ctx, m.Timeouts.Create, 10*time.Minute, &resp.Diagnostics)
	defer cancel()

	id := m.ObjectID.ValueString()
	found, err := r.client.GetServicePrincipal(ctx, id)
	if err != nil {
		resp.Diagnostics.AddError("Checking for an existing service principal "+id, err.Error())
		return
	}
	if found != nil {
		resp.Diagnostics.AddError(tf.ImportAsExists("office365_service_principal", id))
		return
	}
	made, err := r.client.CreateServicePrincipal(ctx, exchange.ServicePrincipal{ObjectId: id, AppId: m.ClientID.ValueString(), DisplayName: m.DisplayName.ValueString()})
	if err != nil {
		resp.Diagnostics.AddError("Creating service principal "+id, err.Error())
	}
	if made != nil {
		m.fill(made)
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	}
}

func (r *servicePrincipalResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m servicePrincipalModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := limit(ctx, m.Timeouts.Read, 5*time.Minute, &resp.Diagnostics)
	defer cancel()

	p, err := r.client.GetServicePrincipal(ctx, m.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Retrieving service principal "+m.ID.ValueString(), err.Error())
		return
	}
	if p == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	m.fill(p)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *servicePrincipalResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m, old servicePrincipalModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &old)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := limit(ctx, m.Timeouts.Update, 10*time.Minute, &resp.Diagnostics)
	defer cancel()

	if !m.DisplayName.Equal(old.DisplayName) {
		p, err := r.client.RenameServicePrincipal(ctx, m.ID.ValueString(), m.DisplayName.ValueString())
		if err != nil {
			resp.Diagnostics.AddError("Updating service principal "+m.ID.ValueString(), err.Error())
			return
		}
		m.fill(p)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *servicePrincipalResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m servicePrincipalModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := limit(ctx, m.Timeouts.Delete, 10*time.Minute, &resp.Diagnostics)
	defer cancel()

	if err := r.client.DeleteServicePrincipal(ctx, m.ID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Deleting service principal "+m.ID.ValueString(), err.Error())
	}
}

// ImportState accepts the object ID.
func (r *servicePrincipalResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !tf.IsUUID(req.ID) {
		resp.Diagnostics.AddError("Unexpected import ID", "Expected the object ID of the service principal in Microsoft Entra ID, got \""+req.ID+"\".")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), strings.ToLower(req.ID))...)
}
