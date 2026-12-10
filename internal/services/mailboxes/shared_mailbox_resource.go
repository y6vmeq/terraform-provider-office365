package mailboxes

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/y6vmeq/terraform-provider-office365/internal/exchange"
	"github.com/y6vmeq/terraform-provider-office365/internal/tf"
)

var (
	_ resource.ResourceWithConfigure      = &sharedMailboxResource{}
	_ resource.ResourceWithImportState    = &sharedMailboxResource{}
	_ resource.ResourceWithModifyPlan     = &sharedMailboxResource{}
	_ resource.ResourceWithValidateConfig = &sharedMailboxResource{}
)

type sharedMailboxResource struct{ client *exchange.Client }

type sharedMailboxModel struct {
	ID                                types.String   `tfsdk:"id"`
	ObjectID                          types.String   `tfsdk:"object_id"`
	ExchangeGUID                      types.String   `tfsdk:"exchange_guid"`
	Name                              types.String   `tfsdk:"name"`
	DisplayName                       types.String   `tfsdk:"display_name"`
	MailNickname                      types.String   `tfsdk:"mail_nickname"`
	PrimarySmtpAddress                types.String   `tfsdk:"primary_smtp_address"`
	EmailAliases                      types.Set      `tfsdk:"email_aliases"`
	HiddenFromAddressListsEnabled     types.Bool     `tfsdk:"hidden_from_address_lists_enabled"`
	MessageCopyForSentAsEnabled       types.Bool     `tfsdk:"message_copy_for_sent_as_enabled"`
	MessageCopyForSendOnBehalfEnabled types.Bool     `tfsdk:"message_copy_for_send_on_behalf_enabled"`
	PreventDeletionIfContainsItems    types.Bool     `tfsdk:"prevent_deletion_if_contains_items"`
	RecoverSoftDeleted                types.Bool     `tfsdk:"recover_soft_deleted"`
	Timeouts                          timeouts.Value `tfsdk:"timeouts"`
}

func (r *sharedMailboxResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_shared_mailbox"
}

func (r *sharedMailboxResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = client(req.ProviderData, &resp.Diagnostics)
}

func (r *sharedMailboxResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	computed := func(d string) schema.StringAttribute {
		return schema.StringAttribute{Computed: true, MarkdownDescription: d, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}}
	}
	flag := func(value bool, d string) schema.BoolAttribute {
		return schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(value), MarkdownDescription: fmt.Sprintf("%s Defaults to `%t`.", d, value)}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a shared mailbox within Exchange Online. All arguments can be changed without recreating the mailbox.",
		Attributes: map[string]schema.Attribute{
			"id":            computed("The ID of the shared mailbox. It is the same as `object_id`."),
			"object_id":     computed("The object ID of the shared mailbox in Microsoft Entra ID."),
			"exchange_guid": computed("The Exchange GUID of the mailbox. It identifies the mailbox after it has been deleted too."),
			"name": schema.StringAttribute{Optional: true, Computed: true, Validators: []validator.String{stringvalidator.LengthBetween(1, 64)},
				MarkdownDescription: "The unique name of the mailbox object in Exchange Online. Defaults to `mail_nickname` when the mailbox is created."},
			"display_name": schema.StringAttribute{Required: true, Validators: []validator.String{stringvalidator.LengthBetween(1, 256)},
				MarkdownDescription: "The display name for the shared mailbox."},
			"mail_nickname": schema.StringAttribute{Required: true, Validators: []validator.String{stringvalidator.LengthBetween(1, 64)},
				MarkdownDescription: "The mail alias for the shared mailbox, unique in the organisation."},
			"primary_smtp_address": schema.StringAttribute{Required: true, Validators: []validator.String{tf.Email()},
				MarkdownDescription: "The primary SMTP address of the shared mailbox. When it changes, the previous address is removed unless it is listed in `email_aliases`."},
			"email_aliases": schema.SetAttribute{Optional: true, Computed: true, ElementType: types.StringType,
				Default:             setdefault.StaticValue(types.SetValueMust(types.StringType, nil)),
				Validators:          []validator.Set{setvalidator.ValueStringsAre(tf.Email())},
				MarkdownDescription: "A set of additional SMTP addresses for the shared mailbox. Addresses that are not listed are removed, except `*.onmicrosoft.com`, which Exchange Online manages on its own."},
			"hidden_from_address_lists_enabled":       flag(false, "Whether the shared mailbox is hidden from address lists."),
			"message_copy_for_sent_as_enabled":        flag(false, "Whether messages sent as the shared mailbox are also copied to its Sent Items folder."),
			"message_copy_for_send_on_behalf_enabled": flag(false, "Whether messages sent on behalf of the shared mailbox are also copied to its Sent Items folder."),
			"prevent_deletion_if_contains_items":      flag(true, "Whether to refuse to delete the shared mailbox while it contains items."),
			"recover_soft_deleted":                    flag(false, "Whether to recover a soft-deleted shared mailbox with the same name or address, with its content, instead of failing to create a new one."),
		},
		Blocks: map[string]schema.Block{
			"timeouts": timeouts.Block(ctx, timeouts.Opts{Create: true, Read: true, Update: true, Delete: true,
				CreateDescription: "(Defaults to 15 minutes) Used when creating the resource.",
				ReadDescription:   "(Defaults to 5 minutes) Used when retrieving the resource.",
				UpdateDescription: "(Defaults to 10 minutes) Used when updating the resource.",
				DeleteDescription: "(Defaults to 10 minutes) Used when deleting the resource."}),
		},
	}
}

