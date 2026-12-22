package applications

import (
	"context"
	"fmt"
	"regexp"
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

var (
	_ resource.ResourceWithImportState = &managementScopeResource{}
	_ resource.ResourceWithModifyPlan  = &managementScopeResource{}
)

type managementScopeResource struct{ client *exchange.Client }

type managementScopeModel struct {
	ID              types.String   `tfsdk:"id"`
	Name            types.String   `tfsdk:"name"`
	RecipientFilter types.String   `tfsdk:"recipient_filter"`
	EffectiveFilter types.String   `tfsdk:"effective_recipient_filter"`
	Timeouts        timeouts.Value `tfsdk:"timeouts"`
}

// fill copies the answer. Exchange rewrites a filter (brackets, spaces), so the configured
// text stays in the state as long as the rewritten one is the same as after the last write.
func (m *managementScopeModel) fill(s *exchange.ManagementScope, written bool) {
	if !written && m.EffectiveFilter.ValueString() != s.RecipientFilter {
		m.RecipientFilter = types.StringValue(s.RecipientFilter)
	}
	m.ID, m.Name, m.EffectiveFilter = types.StringValue(s.ExchangeObjectId), types.StringValue(s.Name), types.StringValue(s.RecipientFilter)
}

func objectName() []validator.String {
	return []validator.String{stringvalidator.LengthBetween(1, 64),
		stringvalidator.RegexMatches(regexp.MustCompile(`^\S(.*\S)?$`), "must not begin or end with a space")}
}

func (r *managementScopeResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_management_scope"
}

func (r *managementScopeResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clients.Exchange(req.ProviderData, &resp.Diagnostics)
}

func (r *managementScopeResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a management scope within Exchange Online: a set of mailboxes that `office365_application_role_assignment` limits an application to. All arguments can be changed without recreating the scope.",
		Attributes: map[string]schema.Attribute{
			"id":   computedID("The ID of the management scope."),
			"name": schema.StringAttribute{Required: true, Validators: objectName(), MarkdownDescription: "The name of the scope, unique in the organisation, up to 64 characters."},
			"recipient_filter": schema.StringAttribute{Required: true, Validators: []validator.String{stringvalidator.RegexMatches(regexp.MustCompile(`\S`), "must not be empty")},
				MarkdownDescription: "The filter that selects the mailboxes, for example `Alias -eq 'support'`. See [Filterable properties](https://learn.microsoft.com/powershell/exchange/recipientfilter-properties). A mailbox that begins to match the filter later is in the scope too."},
			"effective_recipient_filter": schema.StringAttribute{Computed: true, MarkdownDescription: "The filter as Exchange Online stores it. It may have other brackets and spaces than `recipient_filter`."},
		},
		Blocks: timeoutsBlock(ctx),
	}
}

// ModifyPlan keeps effective_recipient_filter known unless the filter changes.
func (r *managementScopeResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}
	var plan, state managementScopeModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if !resp.Diagnostics.HasError() && plan.RecipientFilter.Equal(state.RecipientFilter) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("effective_recipient_filter"), state.EffectiveFilter)...)
	}
}

func (r *managementScopeResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m managementScopeModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := limit(ctx, m.Timeouts.Create, 10*time.Minute, &resp.Diagnostics)
	defer cancel()

	name := m.Name.ValueString()
	found, err := r.client.GetManagementScope(ctx, name)
	if err != nil {
		resp.Diagnostics.AddError("Checking for an existing management scope "+name, err.Error())
		return
	}
	if found != nil {
		resp.Diagnostics.AddError(tf.ImportAsExists("office365_management_scope", name))
		return
	}
	made, err := r.client.CreateManagementScope(ctx, name, m.RecipientFilter.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Creating management scope "+name, err.Error())
	}
	if made != nil {
		m.fill(made, true)
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	}
}

func (r *managementScopeResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m managementScopeModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := limit(ctx, m.Timeouts.Read, 5*time.Minute, &resp.Diagnostics)
	defer cancel()

	s, err := r.client.GetManagementScope(ctx, m.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Retrieving management scope "+m.ID.ValueString(), err.Error())
		return
	}
	if s == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	m.fill(s, false)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *managementScopeResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m, old managementScopeModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &old)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := limit(ctx, m.Timeouts.Update, 10*time.Minute, &resp.Diagnostics)
	defer cancel()

	filter := ""
	if !m.RecipientFilter.Equal(old.RecipientFilter) {
		filter = m.RecipientFilter.ValueString()
	}
	s, err := r.client.UpdateManagementScope(ctx, m.ID.ValueString(), m.Name.ValueString(), filter)
	if err != nil {
		resp.Diagnostics.AddError("Updating management scope "+m.ID.ValueString(), err.Error())
		return
	}
	m.fill(s, true)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *managementScopeResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m managementScopeModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := limit(ctx, m.Timeouts.Delete, 10*time.Minute, &resp.Diagnostics)
	defer cancel()

	if err := r.client.DeleteManagementScope(ctx, m.ID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Deleting management scope "+m.Name.ValueString(), err.Error())
	}
}

// ImportState accepts the ID or the name of the scope.
func (r *managementScopeResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	s, err := r.client.GetManagementScope(ctx, req.ID)
	switch {
	case err != nil:
		resp.Diagnostics.AddError("Retrieving management scope "+req.ID, err.Error())
	case s == nil:
		resp.Diagnostics.AddError("Management scope was not found", fmt.Sprintf("No management scope with the ID or name %q exists in Exchange Online.", req.ID))
	case s.ScopeRestrictionType != "RecipientScope" || bool(s.Exclusive):
		resp.Diagnostics.AddError("Unsupported management scope", fmt.Sprintf("%q is not a regular recipient scope (type %s, exclusive %t).", s.Name, s.ScopeRestrictionType, bool(s.Exclusive)))
	default:
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), s.ExchangeObjectId)...)
	}
}
