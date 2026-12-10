package exchange

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// SharedMailbox is the RecipientTypeDetails value of a shared mailbox.
const SharedMailbox = "SharedMailbox"

// Mailbox is a mailbox or another recipient, as Exchange returns it.
type Mailbox struct {
	Name, Alias, DisplayName, PrimarySmtpAddress  string
	Guid, ExchangeGuid, ExternalDirectoryObjectId string
	WindowsLiveID, RecipientTypeDetails           string
	EmailAddresses, GrantSendOnBehalfTo           stringList
	HiddenFromAddressListsEnabled                 boolean
	MessageCopyForSentAsEnabled                   boolean
	MessageCopyForSendOnBehalfEnabled             boolean
	IsSoftDeletedByRemove                         boolean
	WhenSoftDeleted                               string
}

func (m *Mailbox) complete() bool {
	return m.ExternalDirectoryObjectId != "" && m.ExchangeGuid != "" && !strings.HasPrefix(m.ExchangeGuid, "00000000-")
}

// Settings are the properties of a shared mailbox that the caller manages.
type Settings struct {
	Name, Alias, DisplayName, PrimarySmtpAddress string
	Aliases                                      []string
	HiddenFromAddressLists                       bool
	MessageCopyForSentAs                         bool
	MessageCopyForSendOnBehalf                   bool
}

// Differences names the settings the mailbox does not have yet.
func (s *Settings) Differences(m *Mailbox) []string {
	var d []string
	check := func(ok bool, name string) {
		if !ok {
			d = append(d, name)
		}
	}
	check(m.Name == s.Name, "name")
	check(m.Alias == s.Alias, "mail nickname")
	check(m.DisplayName == s.DisplayName, "display name")
	check(strings.EqualFold(m.PrimarySmtpAddress, s.PrimarySmtpAddress), "primary SMTP address")
	add, remove := Diff(s.Aliases, Aliases(m.EmailAddresses))
	check(len(add) == 0, fmt.Sprintf("email aliases %v are missing", add))
	check(len(remove) == 0, fmt.Sprintf("email aliases %v are still present", remove))
	check(bool(m.HiddenFromAddressListsEnabled) == s.HiddenFromAddressLists, "hidden from address lists")
	check(bool(m.MessageCopyForSentAsEnabled) == s.MessageCopyForSentAs, "message copy for sent as")
	check(bool(m.MessageCopyForSendOnBehalfEnabled) == s.MessageCopyForSendOnBehalf, "message copy for send on behalf")
	return d
}

func (c *Client) getOne(ctx context.Context, cmdlet, identity string) (*Mailbox, error) {
	r, err := invoke[Mailbox](ctx, c, call{cmdlet: cmdlet, params: Params{"Identity": identity}})
	if err != nil {
		return nil, err
	}
	if len(r) != 1 {
		return nil, fmt.Errorf("%s %q: expected one object, got %d", cmdlet, identity, len(r))
	}
	return &r[0], nil
}

// GetRecipient finds a user, group or mailbox by object ID, address or name.
func (c *Client) GetRecipient(ctx context.Context, identity string) (*Mailbox, error) {
	return c.getOne(ctx, "Get-Recipient", identity)
}

// SoftDeleted lists soft-deleted mailboxes. An answer not older than maxAge may be reused.
func (c *Client) SoftDeleted(ctx context.Context, maxAge time.Duration) ([]Mailbox, error) {
	c.softMu.Lock()
	defer c.softMu.Unlock()
	if c.soft != nil && time.Since(c.softTime) < maxAge {
		return c.soft, nil
	}
	list, err := invoke[Mailbox](ctx, c, call{cmdlet: "Get-Mailbox", params: Params{"SoftDeletedMailbox": true, "ResultSize": "Unlimited"}})
	if err != nil {
		return nil, err
	}
	c.soft, c.softTime = list, time.Now()
	return list, nil
}

func (c *Client) forgetSoftDeleted() {
	c.softMu.Lock()
	c.soft = nil
	c.softMu.Unlock()
}

