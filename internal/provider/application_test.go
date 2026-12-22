package provider

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/y6vmeq/terraform-provider-office365/internal/exchange/exchangetest"
)

const (
	appObject = "0a69e6a0-0000-4000-8000-0000000000aa"
	appClient = "0a69e6a0-0000-4000-8000-0000000000bb"
	spAddr    = "office365_service_principal.app"
	scopeAddr = "office365_management_scope.box"
	readAddr  = "office365_application_role_assignment.read"
)

func principalBlock(name string) string {
	return fmt.Sprintf(`resource "office365_service_principal" "app" {
  object_id    = %q
  client_id    = %q
  display_name = %q
}`, appObject, appClient, name)
}

func scopeBlock(label, name, filter string) string {
	return fmt.Sprintf(`resource "office365_management_scope" %q {
  name             = %q
  recipient_filter = %q
}`, label, name, filter)
}

func assignmentBlock(label, name, role, scope string) string {
	return fmt.Sprintf(`resource "office365_application_role_assignment" %q {
  name                        = %q
  role_name                   = %q
  service_principal_object_id = office365_service_principal.app.object_id
  management_scope_id         = office365_management_scope.%s.id
}`, label, name, role, scope)
}

type (
	principals  = *[]*exchangetest.ServicePrincipal
	scopes      = *[]*exchangetest.Scope
	assignments = *[]*exchangetest.Assignment
)

func action(address string, a plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, a)}}
}

func TestApplicationAccess_lifecycle(t *testing.T) {
	s, f := emulated(t)
	const one, two = "Alias -eq 'support'", "alias -EQ 'support' -or  Alias -eq 'sales'"
	full := func(appName, scopeName, filter string) string {
		return lines(principalBlock(appName), scopeBlock("box", scopeName, filter), assignmentBlock("read", "app-read", "Application Mail.Read", "box"), assignmentBlock("send", "app-send", "Application Mail.Send", "box"))
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: f,
		CheckDestroy: verify(func() (err error) {
			s.RBAC(func(p principals, c scopes, a assignments) {
				if len(*p)+len(*c)+len(*a) != 0 {
					err = errors.New("objects are left after destroy")
				}
			})
			return err
		}),
		Steps: []resource.TestStep{
			{Config: full("App", "box-support", one)},
			{ResourceName: spAddr, ImportState: true, ImportStateVerify: true},
			{ResourceName: scopeAddr, ImportState: true, ImportStateVerify: true, ImportStateId: "box-support", ImportStateVerifyIdentifierAttribute: "id"},
			{ResourceName: readAddr, ImportState: true, ImportStateVerify: true, ImportStateId: "app-read", ImportStateVerifyIdentifierAttribute: "id"},
			{Config: full("App 2", "box-support", one), ConfigPlanChecks: action(spAddr, plancheck.ResourceActionUpdate)},
			// Exchange rewrites the filter. The framework checks that the next plan is empty.
			{Config: full("App 2", "box-renamed", two), ConfigPlanChecks: action(scopeAddr, plancheck.ResourceActionUpdate),
				Check: resource.TestCheckResourceAttr(scopeAddr, "effective_recipient_filter", "((alias -eq 'support') -or (Alias -eq 'sales'))")},
			{ // somebody widened the filter
				PreConfig: func() {
					s.RBAC(func(_ principals, c scopes, _ assignments) { (*c)[0].RecipientFilter = "Alias -ne 'nobody'" })
				},
				Config: full("App 2", "box-renamed", two), ConfigPlanChecks: action(scopeAddr, plancheck.ResourceActionUpdate),
				Check: resource.TestCheckResourceAttr(scopeAddr, "effective_recipient_filter", "((alias -eq 'support') -or (Alias -eq 'sales'))"),
			},
			{ // somebody removed the scope from the assignment: it covers every mailbox now
				PreConfig: func() { s.RBAC(func(_ principals, _ scopes, a assignments) { (*a)[0].Unscope(); (*a)[1].Unscope() }) },
				Config:    full("App 2", "box-renamed", two), ConfigPlanChecks: action(readAddr, plancheck.ResourceActionUpdate),
			},
			{ // somebody deleted an assignment
				PreConfig: func() { s.RBAC(func(_ principals, _ scopes, a assignments) { *a = nil }) },
				Config:    full("App 2", "box-renamed", two), ConfigPlanChecks: action(readAddr, plancheck.ResourceActionCreate),
			},
			{ // another scope: in place, without a moment when the application has no access
				Config: lines(full("App 2", "box-renamed", two)[:0], principalBlock("App 2"), scopeBlock("box", "box-renamed", two), scopeBlock("other", "box-other", one),
					assignmentBlock("read", "app-read", "Application Mail.Read", "other"), assignmentBlock("send", "app-send", "Application Mail.Send", "box")),
				ConfigPlanChecks: action(readAddr, plancheck.ResourceActionUpdate),
			},
		},
	})
}

