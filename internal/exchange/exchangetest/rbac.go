package exchangetest

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// ServicePrincipal, Scope and Assignment are the objects of RBAC for Applications.
type ServicePrincipal struct{ ObjectId, AppId, DisplayName string }

type Scope struct {
	ExchangeObjectId, Name, RecipientFilter, ScopeRestrictionType string
	Exclusive                                                     bool
}

type Assignment struct {
	ExchangeObjectId, Name, Role, RoleAssigneeName, RoleAssigneeType string
	CustomResourceScope, RecipientWriteScope                         *string
	scope                                                            *Scope
}

type rbac struct {
	principals  []*ServicePrincipal
	scopes      []*Scope
	assignments []*Assignment
}

// RBAC gives access to the objects outside of Terraform.
func (s *Server) RBAC(f func(principals *[]*ServicePrincipal, scopes *[]*Scope, assignments *[]*Assignment)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.rbac.principals, &s.rbac.scopes, &s.rbac.assignments)
}

// Unscope makes an assignment cover the whole organisation outside of Terraform.
func (a *Assignment) Unscope() { a.scope = nil }

func (a *Assignment) view() *Assignment {
	c := *a
	kind := "Organization"
	if a.scope != nil {
		kind, c.CustomResourceScope = "CustomRecipientScope", &a.scope.Name
	}
	c.RecipientWriteScope = &kind
	return &c
}

func pick[T any](list []*T, id string, names func(*T) []string) (*T, *failure) {
	i := slices.IndexFunc(list, func(x *T) bool {
		return slices.ContainsFunc(names(x), func(n string) bool { return strings.EqualFold(n, id) })
	})
	if i < 0 {
		return nil, notFound(id)
	}
	return list[i], nil
}

func without[T any](list []*T, x *T) []*T {
	return slices.DeleteFunc(list, func(y *T) bool { return x == y })
}

func one[T any](x *T, f *failure) (any, *failure, bool) {
	if f != nil {
		return nil, f, true
	}
	return []*T{x}, nil, true
}

func exists(name string) *failure {
	return &failure{400, "BadRequest", "Microsoft.Exchange.Data.Directory.ADObjectAlreadyExistsException", "The object '" + name + "' already exists."}
}

var condition = regexp.MustCompile(`(?i)([a-z]+)\s+-eq\s+('[^']*')`)

// rewrite stores a filter the way Exchange does: brackets around the parts of a compound one.
func rewrite(filter string) (string, *failure) {
	parts := condition.FindAllStringSubmatch(filter, -1)
	if len(parts) == 0 || !strings.EqualFold(parts[0][1], "Alias") {
		return "", &failure{400, "BadRequest", "System.ArgumentException", "not a recognized filterable property"}
	}
	var out []string
	for _, p := range parts {
		out = append(out, p[1]+" -eq "+p[2])
	}
	if len(out) == 1 {
		return out[0], nil
	}
	return "((" + strings.Join(out, ") -or (") + "))", nil
}

func (r *rbac) run(cmdlet, id string, p map[string]any) (value any, f *failure, known bool) {
	verb, noun, _ := strings.Cut(cmdlet, "-")
	principal := func(id string) (*ServicePrincipal, *failure) {
		return pick(r.principals, id, func(x *ServicePrincipal) []string { return []string{x.ObjectId, x.AppId, x.DisplayName} })
	}
	scope := func(id string) (*Scope, *failure) {
		return pick(r.scopes, id, func(x *Scope) []string { return []string{x.ExchangeObjectId, x.Name} })
	}
	assignment := func(id string) (*Assignment, *failure) {
		return pick(r.assignments, id, func(x *Assignment) []string { return []string{x.ExchangeObjectId, x.Name} })
	}
	done := func(f *failure) (any, *failure, bool) { return nil, f, true }

	switch noun {
	case "ServicePrincipal":
		if verb == "New" {
			if x, _ := principal(text(p, "ObjectId")); x != nil { // the real answer is 500, not 409
				return done(&failure{500, "InternalServerError", "Microsoft.Exchange.Configuration.Tasks.DuplicateExternalDirectoryObjectIdException", "it's already used"})
			}
			x := &ServicePrincipal{ObjectId: text(p, "ObjectId"), AppId: text(p, "AppId"), DisplayName: text(p, "DisplayName")}
			r.principals = append(r.principals, x)
			return one(x, nil)
		}
		x, f := principal(id)
		switch {
		case f != nil || verb == "Get":
			return one(x, f)
		case verb == "Set":
			x.DisplayName = text(p, "DisplayName")
		case verb == "Remove": // the assignments go too, without a warning
			r.principals = without(r.principals, x)
			r.assignments = slices.DeleteFunc(r.assignments, func(a *Assignment) bool { return a.RoleAssigneeName == x.ObjectId })
		}
		return done(nil)

	case "ManagementScope":
		filter, changes := p["RecipientRestrictionFilter"].(string)
		if changes {
			var f *failure
			if filter, f = rewrite(filter); f != nil {
				return done(f)
			}
		}
		if verb == "New" {
			if x, _ := scope(text(p, "Name")); x != nil {
				return done(exists(x.Name))
			}
			x := &Scope{ExchangeObjectId: newID(), Name: text(p, "Name"), RecipientFilter: filter, ScopeRestrictionType: "RecipientScope"}
			r.scopes = append(r.scopes, x)
			return one(x, nil)
		}
		x, f := scope(id)
		switch {
		case f != nil || verb == "Get":
			return one(x, f)
		case verb == "Set":
			if n := text(p, "Name"); n != "" {
				x.Name = n
			}
			if changes {
				x.RecipientFilter = filter
			}
		case verb == "Remove":
			if slices.ContainsFunc(r.assignments, func(a *Assignment) bool { return a.scope == x }) {
				return done(&failure{400, "BadRequest", "System.InvalidOperationException", "The management scope object can't be removed. This scope is currently in use by one or more management role assignments."})
			}
			r.scopes = without(r.scopes, x)
		}
		return done(nil)

	case "ManagementRoleAssignment":
		if verb == "Get" && id == "" {
			out := []*Assignment{}
			for _, a := range r.assignments {
				out = append(out, a.view())
			}
			return out, nil, true
		}
		var to *Scope
		if name := text(p, "CustomResourceScope"); name != "" {
			var f *failure
			if to, f = scope(name); f != nil {
				return done(f)
			}
		}
		if verb == "New" {
			who, f := principal(text(p, "App"))
			if f != nil {
				return done(f)
			}
			if x, _ := assignment(text(p, "Name")); x != nil {
				return done(exists(x.Name))
			}
			if role := text(p, "Role"); role != "Application Mail.Read" && role != "Application Mail.Send" {
				return done(&failure{404, "NotFound", "Microsoft.Exchange.Configuration.Tasks.ManagementObjectNotFoundException", fmt.Sprintf("The %q management role can't be found.", role)})
			}
			x := &Assignment{ExchangeObjectId: newID(), Name: text(p, "Name"), Role: text(p, "Role"), RoleAssigneeName: who.ObjectId, RoleAssigneeType: "ServicePrincipal", scope: to}
			r.assignments = append(r.assignments, x)
			return one(x.view(), nil)
		}
		x, f := assignment(id)
		switch {
		case f != nil:
			return done(f)
		case verb == "Get":
			return one(x.view(), nil)
		case verb == "Set":
			x.scope = to
		case verb == "Remove":
			r.assignments = without(r.assignments, x)
		}
		return done(nil)
	}
	return nil, nil, false
}