func byGUID(list []Mailbox, exchangeGUID string) *Mailbox {
	i := slices.IndexFunc(list, func(m Mailbox) bool { return exchangeGUID != "" && strings.EqualFold(m.ExchangeGuid, exchangeGUID) })
	if i < 0 {
		return nil
	}
	return &list[i]
}

func (c *Client) indexed(ctx context.Context, m *Mailbox) (bool, error) {
	r, err := invoke[Mailbox](ctx, c, call{cmdlet: "Get-Mailbox", params: Params{"Filter": "Alias -eq " + quote(m.Alias)}})
	return byGUID(r, m.ExchangeGuid) != nil, err
}

// lookup returns an active mailbox, or nil when there is none. For minutes after
// Remove-Mailbox the deleted object still answers to -Identity but not to -Filter; right
// after New-Mailbox it is the other way round. So "deleted" needs both signs: the mailbox
// is in the soft-deleted list and absent from the filtered one.
func (c *Client) lookup(ctx context.Context, identity string) (*Mailbox, error) {
	m, err := c.getOne(ctx, "Get-Mailbox", identity)
	if IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if bool(m.IsSoftDeletedByRemove) || m.WhenSoftDeleted != "" {
		return nil, nil
	}
	soft, err := c.SoftDeleted(ctx, 15*time.Second)
	if err != nil {
		return nil, err
	}
	if byGUID(soft, m.ExchangeGuid) == nil {
		return m, nil
	}
	if ok, err := c.indexed(ctx, m); err != nil || !ok {
		return nil, err
	}
	return m, nil
}

// GetMailbox returns an active mailbox, or nil when it does not exist. A negative answer is
// confirmed by repeated reads, because it removes the resource from the state.
func (c *Client) GetMailbox(ctx context.Context, identity string) (*Mailbox, error) {
	for i := 0; ; i++ {
		m, err := c.lookup(ctx, identity)
		if m != nil || err != nil || i == 2 {
			return m, err
		}
		if err := c.Pause(ctx, 2); err != nil {
			return nil, err
		}
	}
}

// WaitMailbox waits for a mailbox that may have been created seconds ago.
func (c *Client) WaitMailbox(ctx context.Context, identity string) (m *Mailbox, err error) {
	err = c.WaitFor(ctx, 1, func() (string, error) {
		var err error
		if m, err = c.lookup(ctx, identity); err != nil || m != nil {
			return "", err
		}
		return "mailbox " + identity + " was not found", nil
	})
	return m, err
}

// write changes an object the caller has just read, so "not found" only means that the
// answering server does not have it yet.
func (c *Client) write(ctx context.Context, cmdlet string, p Params) error {
	return c.WaitFor(ctx, 1, func() (string, error) {
		_, err := invoke[json.RawMessage](ctx, c, call{cmdlet: cmdlet, params: p})
		if IsNotFound(err) {
			return err.Error(), nil
		}
		return "", err
	})
}

// Conflicts finds the objects that already use the name or an address. Exchange does not
// refuse to create a mailbox whose namesake was just deleted: it makes a duplicate.
func (c *Client) Conflicts(ctx context.Context, s *Settings) (active *Mailbox, deleted []Mailbox, err error) {
	wanted := fold(append(slices.Clone(s.Aliases), s.Name, s.Alias, s.PrimarySmtpAddress))
	list, err := c.SoftDeleted(ctx, 0)
	if err != nil {
		return nil, nil, err
	}
	for _, m := range list {
		for _, n := range append(Aliases(m.EmailAddresses), baseName(m.Name), m.Alias, m.PrimarySmtpAddress) {
			if _, hit := wanted[strings.ToLower(n)]; hit {
				deleted = append(deleted, m)
				break
			}
		}
	}
	for _, w := range wanted {
		m, err := c.GetRecipient(ctx, w)
		switch {
		case IsNotFound(err):
		case IsAmbiguous(err):
			return nil, nil, fmt.Errorf("%q matches several objects in Exchange Online, remove the duplicates first: %w", w, err)
		case err != nil:
			return nil, nil, err
		case byGUID(list, m.ExchangeGuid) == nil: // otherwise a deleted mailbox that is still visible
			return m, nil, nil
		}
	}
	return nil, deleted, nil
}

