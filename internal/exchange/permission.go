package exchange

import (
	"context"
	"strings"
)

// Permission is a kind of delegation on a mailbox.
type Permission string

const (
	FullAccess   Permission = "FullAccess"
	SendAs       Permission = "SendAs"
	SendOnBehalf Permission = "SendOnBehalf"
)

type accessRow struct {
	User, Trustee     string
	AccessRights      stringList
	IsInherited, Deny boolean
}

// delegates lists the names of everyone who holds the permission directly.
func (c *Client) delegates(ctx context.Context, m *Mailbox, p Permission) ([]string, error) {
	if p == SendOnBehalf {
		return m.GrantSendOnBehalfTo, nil
	}
	cmdlet := "Get-MailboxPermission"
	if p == SendAs {
		cmdlet = "Get-RecipientPermission"
	}
	rows, err := invoke[accessRow](ctx, c, call{cmdlet: cmdlet, params: Params{"Identity": m.ExternalDirectoryObjectId}})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range rows {
		name := r.User + r.Trustee
		system := strings.HasPrefix(strings.ToUpper(name), `NT AUTHORITY\`)
		if name != "" && !system && !bool(r.IsInherited) && !bool(r.Deny) && hasRight(r.AccessRights, string(p)) {
			out = append(out, name)
		}
	}
	return out, nil
}

// HasPermission reports whether the principal holds the permission. Exchange names a
// principal differently in every answer (UPN, object ID, name), so the known names are
// compared first and the other rows are resolved one by one.
func (c *Client) HasPermission(ctx context.Context, m *Mailbox, p Permission, who *Mailbox) (bool, error) {
	names, err := c.delegates(ctx, m, p)
	if err != nil {
		return false, err
	}
	known := fold([]string{who.ExternalDirectoryObjectId, who.Guid, who.Name, who.PrimarySmtpAddress, who.WindowsLiveID})
	delete(known, "")
	for _, n := range names {
		if _, ok := known[strings.ToLower(n)]; ok {
			return true, nil
		}
	}
	for _, n := range names {
		r, err := c.GetRecipient(ctx, n)
		if IsNotFound(err) || IsAmbiguous(err) { // an orphaned SID or a name that is not unique
			continue
		}
		if err != nil {
			return false, err
		}
		if strings.EqualFold(r.ExternalDirectoryObjectId, who.ExternalDirectoryObjectId) {
			return true, nil
		}
	}
	return false, nil
}

func (c *Client) setPermission(ctx context.Context, id string, p Permission, who *Mailbox, verb string, autoMapping *bool) error {
	switch p {
	case FullAccess:
		in := Params{"Identity": id, "User": who.PrimarySmtpAddress, "AccessRights": []string{"FullAccess"}, "InheritanceType": "All", "Confirm": false}
		if autoMapping != nil {
			in["AutoMapping"] = *autoMapping
		}
		return c.write(ctx, verb+"-MailboxPermission", in)
	case SendAs:
		return c.write(ctx, verb+"-RecipientPermission", Params{"Identity": id, "Trustee": who.PrimarySmtpAddress, "AccessRights": []string{"SendAs"}, "Confirm": false})
	default:
		return c.write(ctx, "Set-Mailbox", Params{"Identity": id, "GrantSendOnBehalfTo": Params{
			"@odata.type": "#Exchange.GenericHashTable", verb: []string{who.PrimarySmtpAddress}}})
	}
}

// AddPermission grants the permission and waits until repeated reads show it. The caller
// holds the lock of the mailbox.
func (c *Client) AddPermission(ctx context.Context, id string, p Permission, who *Mailbox, autoMapping *bool) error {
	if err := c.setPermission(ctx, id, p, who, "Add", autoMapping); err != nil {
		return err
	}
	return c.WaitFor(ctx, 2, func() (string, error) {
		m, err := c.lookup(ctx, id)
		if err != nil || m == nil {
			return "mailbox " + id + " was not found", err
		}
		ok, err := c.HasPermission(ctx, m, p, who)
		if ok || (err != nil && !IsNotFound(err)) {
			return "", err
		}
		return "the request was accepted, but the permission is not visible", nil
	})
}

// RemovePermission removes the permission. Removal is idempotent, so it is repeated until
// two reads in a row show no permission. The caller holds the lock of the mailbox.
func (c *Client) RemovePermission(ctx context.Context, id string, p Permission, who *Mailbox) error {
	return c.WaitFor(ctx, 2, func() (string, error) {
		m, err := c.GetMailbox(ctx, id)
		if err != nil || m == nil { // no mailbox, no permission
			return "", err
		}
		ok, err := c.HasPermission(ctx, m, p, who)
		if err == nil && !ok {
			return "", nil
		}
		if err == nil {
			err = c.setPermission(ctx, id, p, who, "Remove", nil)
		}
		if err != nil && !IsNotFound(err) {
			return "", err
		}
		return "the permission is still visible", nil
	})
}