func (r *sharedMailboxResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m sharedMailboxModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	seen := map[string]bool{}
	for _, a := range known(m.EmailAliases) {
		k := strings.ToLower(a)
		switch {
		case exchange.IsServiceAddress(a):
			resp.Diagnostics.AddAttributeError(path.Root("email_aliases"), "Invalid email alias", fmt.Sprintf("%q: `*.onmicrosoft.com` addresses are managed by Exchange Online and must not be listed.", a))
		case strings.EqualFold(a, m.PrimarySmtpAddress.ValueString()):
			resp.Diagnostics.AddAttributeError(path.Root("email_aliases"), "Invalid email alias", fmt.Sprintf("%q is already the `primary_smtp_address`.", a))
		case seen[k]:
			resp.Diagnostics.AddAttributeError(path.Root("email_aliases"), "Invalid email alias", fmt.Sprintf("%q is listed more than once. Addresses are not case-sensitive.", a))
		}
		seen[k] = true
	}
}

// ModifyPlan fills the default name and hides differences in letter case.
func (r *sharedMailboxResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan, config sharedMailboxModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if req.State.Raw.IsNull() {
		if config.Name.IsNull() {
			plan.Name = plan.MailNickname
		}
	} else {
		var state sharedMailboxModel
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		if resp.Diagnostics.HasError() {
			return
		}
		if config.Name.IsNull() {
			plan.Name = state.Name
		}
		if !plan.PrimarySmtpAddress.IsUnknown() && strings.EqualFold(plan.PrimarySmtpAddress.ValueString(), state.PrimarySmtpAddress.ValueString()) {
			plan.PrimarySmtpAddress = state.PrimarySmtpAddress
		}
		if add, remove := exchange.Diff(known(plan.EmailAliases), known(state.EmailAliases)); fullyKnown(plan.EmailAliases) && len(add)+len(remove) == 0 && !state.EmailAliases.IsNull() {
			plan.EmailAliases = state.EmailAliases
		}
	}
	resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
}

func known(s types.Set) []string {
	out := []string{}
	for _, e := range s.Elements() {
		if v, ok := e.(types.String); ok && !v.IsNull() && !v.IsUnknown() {
			out = append(out, v.ValueString())
		}
	}
	return out
}

func fullyKnown(s types.Set) bool {
	if s.IsUnknown() {
		return false
	}
	for _, e := range s.Elements() {
		if e.IsUnknown() {
			return false
		}
	}
	return true
}

func (m *sharedMailboxModel) settings() *exchange.Settings {
	return &exchange.Settings{
		Name:                       m.Name.ValueString(),
		Alias:                      m.MailNickname.ValueString(),
		DisplayName:                m.DisplayName.ValueString(),
		PrimarySmtpAddress:         m.PrimarySmtpAddress.ValueString(),
		Aliases:                    known(m.EmailAliases),
		HiddenFromAddressLists:     m.HiddenFromAddressListsEnabled.ValueBool(),
		MessageCopyForSentAs:       m.MessageCopyForSentAsEnabled.ValueBool(),
		MessageCopyForSendOnBehalf: m.MessageCopyForSendOnBehalfEnabled.ValueBool(),
	}
}