// CreateSharedMailbox creates a mailbox. Only the identifying settings are applied.
func (c *Client) CreateSharedMailbox(ctx context.Context, s *Settings) (*Mailbox, error) {
	made, err := invoke[Mailbox](ctx, c, call{cmdlet: "New-Mailbox", once: true, params: Params{
		"Shared": true, "Name": s.Name, "Alias": s.Alias, "DisplayName": s.DisplayName, "PrimarySmtpAddress": s.PrimarySmtpAddress}})
	if err == nil && len(made) == 1 && made[0].complete() {
		return &made[0], nil
	}
	return c.settleNew(ctx, s.PrimarySmtpAddress, false, err)
}

// RestoreMailbox brings back a soft-deleted mailbox with its content and object ID.
func (c *Client) RestoreMailbox(ctx context.Context, exchangeGUID string) (*Mailbox, error) {
	// Only the server that holds the mailbox can run this cmdlet, hence the anchor.
	_, err := invoke[Mailbox](ctx, c, call{cmdlet: "Undo-SoftDeletedMailbox", once: true, anchor: exchangeGUID, params: Params{"SoftDeletedObject": exchangeGUID}})
	return c.settleNew(ctx, exchangeGUID, true, err)
}

// settleNew waits for a mailbox after a create or restore without a complete answer. After
// a 5xx or a lost connection the object may exist, so look before giving up.
func (c *Client) settleNew(ctx context.Context, identity string, restored bool, cause error) (*Mailbox, error) {
	if cause != nil && !IsOutcomeUnknown(cause) {
		return nil, cause
	}
	var found *Mailbox
	err := c.WaitFor(ctx, 1, func() (string, error) {
		m, err := c.getOne(ctx, "Get-Mailbox", identity)
		if IsNotFound(err) {
			return "mailbox " + identity + " was not found", nil
		}
		if err != nil {
			return "", err
		}
		if restored {
			if ok, err := c.indexed(ctx, m); err != nil || !ok {
				return "the restored mailbox is not listed yet", err
			}
		}
		if !m.complete() {
			return "the mailbox has no object ID yet", nil
		}
		found = m
		return "", nil
	})
	if err != nil && cause != nil {
		err = fmt.Errorf("%w; the request may still have succeeded: %w", cause, err)
	}
	return found, err
}