func TestApplicationAccess_refusals(t *testing.T) {
	s, f := emulated(t)
	base := lines(principalBlock("App"), scopeBlock("box", "box", "Alias -eq 'support'"), assignmentBlock("read", "app-read", "Application Mail.Read", "box"))
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: f, Steps: []resource.TestStep{
		{Config: lines(principalBlock("App"), scopeBlock("box", "box", "Alias -eq 'support'"), assignmentBlock("read", "app-read", "Mail.Read", "box")), ExpectError: regexp.MustCompile(`must be an application\s+role`)},
		{Config: lines(principalBlock("App"), scopeBlock("box", "box", "Alias -eq 'support'"), assignmentBlock("read", "app-read", "Application Mail.Raed", "box")), ExpectError: regexp.MustCompile(`can't be found`)},
		{Config: scopeBlock("box", "box", "Nope -eq 'x'"), ExpectError: regexp.MustCompile(`filterable`)},
		{Config: base},
		{Config: lines(base, assignmentBlock("again", "app-read-again", "Application Mail.Read", "box")), ExpectError: regexp.MustCompile(`"app-read"\s+already\s+exists`)},
		{Config: lines(base, scopeBlock("again", "box", "Alias -eq 'x'")), ExpectError: regexp.MustCompile(`already\s+exists`)},
		{ // an assignment made by hand would be deleted together with the service principal
			PreConfig: func() {
				s.RBAC(func(_ principals, _ scopes, a assignments) {
					*a = append(*a, &exchangetest.Assignment{ExchangeObjectId: "by-hand", Name: "by-hand", Role: "Application Mail.Send", RoleAssigneeName: appObject, RoleAssigneeType: "ServicePrincipal"})
				})
			},
			Config: scopeBlock("box", "box", "Alias -eq 'support'"), ExpectError: regexp.MustCompile(`still has role assignments:\s+by-hand`),
		},
		{
			PreConfig: func() {
				s.RBAC(func(_ principals, _ scopes, a assignments) {
					*a = slices.DeleteFunc(*a, func(x *exchangetest.Assignment) bool { return x.Name == "by-hand" })
				})
			},
			Config: scopeBlock("box", "box", "Alias -eq 'support'"),
		},
	}})
}

// The service answers 500 although it has created the object, or loses the first request.
func TestApplicationAccess_unreliable(t *testing.T) {
	s, f := emulated(t)
	var n atomic.Int32
	s.Fail = func(cmdlet string, w http.ResponseWriter) bool {
		if cmdlet == "Set-ServicePrincipal" && n.Add(1) == 1 || cmdlet == "Get-ManagementScope" && n.Add(1) == 4 {
			w.WriteHeader(http.StatusInternalServerError)
			return true
		}
		return false
	}
	base := lines(scopeBlock("box", "box", "Alias -eq 'support'"), assignmentBlock("read", "app-read", "Application Mail.Read", "box"))
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: f, Steps: []resource.TestStep{
		{Config: lines(base, principalBlock("App"))},
		{Config: lines(base, principalBlock("App 2"))},
	}})
}