// flatten copies the mailbox to the model. Addresses keep the letter case of the configuration.
func (m *sharedMailboxModel) flatten(ctx context.Context, b *exchange.Mailbox) (diags diag.Diagnostics) {
	m.ID = types.StringValue(b.ExternalDirectoryObjectId)
	m.ObjectID = m.ID
	m.ExchangeGUID = types.StringValue(b.ExchangeGuid)
	m.Name = types.StringValue(b.Name)
	m.MailNickname = types.StringValue(b.Alias)
	m.DisplayName = types.StringValue(b.DisplayName)
	if !strings.EqualFold(m.PrimarySmtpAddress.ValueString(), b.PrimarySmtpAddress) {
		m.PrimarySmtpAddress = types.StringValue(b.PrimarySmtpAddress)
	}
	aliases := exchange.Aliases(b.EmailAddresses)
	if add, remove := exchange.Diff(aliases, known(m.EmailAliases)); len(add)+len(remove) > 0 || m.EmailAliases.IsNull() || m.EmailAliases.IsUnknown() {
		spelling := map[string]string{}
		for _, a := range known(m.EmailAliases) {
			spelling[strings.ToLower(a)] = a
		}
		for i, a := range aliases {
			if s, ok := spelling[strings.ToLower(a)]; ok {
				aliases[i] = s
			}
		}
		m.EmailAliases, diags = types.SetValueFrom(ctx, types.StringType, aliases)
	}
	m.HiddenFromAddressListsEnabled = types.BoolValue(bool(b.HiddenFromAddressListsEnabled))
	m.MessageCopyForSentAsEnabled = types.BoolValue(bool(b.MessageCopyForSentAsEnabled))
	m.MessageCopyForSendOnBehalfEnabled = types.BoolValue(bool(b.MessageCopyForSendOnBehalfEnabled))
	// These two exist only in Terraform. After an import they get their defaults.
	if m.PreventDeletionIfContainsItems.IsNull() {
		m.PreventDeletionIfContainsItems = types.BoolValue(true)
	}
	if m.RecoverSoftDeleted.IsNull() {
		m.RecoverSoftDeleted = types.BoolValue(false)
	}
	return diags
}

func (r *sharedMailboxResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m sharedMailboxModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	timeout, d := m.Timeouts.Create(ctx, 15*time.Minute)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	b := r.createOrRecover(ctx, &m, &resp.Diagnostics)
	if b == nil {
		return
	}
	m.ID, m.ObjectID, m.ExchangeGUID = types.StringValue(b.ExternalDirectoryObjectId), types.StringValue(b.ExternalDirectoryObjectId), types.StringValue(b.ExchangeGuid)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)

	defer r.client.Lock(b.ExternalDirectoryObjectId)()
	if _, err := r.client.Apply(ctx, b.ExternalDirectoryObjectId, m.settings()); err != nil {
		// An error would taint the resource, and the next apply would delete the mailbox.
		resp.Diagnostics.AddWarning("Shared mailbox was created, but its settings are not fully applied",
			err.Error()+"\n\nThe mailbox is kept in the state. The next plan shows the remaining differences and apply repairs them.")
	}
}

func (r *sharedMailboxResource) createOrRecover(ctx context.Context, m *sharedMailboxModel, diags *diag.Diagnostics) *exchange.Mailbox {
	defer r.client.LockCreate()()
	s := m.settings()
	active, deleted, err := r.client.Conflicts(ctx, s)
	if err != nil {
		diags.AddError("Checking for presence of an existing mailbox", err.Error())
		return nil
	}
	if active != nil {
		summary, detail := tf.ImportAsExists("office365_shared_mailbox", active.ExternalDirectoryObjectId)
		if active.RecipientTypeDetails != exchange.SharedMailbox {
			summary, detail = "Name or address is already in use", "It belongs to another recipient."
		}
		diags.AddError(summary, fmt.Sprintf("%s\n\nThe name or an address is used by %s (%s, %s).", detail, active.DisplayName, active.PrimarySmtpAddress, active.RecipientTypeDetails))
		return nil
	}
	if len(deleted) == 0 {
		b, err := r.client.CreateSharedMailbox(ctx, s)
		if err != nil {
			diags.AddError("Creating shared mailbox "+s.PrimarySmtpAddress, err.Error())
			return nil
		}
		return b
	}

	var list []string
	for _, x := range deleted {
		list = append(list, fmt.Sprintf("%s (exchange_guid %s, deleted %s)", x.PrimarySmtpAddress, x.ExchangeGuid, x.WhenSoftDeleted))
	}
	found := "Found: " + strings.Join(list, "; ") + ".\n\n"
	switch {
	case !m.RecoverSoftDeleted.ValueBool():
		diags.AddError("A soft-deleted mailbox with the same name or address exists", found+
			"Creating a new mailbox now would leave a duplicate object in Exchange Online, so nothing was created. Set `recover_soft_deleted = true` to bring the mailbox back with its content, or delete it permanently first.")
		return nil
	case len(deleted) > 1:
		diags.AddError("Several soft-deleted mailboxes match", found+"The provider cannot choose which one to recover. Delete the unneeded ones permanently first.")
		return nil
	case deleted[0].RecipientTypeDetails != exchange.SharedMailbox:
		diags.AddError("The soft-deleted mailbox is not a shared mailbox", found+"Its type is "+deleted[0].RecipientTypeDetails+".")
		return nil
	}
	b, err := r.client.RestoreMailbox(ctx, deleted[0].ExchangeGuid)
	if err != nil {
		diags.AddError("Recovering soft-deleted mailbox "+deleted[0].PrimarySmtpAddress, err.Error())
		return nil
	}
	diags.AddWarning("Soft-deleted mailbox was recovered", found+"Its content is back. Permissions it had before the deletion may be back too, including those not described in Terraform.")
	return b
}

