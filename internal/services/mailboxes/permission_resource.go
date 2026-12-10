package mailboxes

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/y6vmeq/terraform-provider-office365/internal/exchange"
	"github.com/y6vmeq/terraform-provider-office365/internal/tf"
)

var (
	_ resource.ResourceWithConfigure   = &permissionResource{}
	_ resource.ResourceWithImportState = &permissionResource{}
	_ resource.ResourceWithModifyPlan  = &permissionResource{}
)

type permissionKind struct {
	typeName, segment, description string
	permission                     exchange.Permission
}

var (
	fullAccess = permissionKind{"_mailbox_permission", "fullAccess",
		"Manages the permission of a single principal to open a shared mailbox and work with its content. It does not include the permission to send messages from the mailbox.", exchange.FullAccess}
	sendAs = permissionKind{"_mailbox_send_as_permission", "sendAs",
		"Manages the permission of a single principal to send messages as a shared mailbox.", exchange.SendAs}
	sendOnBehalf = permissionKind{"_mailbox_send_on_behalf_permission", "sendOnBehalf",
		"Manages the permission of a single principal to send messages on behalf of a shared mailbox.", exchange.SendOnBehalf}
)

// permissionResource is one pair "mailbox, principal". The three resources differ only in
// the kind of permission. Permissions that are not described in Terraform are not touched.
type permissionResource struct {
	client *exchange.Client
	kind   permissionKind
}

type permissionModel struct {
	ID                types.String
	MailboxID         types.String
	PrincipalObjectID types.String
	Timeouts          timeouts.Value

	// Only for office365_mailbox_permission.
	AccessRight        types.String
	AutomappingEnabled types.Bool
}

func (r *permissionResource) fields(m *permissionModel) map[string]any {
	f := map[string]any{"id": &m.ID, "mailbox_id": &m.MailboxID, "principal_object_id": &m.PrincipalObjectID, "timeouts": &m.Timeouts}
	if r.kind == fullAccess {
		f["access_right"], f["automapping_enabled"] = &m.AccessRight, &m.AutomappingEnabled
	}
	return f
}

func (r *permissionResource) load(ctx context.Context, src interface {
	GetAttribute(context.Context, path.Path, any) diag.Diagnostics
}) (m permissionModel, diags diag.Diagnostics) {
	for name, target := range r.fields(&m) {
		diags.Append(src.GetAttribute(ctx, path.Root(name), target)...)
	}
	return m, diags
}

func (r *permissionResource) store(ctx context.Context, dst interface {
	SetAttribute(context.Context, path.Path, any) diag.Diagnostics
}, m permissionModel) (diags diag.Diagnostics) {
	m.ID = types.StringValue(strings.Join([]string{m.MailboxID.ValueString(), r.kind.segment, m.PrincipalObjectID.ValueString()}, "/"))
	values := map[string]any{"id": m.ID, "mailbox_id": m.MailboxID, "principal_object_id": m.PrincipalObjectID, "timeouts": m.Timeouts}
	if r.kind == fullAccess {
		values["access_right"], values["automapping_enabled"] = m.AccessRight, m.AutomappingEnabled
	}
	for name, value := range values {
		diags.Append(dst.SetAttribute(ctx, path.Root(name), value)...)
	}
	return diags
}

func (r *permissionResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + r.kind.typeName
}

func (r *permissionResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = client(req.ProviderData, &resp.Diagnostics)
}

