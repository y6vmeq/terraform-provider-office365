package exchange

import (
	"context"
	"fmt"
	"strings"
)

// Objects of RBAC for Applications: a pointer to a service principal, a scope (a set of
// mailboxes) and a role assignment that joins the two.

// ServicePrincipal is a pointer of Exchange to a service principal in Microsoft Entra ID.
type ServicePrincipal struct{ ObjectId, AppId, DisplayName string }

// ManagementScope is a set of recipients.
type ManagementScope struct {
	ExchangeObjectId, Name, RecipientFilter, ScopeRestrictionType string
	Exclusive                                                     boolean
}

// RoleAssignment gives a role to a principal within a scope.
type RoleAssignment struct {
	ExchangeObjectId, Name, Role       string
	RoleAssigneeName, RoleAssigneeType string
	CustomResourceScope                string // the name of the scope
	RecipientWriteScope                string
}

// Scoped reports whether the assignment is limited by a management scope.
func (a *RoleAssignment) Scoped() bool {
	return a.RecipientWriteScope == "CustomRecipientScope" && a.CustomResourceScope != ""
}

// find returns the object, or nil when it does not exist. A negative answer is confirmed by
// repeated reads, because it removes the resource from the state.
func find[T any](ctx context.Context, c *Client, cmdlet, identity string) (*T, error) {
	for i := 0; ; i++ {
		r, err := invoke[T](ctx, c, call{cmdlet: cmdlet, params: Params{"Identity": identity}})
		switch {
		case err == nil && len(r) == 1:
			return &r[0], nil
		case err == nil:
			return nil, fmt.Errorf("%s %q: expected one object, got %d", cmdlet, identity, len(r))
		case !IsNotFound(err):
			return nil, err
		case i == 2:
			return nil, nil
		}
		if err := c.Pause(ctx, 2); err != nil {
			return nil, err
		}
	}
}

// create runs a New- cmdlet once, then waits until repeated reads return an object that
// ready accepts. After an unknown outcome the object may exist, so it is looked up too.
func create[T any](ctx context.Context, c *Client, cmdlet string, p Params, identity string, ready func(*T) string) (*T, error) {
	var cause error
	tries := 0
	err := c.WaitFor(ctx, 1, func() (string, error) {
		_, cause = invoke[T](ctx, c, call{cmdlet: cmdlet, params: p, once: true})
		// An object it refers to may not have reached this server yet, or it does not exist.
		if tries++; IsNotFound(cause) && tries < 6 {
			return cause.Error(), nil
		}
		return "", nil
	})
	if err != nil {
		return nil, err
	}
	if cause != nil && !IsOutcomeUnknown(cause) {
		return nil, cause
	}
	made, err := settle(ctx, c, "Get-"+strings.TrimPrefix(cmdlet, "New-"), identity, cause, ready)
	return made, err
}

// settle waits until two reads in a row return an object that ready accepts.
func settle[T any](ctx context.Context, c *Client, cmdlet, identity string, cause error, ready func(*T) string) (*T, error) {
	var last *T
	misses := 0
	err := c.WaitFor(ctx, 2, func() (string, error) {
		r, err := find[T](ctx, c, cmdlet, identity)
		if err != nil {
			return "", err
		}
		if r == nil {
			if misses++; cause != nil && misses > 2 {
				return "", cause
			}
			return fmt.Sprintf("%s %q is not visible", cmdlet, identity), nil
		}
		last = r
		return ready(r), nil
	})
	return last, err
}

// remove deletes an object until two reads in a row do not find it. An object that is in use
// is retried a few times: its users may have been deleted seconds ago.
func remove[T any](ctx context.Context, c *Client, noun, identity string) error {
	refused := 0
	return c.WaitFor(ctx, 2, func() (string, error) {
		r, err := find[T](ctx, c, "Get-"+noun, identity)
		if err != nil || r == nil {
			return "", err
		}
		_, err = invoke[T](ctx, c, call{cmdlet: "Remove-" + noun, params: Params{"Identity": identity, "Confirm": false}})
		if err != nil && !IsNotFound(err) {
			if refused++; !strings.Contains(err.Error(), "currently in use") || refused > 5 {
				return "", err
			}
		}
		return noun + " " + identity + " is still visible", nil
	})
}

// GetServicePrincipal finds the pointer by object ID, or returns nil.
func (c *Client) GetServicePrincipal(ctx context.Context, objectID string) (*ServicePrincipal, error) {
	return find[ServicePrincipal](ctx, c, "Get-ServicePrincipal", objectID)
}

func named(want string) func(*ServicePrincipal) string {
	return func(p *ServicePrincipal) string {
		if p.DisplayName != want {
			return "the display name is still " + p.DisplayName
		}
		return ""
	}
}

// CreateServicePrincipal creates the pointer.
func (c *Client) CreateServicePrincipal(ctx context.Context, p ServicePrincipal) (*ServicePrincipal, error) {
	return create(ctx, c, "New-ServicePrincipal", Params{"AppId": p.AppId, "ObjectId": p.ObjectId, "DisplayName": p.DisplayName}, p.ObjectId, named(p.DisplayName))
}

// RenameServicePrincipal changes the display name of the pointer.
func (c *Client) RenameServicePrincipal(ctx context.Context, objectID, name string) (*ServicePrincipal, error) {
	if err := c.write(ctx, "Set-ServicePrincipal", Params{"Identity": objectID, "DisplayName": name}); err != nil {
		return nil, err
	}
	return settle(ctx, c, "Get-ServicePrincipal", objectID, nil, named(name))
}

