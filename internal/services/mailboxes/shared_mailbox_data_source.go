package mailboxes

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-validators/datasourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/y6vmeq/terraform-provider-office365/internal/exchange"
	"github.com/y6vmeq/terraform-provider-office365/internal/tf"
)

var (
	_ datasource.DataSourceWithConfigure        = &sharedMailboxDataSource{}
	_ datasource.DataSourceWithConfigValidators = &sharedMailboxDataSource{}
)

type sharedMailboxDataSource struct{ client *exchange.Client }

type sharedMailboxDataModel struct {
	ID                                types.String `tfsdk:"id"`
	ObjectID                          types.String `tfsdk:"object_id"`
	ExchangeGUID                      types.String `tfsdk:"exchange_guid"`
	Name                              types.String `tfsdk:"name"`
	DisplayName                       types.String `tfsdk:"display_name"`
	MailNickname                      types.String `tfsdk:"mail_nickname"`
	PrimarySmtpAddress                types.String `tfsdk:"primary_smtp_address"`
	EmailAliases                      types.Set    `tfsdk:"email_aliases"`
	HiddenFromAddressListsEnabled     types.Bool   `tfsdk:"hidden_from_address_lists_enabled"`
	MessageCopyForSentAsEnabled       types.Bool   `tfsdk:"message_copy_for_sent_as_enabled"`
	MessageCopyForSendOnBehalfEnabled types.Bool   `tfsdk:"message_copy_for_send_on_behalf_enabled"`
}

func (d *sharedMailboxDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_shared_mailbox"
}

func (d *sharedMailboxDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = client(req.ProviderData, &resp.Diagnostics)
}

func (d *sharedMailboxDataSource) ConfigValidators(context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{datasourcevalidator.ExactlyOneOf(path.MatchRoot("object_id"), path.MatchRoot("primary_smtp_address"), path.MatchRoot("mail_nickname"))}
}

func (d *sharedMailboxDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Gets information about a shared mailbox within Exchange Online.\n\n~> One of `object_id`, `primary_smtp_address` or `mail_nickname` must be specified.",
		Attributes: map[string]schema.Attribute{
			"id":                                schema.StringAttribute{Computed: true, MarkdownDescription: "The ID of the shared mailbox. It is the same as `object_id`."},
			"object_id":                         schema.StringAttribute{Optional: true, Computed: true, Validators: []validator.String{tf.UUID()}, MarkdownDescription: "The object ID of the shared mailbox in Microsoft Entra ID."},
			"primary_smtp_address":              schema.StringAttribute{Optional: true, Computed: true, Validators: []validator.String{tf.Email()}, MarkdownDescription: "The primary SMTP address of the shared mailbox."},
			"mail_nickname":                     schema.StringAttribute{Optional: true, Computed: true, MarkdownDescription: "The mail alias for the shared mailbox."},
			"exchange_guid":                     schema.StringAttribute{Computed: true, MarkdownDescription: "The Exchange GUID of the mailbox."},
			"name":                              schema.StringAttribute{Computed: true, MarkdownDescription: "The unique name of the mailbox object in Exchange Online."},
			"display_name":                      schema.StringAttribute{Computed: true, MarkdownDescription: "The display name for the shared mailbox."},
			"email_aliases":                     schema.SetAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "Additional SMTP addresses of the shared mailbox, without `*.onmicrosoft.com`."},
			"hidden_from_address_lists_enabled": schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether the shared mailbox is hidden from address lists."},
			"message_copy_for_sent_as_enabled":  schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether messages sent as the shared mailbox are also copied to its Sent Items folder."},
			"message_copy_for_send_on_behalf_enabled": schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether messages sent on behalf of the shared mailbox are also copied to its Sent Items folder."},
		},
	}
}

func (d *sharedMailboxDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var in sharedMailboxDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &in)...)
	if resp.Diagnostics.HasError() {
		return
	}
	identity := in.ObjectID.ValueString() + in.PrimarySmtpAddress.ValueString() + in.MailNickname.ValueString()
	b := importMailbox(ctx, d.client, identity, &resp.Diagnostics)
	if b == nil {
		return
	}
	m := sharedMailboxModel{PrimarySmtpAddress: in.PrimarySmtpAddress, EmailAliases: types.SetNull(types.StringType)}
	resp.Diagnostics.Append(m.flatten(ctx, b)...)
	if !in.MailNickname.IsNull() {
		m.MailNickname = in.MailNickname
	}
	if !in.ObjectID.IsNull() {
		m.ObjectID = in.ObjectID
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &sharedMailboxDataModel{
		ID: m.ID, ObjectID: m.ObjectID, ExchangeGUID: m.ExchangeGUID, Name: m.Name, DisplayName: m.DisplayName,
		MailNickname: m.MailNickname, PrimarySmtpAddress: m.PrimarySmtpAddress, EmailAliases: m.EmailAliases,
		HiddenFromAddressListsEnabled:     m.HiddenFromAddressListsEnabled,
		MessageCopyForSentAsEnabled:       m.MessageCopyForSentAsEnabled,
		MessageCopyForSendOnBehalfEnabled: m.MessageCopyForSendOnBehalfEnabled,
	})...)
}