func (r *permissionResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	const forceNew = " Changing this forces a new resource to be created."
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: r.kind.description,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
				MarkdownDescription: "The ID of the permission, in the form `{mailboxId}/" + r.kind.segment + "/{principalObjectId}`."},
			"mailbox_id": schema.StringAttribute{Required: true, PlanModifiers: replace, Validators: []validator.String{tf.UUID()},
				MarkdownDescription: "The ID of the shared mailbox." + forceNew},
			"principal_object_id": schema.StringAttribute{Required: true, PlanModifiers: replace, Validators: []validator.String{tf.UUID()},
				MarkdownDescription: "The object ID of the principal. Supported object types are users with a mailbox and mail-enabled security groups." + forceNew},
		},
		Blocks: map[string]schema.Block{
			"timeouts": timeouts.Block(ctx, timeouts.Opts{Create: true, Read: true, Update: r.kind == fullAccess, Delete: true,
				CreateDescription: "(Defaults to 10 minutes) Used when creating the resource.",
				ReadDescription:   "(Defaults to 5 minutes) Used when retrieving the resource.",
				UpdateDescription: "(Defaults to 5 minutes) Used when updating the resource.",
				DeleteDescription: "(Defaults to 10 minutes) Used when deleting the resource."}),
		},
	}
	if r.kind == fullAccess {
		resp.Schema.Attributes["access_right"] = schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: replace,
			Default: stringdefault.StaticString("FullAccess"), Validators: []validator.String{stringvalidator.OneOf("FullAccess")},
			MarkdownDescription: "The access right to grant. The only possible value is `FullAccess`. Defaults to `FullAccess`." + forceNew}
		resp.Schema.Attributes["automapping_enabled"] = schema.BoolAttribute{Optional: true, Computed: true,
			MarkdownDescription: "Whether Outlook opens the mailbox for the principal automatically. Defaults to `true`. Exchange Online does not report this setting, so changes made outside of Terraform are not detected and the value is unknown after an import." + forceNew}
	}
}

// ModifyPlan resolves automapping_enabled. Exchange accepts it only together with a new
// permission and never returns it.
func (r *permissionResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if r.kind != fullAccess || req.Plan.Raw.IsNull() {
		return
	}
	at := path.Root("automapping_enabled")
	var config, state types.Bool
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, at, &config)...)
	if config.IsUnknown() {
		return
	}
	want := config
	if want.IsNull() {
		want = types.BoolValue(true)
	}
	if !req.State.Raw.IsNull() {
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, at, &state)...)
		switch {
		case state.IsNull() && config.IsNull(): // imported, and the configuration does not care
			want = state
		case state.IsNull():
			resp.Diagnostics.AddAttributeWarning(at, "automapping_enabled will only be recorded in the state",
				"The permission was imported, and Exchange Online does not report this setting of an existing permission. To make sure that the value is in effect, recreate the permission with -replace.")
		case !state.Equal(want):
			resp.RequiresReplace = append(resp.RequiresReplace, at)
		}
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, at, want)...)
}

func (r *permissionResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	m, d := r.load(ctx, req.Plan)
	resp.Diagnostics.Append(d...)
	timeout, d := m.Timeouts.Create(ctx, 10*time.Minute)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	who, err := r.principal(ctx, m.PrincipalObjectID.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("principal_object_id"), "Retrieving principal "+m.PrincipalObjectID.ValueString(), err.Error())
		return
	}
	id := m.MailboxID.ValueString()
	defer r.client.Lock(id)()
	b, err := r.client.WaitMailbox(ctx, id)
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("mailbox_id"), "Retrieving shared mailbox "+id, err.Error())
		return
	}
	title := fmt.Sprintf("Granting %s on %s to %s", r.kind.permission, b.PrimarySmtpAddress, who.PrimarySmtpAddress)
	exists, err := r.client.HasPermission(ctx, b, r.kind.permission, who)
	if err != nil {
		resp.Diagnostics.AddError(title, err.Error())
		return
	}
	if exists {
		resp.Diagnostics.AddError(tf.ImportAsExists("office365"+r.kind.typeName, id+"/"+r.kind.segment+"/"+m.PrincipalObjectID.ValueString()))
		return
	}
	if err := r.client.AddPermission(ctx, id, r.kind.permission, who, m.AutomappingEnabled.ValueBoolPointer()); err != nil {
		resp.Diagnostics.AddError(title, err.Error())
		if !exchange.IsOutcomeUnknown(err) && ctx.Err() == nil {
			return
		}
		// The permission may exist. Keep it in the state as tainted, so that it is not lost.
	}
	resp.Diagnostics.Append(r.store(ctx, &resp.State, m)...)
}