// DeleteServicePrincipal deletes the pointer. Exchange would silently delete the role
// assignments of the application with it, so the pointer is kept while there are any.
func (c *Client) DeleteServicePrincipal(ctx context.Context, objectID string) error {
	for i := 0; ; i++ {
		left, err := c.RoleAssignmentsOf(ctx, objectID)
		if err != nil {
			return err
		}
		if len(left) == 0 {
			break
		}
		if i == 5 {
			names := make([]string, len(left))
			for i, a := range left {
				names[i] = a.Name
			}
			return fmt.Errorf("the application still has role assignments: %s. Exchange Online would delete them together with the service principal. Delete them first or manage them in Terraform", strings.Join(names, ", "))
		}
		if err := c.Pause(ctx, 3); err != nil {
			return err
		}
	}
	return remove[ServicePrincipal](ctx, c, "ServicePrincipal", objectID)
}

// GetManagementScope finds a scope by ID or name, or returns nil.
func (c *Client) GetManagementScope(ctx context.Context, identity string) (*ManagementScope, error) {
	return find[ManagementScope](ctx, c, "Get-ManagementScope", identity)
}

// CreateManagementScope creates a scope of recipients.
func (c *Client) CreateManagementScope(ctx context.Context, name, filter string) (*ManagementScope, error) {
	return create(ctx, c, "New-ManagementScope", Params{"Name": name, "RecipientRestrictionFilter": filter}, name, func(*ManagementScope) string { return "" })
}

// UpdateManagementScope changes the name and, unless it is empty, the filter.
func (c *Client) UpdateManagementScope(ctx context.Context, id, name, filter string) (*ManagementScope, error) {
	before, err := c.GetManagementScope(ctx, id)
	if err != nil || before == nil {
		return nil, fmt.Errorf("management scope %s was not found: %w", id, err)
	}
	p := Params{"Identity": id}
	if before.Name != name {
		p["Name"] = name
	}
	if filter != "" {
		p["RecipientRestrictionFilter"] = filter
	}
	if len(p) == 1 {
		return before, nil
	}
	if err := c.write(ctx, "Set-ManagementScope", p); err != nil {
		return nil, err
	}
	// Exchange rewrites a filter, so the new text cannot be compared. The answer of the
	// server that made the change is taken after it stops changing.
	last := ""
	return settle(ctx, c, "Get-ManagementScope", id, nil, func(s *ManagementScope) string {
		stable := s.RecipientFilter == last
		last = s.RecipientFilter
		switch {
		case s.Name != name:
			return "the name is still " + s.Name
		case !stable:
			return "the filter is being replicated"
		case filter != "" && s.RecipientFilter == before.RecipientFilter && filter != before.RecipientFilter && !sameFilter(filter, before.RecipientFilter):
			return "the filter is still " + s.RecipientFilter
		}
		return ""
	})
}

// sameFilter compares filters without the brackets, spaces and letter case that Exchange
// changes. It only decides how long to wait, never whether there is a difference to show.
func sameFilter(a, b string) bool {
	plain := strings.NewReplacer("(", "", ")", "", " ", "")
	return strings.EqualFold(plain.Replace(a), plain.Replace(b))
}

// DeleteManagementScope deletes a scope.
func (c *Client) DeleteManagementScope(ctx context.Context, id string) error {
	return remove[ManagementScope](ctx, c, "ManagementScope", id)
}

// GetRoleAssignment finds an assignment by ID or name, or returns nil.
func (c *Client) GetRoleAssignment(ctx context.Context, identity string) (*RoleAssignment, error) {
	return find[RoleAssignment](ctx, c, "Get-ManagementRoleAssignment", identity)
}

// RoleAssignmentsOf lists the assignments of an application.
func (c *Client) RoleAssignmentsOf(ctx context.Context, objectID string) ([]RoleAssignment, error) {
	all, err := invoke[RoleAssignment](ctx, c, call{cmdlet: "Get-ManagementRoleAssignment", params: Params{"RoleAssigneeType": "ServicePrincipal"}})
	if err != nil {
		return nil, err
	}
	var out []RoleAssignment
	for _, a := range all {
		if strings.EqualFold(a.RoleAssigneeName, objectID) {
			out = append(out, a)
		}
	}
	return out, nil
}

func within(scope string) func(*RoleAssignment) string {
	return func(a *RoleAssignment) string {
		if !a.Scoped() || a.CustomResourceScope != scope {
			return fmt.Sprintf("the assignment is not limited to the scope %q", scope)
		}
		return ""
	}
}

// CreateRoleAssignment gives an application a role within a scope.
func (c *Client) CreateRoleAssignment(ctx context.Context, name, role, objectID string, scope *ManagementScope) (*RoleAssignment, error) {
	return create(ctx, c, "New-ManagementRoleAssignment", Params{"Name": name, "Role": role, "App": objectID, "CustomResourceScope": scope.ExchangeObjectId}, name, within(scope.Name))
}

// SetRoleAssignmentScope moves an assignment to another scope.
func (c *Client) SetRoleAssignmentScope(ctx context.Context, id string, scope *ManagementScope) (*RoleAssignment, error) {
	if err := c.write(ctx, "Set-ManagementRoleAssignment", Params{"Identity": id, "CustomResourceScope": scope.ExchangeObjectId}); err != nil {
		return nil, err
	}
	return settle(ctx, c, "Get-ManagementRoleAssignment", id, nil, within(scope.Name))
}

// DeleteRoleAssignment deletes an assignment.
func (c *Client) DeleteRoleAssignment(ctx context.Context, id string) error {
	return remove[RoleAssignment](ctx, c, "ManagementRoleAssignment", id)
}