func (r *sharedMailboxResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m sharedMailboxModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	timeout, d := m.Timeouts.Read(ctx, 5*time.Minute)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	b, err := r.client.GetMailbox(ctx, m.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Retrieving shared mailbox "+m.ID.ValueString(), err.Error())
		return
	}
	if b == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	if b.RecipientTypeDetails != exchange.SharedMailbox {
		resp.Diagnostics.AddWarning("Mailbox is no longer shared", fmt.Sprintf("%s was converted to %s outside of Terraform.", b.PrimarySmtpAddress, b.RecipientTypeDetails))
	}
	resp.Diagnostics.Append(m.flatten(ctx, b)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *sharedMailboxResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m sharedMailboxModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	timeout, d := m.Timeouts.Update(ctx, 10*time.Minute)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	id := m.ID.ValueString()
	defer r.client.Lock(id)()
	if _, err := r.client.Apply(ctx, id, m.settings()); err != nil {
		resp.Diagnostics.AddError("Updating shared mailbox "+id, err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *sharedMailboxResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m sharedMailboxModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	timeout, d := m.Timeouts.Delete(ctx, 10*time.Minute)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	id := m.ID.ValueString()
	defer r.client.Lock(id)()
	if m.PreventDeletionIfContainsItems.ValueBool() {
		b, err := r.client.GetMailbox(ctx, id)
		if err != nil {
			resp.Diagnostics.AddError("Retrieving shared mailbox "+id, err.Error())
			return
		}
		if b == nil {
			return
		}
		n, err := r.client.ItemCount(ctx, b)
		if err != nil {
			resp.Diagnostics.AddError("Checking the content of shared mailbox "+b.PrimarySmtpAddress, err.Error()+
				"\n\nThe mailbox was not deleted. Set `prevent_deletion_if_contains_items = false` and apply it to skip this check.")
			return
		}
		if n > 0 {
			resp.Diagnostics.AddError("Deleting shared mailbox "+b.PrimarySmtpAddress, fmt.Sprintf(
				"The mailbox still contains %d items.\n\nTerraform is configured to check for items when deleting a shared mailbox and raise an error if there are any. "+
					"To delete it anyway, set `prevent_deletion_if_contains_items = false` and apply it first.", n))
			return
		}
	}
	if err := r.client.DeleteMailbox(ctx, id, m.ExchangeGUID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Deleting shared mailbox "+id, err.Error())
	}
}

// ImportState accepts the object ID or the address of the mailbox.
func (r *sharedMailboxResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	b := importMailbox(ctx, r.client, req.ID, &resp.Diagnostics)
	if b == nil {
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), b.ExternalDirectoryObjectId)...)
}

func importMailbox(ctx context.Context, c *exchange.Client, identity string, diags *diag.Diagnostics) *exchange.Mailbox {
	b, err := c.GetMailbox(ctx, identity)
	switch {
	case err != nil:
		diags.AddError("Retrieving shared mailbox "+identity, err.Error())
	case b == nil:
		diags.AddError("Shared mailbox was not found", fmt.Sprintf("No mailbox with the ID or address %q exists in Exchange Online.", identity))
	case b.RecipientTypeDetails != exchange.SharedMailbox:
		diags.AddError("Mailbox is not a shared mailbox", fmt.Sprintf("%s is a %s.", b.PrimarySmtpAddress, b.RecipientTypeDetails))
	default:
		return b
	}
	return nil
}