// principal resolves an object ID. A missing one gets a few more attempts: the user may
// have been created seconds ago.
func (r *permissionResource) principal(ctx context.Context, objectID string) (*exchange.Mailbox, error) {
	for i := 0; ; i++ {
		who, err := r.client.GetRecipient(ctx, objectID)
		if !exchange.IsNotFound(err) {
			if err == nil && who.PrimarySmtpAddress == "" {
				return nil, fmt.Errorf("%s (%s) has no email address in Exchange Online", who.DisplayName, who.RecipientTypeDetails)
			}
			return who, err
		}
		if i == 5 {
			return nil, fmt.Errorf("the principal does not exist in Exchange Online. A user needs a mailbox, and a group must be a mail-enabled security group: %w", err)
		}
		if err := r.client.Pause(ctx, 3); err != nil {
			return nil, err
		}
	}
}

// remembered returns the principal. One that is deleted is represented by its object ID.
func (r *permissionResource) remembered(ctx context.Context, objectID string) (*exchange.Mailbox, error) {
	who, err := r.client.GetRecipient(ctx, objectID)
	if exchange.IsNotFound(err) {
		return &exchange.Mailbox{ExternalDirectoryObjectId: objectID, PrimarySmtpAddress: objectID}, nil
	}
	return who, err
}

func (r *permissionResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	m, d := r.load(ctx, req.State)
	resp.Diagnostics.Append(d...)
	timeout, d := m.Timeouts.Read(ctx, 5*time.Minute)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	found, err := r.exists(ctx, m)
	if err != nil {
		resp.Diagnostics.AddError("Retrieving permission "+m.ID.ValueString(), err.Error())
		return
	}
	if !found {
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(r.store(ctx, &resp.State, m)...)
}

// exists repeats a negative answer once before it is believed.
func (r *permissionResource) exists(ctx context.Context, m permissionModel) (bool, error) {
	who, err := r.remembered(ctx, m.PrincipalObjectID.ValueString())
	if err != nil {
		return false, err
	}
	for i := 0; ; i++ {
		b, err := r.client.GetMailbox(ctx, m.MailboxID.ValueString())
		if err != nil || b == nil {
			return false, err
		}
		ok, err := r.client.HasPermission(ctx, b, r.kind.permission, who)
		if ok || i == 1 || (err != nil && !exchange.IsNotFound(err)) {
			if exchange.IsNotFound(err) {
				err = nil
			}
			return ok, err
		}
		if err := r.client.Pause(ctx, 2); err != nil {
			return false, err
		}
	}
}

// Update only records automapping_enabled of an imported permission or new timeouts.
func (r *permissionResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	m, d := r.load(ctx, req.Plan)
	resp.Diagnostics.Append(d...)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(r.store(ctx, &resp.State, m)...)
	}
}

func (r *permissionResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	m, d := r.load(ctx, req.State)
	resp.Diagnostics.Append(d...)
	timeout, d := m.Timeouts.Delete(ctx, 10*time.Minute)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	id := m.MailboxID.ValueString()
	defer r.client.Lock(id)()
	who, err := r.remembered(ctx, m.PrincipalObjectID.ValueString())
	if err == nil {
		err = r.client.RemovePermission(ctx, id, r.kind.permission, who)
	}
	if err != nil {
		resp.Diagnostics.AddError("Removing permission "+m.ID.ValueString(), err.Error())
	}
}

// ImportState accepts "{mailboxId}/fullAccess/{principalObjectId}".
func (r *permissionResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	p := strings.Split(req.ID, "/")
	if len(p) != 3 || !tf.IsUUID(p[0]) || !strings.EqualFold(p[1], r.kind.segment) || !tf.IsUUID(p[2]) {
		resp.Diagnostics.AddError("Unexpected import ID", fmt.Sprintf("Expected {mailboxId}/%s/{principalObjectId} with object IDs, got %q.", r.kind.segment, req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), strings.ToLower(p[0])+"/"+r.kind.segment+"/"+strings.ToLower(p[2]))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("mailbox_id"), strings.ToLower(p[0]))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("principal_object_id"), strings.ToLower(p[2]))...)
	if r.kind == fullAccess {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("access_right"), "FullAccess")...)
	}
}