// Apply changes the mailbox to the settings and waits until repeated reads confirm them.
// The caller holds the lock of the mailbox.
func (c *Client) Apply(ctx context.Context, id string, s *Settings) (*Mailbox, error) {
	m, err := c.WaitMailbox(ctx, id)
	if err != nil {
		return nil, err
	}
	set := Params{}
	for k, v := range map[string][2]string{"Name": {m.Name, s.Name}, "Alias": {m.Alias, s.Alias}, "DisplayName": {m.DisplayName, s.DisplayName}} {
		if v[0] != v[1] {
			set[k] = v[1]
		}
	}
	for k, v := range map[string][2]bool{
		"HiddenFromAddressListsEnabled":     {bool(m.HiddenFromAddressListsEnabled), s.HiddenFromAddressLists},
		"MessageCopyForSentAsEnabled":       {bool(m.MessageCopyForSentAsEnabled), s.MessageCopyForSentAs},
		"MessageCopyForSendOnBehalfEnabled": {bool(m.MessageCopyForSendOnBehalfEnabled), s.MessageCopyForSendOnBehalf},
	} {
		if v[0] != v[1] {
			set[k] = v[1]
		}
	}

	have := Aliases(m.EmailAddresses)
	if !strings.EqualFold(m.PrimarySmtpAddress, s.PrimarySmtpAddress) {
		// Changes the primary address in place, the old one stays as an alias.
		if err := c.write(ctx, "Set-Mailbox", Params{"Identity": id, "WindowsEmailAddress": s.PrimarySmtpAddress}); err != nil {
			return nil, err
		}
		_, have = Diff([]string{s.PrimarySmtpAddress}, append(have, m.PrimarySmtpAddress))
	}
	add, remove := Diff(s.Aliases, have)
	// Exchange keeps an address that is also the sign-in name and says so only in a warning.
	if slices.ContainsFunc(remove, func(a string) bool { return strings.EqualFold(a, m.WindowsLiveID) }) {
		if err := c.write(ctx, "Set-Mailbox", Params{"Identity": id, "MicrosoftOnlineServicesID": s.PrimarySmtpAddress}); err != nil {
			return nil, err
		}
	}
	if len(add)+len(remove) > 0 {
		set["EmailAddresses"] = addRemove(smtp(add), smtp(remove))
	}
	if len(set) > 0 {
		set["Identity"] = id
		if err := c.write(ctx, "Set-Mailbox", set); err != nil {
			return nil, err
		}
	}

	var last *Mailbox
	err = c.WaitFor(ctx, 2, func() (string, error) {
		m, err := c.lookup(ctx, id)
		if err != nil {
			return "", err
		}
		if m == nil {
			return "mailbox " + id + " was not found", nil
		}
		last = m
		d := strings.Join(s.Differences(m), ", ")
		if d == "" {
			return "", nil
		}
		// A server that has not seen the new sign-in name yet accepts the removal and keeps the address.
		if _, extra := Diff(s.Aliases, Aliases(m.EmailAddresses)); len(extra) > 0 {
			if err := c.write(ctx, "Set-Mailbox", Params{"Identity": id, "EmailAddresses": addRemove(nil, smtp(extra))}); err != nil {
				return "", err
			}
		}
		if w := c.Warning(id); w != "" {
			d += " (" + w + ")"
		}
		return "not applied yet: " + d, nil
	})
	return last, err
}

func smtp(addresses []string) []string {
	out := make([]string, len(addresses))
	for i, a := range addresses {
		out[i] = "smtp:" + a
	}
	return out
}

// addRemove is the JSON form of the PowerShell value @{Add=...; Remove=...}.
func addRemove(add, remove []string) Params {
	p := Params{"@odata.type": "#Exchange.GenericHashTable"}
	if len(add) > 0 {
		p["Add"] = add
	}
	if len(remove) > 0 {
		p["Remove"] = remove
	}
	return p
}

// ItemCount returns the number of items in the mailbox.
func (c *Client) ItemCount(ctx context.Context, m *Mailbox) (int64, error) {
	r, err := invoke[struct{ ItemCount *json.Number }](ctx, c, call{cmdlet: "Get-MailboxStatistics", anchor: m.ExchangeGuid, params: Params{"Identity": m.ExchangeGuid}})
	if err != nil {
		return 0, err
	}
	if len(r) == 0 { // nobody has opened the mailbox and nothing was delivered yet
		return 0, nil
	}
	if r[0].ItemCount == nil {
		return 0, fmt.Errorf("Get-MailboxStatistics returned no item count for %s", m.PrimarySmtpAddress)
	}
	return r[0].ItemCount.Int64()
}

// DeleteMailbox soft-deletes the mailbox and waits until Exchange lists it as deleted. The
// caller holds the lock of the mailbox.
func (c *Client) DeleteMailbox(ctx context.Context, id, exchangeGUID string) error {
	absent := 0
	return c.WaitFor(ctx, 1, func() (string, error) {
		m, err := c.lookup(ctx, id)
		if err != nil {
			return "", err
		}
		if m != nil {
			// 404 here is a server that lags: neither a failure nor a success.
			_, err := invoke[json.RawMessage](ctx, c, call{cmdlet: "Remove-Mailbox", params: Params{"Identity": id, "Confirm": false}})
			if err != nil && !IsNotFound(err) {
				return "", err
			}
		}
		soft, err := c.SoftDeleted(ctx, 0)
		if err != nil {
			return "", err
		}
		if byGUID(soft, exchangeGUID) != nil {
			return "", nil
		}
		if m == nil {
			if absent++; absent >= 5 { // purged by someone else
				return "", nil
			}
		}
		return "the mailbox is not listed as deleted yet", nil
	})
}
