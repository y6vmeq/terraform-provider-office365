package provider

import (
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func grants(principals map[string]string, extra string) string {
	out := mailbox(`display_name = "Support"`, `primary_smtp_address = "support@example.com"`)
	for name, id := range principals {
		for _, kind := range []string{"permission", "send_as_permission", "send_on_behalf_permission"} {
			out = lines(out, fmt.Sprintf(`resource "office365_mailbox_%s" "%s" {`, kind, name), `mailbox_id = office365_shared_mailbox.test.id`, fmt.Sprintf(`principal_object_id = %q`, id))
			if kind == "permission" {
				out = lines(out, extra)
			}
			out = lines(out, "}")
		}
	}
	return out
}

// Terraform grants in parallel, and Exchange silently loses parallel changes of one mailbox.
func TestPermissions_lifecycle(t *testing.T) {
	s, f := emulated(t)
	jane, joe, ann := s.AddUser("jane"), s.AddUser("joe"), s.AddUser("ann")
	all := map[string]string{"jane": jane, "joe": joe, "ann": ann}
	holders := func(want ...string) resource.TestCheckFunc {
		return verify(func() error {
			if got := s.FullAccess("support"); !reflect.DeepEqual(got, want) {
				return fmt.Errorf("FullAccess: got %v, want %v", got, want)
			}
			if got := len(s.Get("support").GrantSendOnBehalfTo); got != len(want) {
				return fmt.Errorf("SendOnBehalf: got %d, want %d", got, len(want))
			}
			return nil
		})
	}
	importID := func(segment string) resource.ImportStateIdFunc {
		return func(st *terraform.State) (string, error) {
			return st.RootModule().Resources[box].Primary.ID + "/" + segment + "/" + jane, nil
		}
	}
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: f, Steps: []resource.TestStep{
		{Config: grants(all, ""), Check: holders("ann", "jane", "joe")},
		{Config: grants(map[string]string{"jane": jane}, ""), Check: holders("jane")},
		{
			PreConfig: func() { s.RevokeAll("support") },
			Config:    grants(map[string]string{"jane": jane}, ""),
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction("office365_mailbox_permission.jane", plancheck.ResourceActionCreate),
				plancheck.ExpectResourceAction("office365_mailbox_send_as_permission.jane", plancheck.ResourceActionCreate),
				plancheck.ExpectResourceAction("office365_mailbox_send_on_behalf_permission.jane", plancheck.ResourceActionCreate),
			}},
			Check: holders("jane"),
		},
		{ResourceName: "office365_mailbox_permission.jane", ImportState: true, ImportStateVerify: true, ImportStateIdFunc: importID("fullAccess"), ImportStateVerifyIgnore: []string{"automapping_enabled"}},
		{ResourceName: "office365_mailbox_send_as_permission.jane", ImportState: true, ImportStateVerify: true, ImportStateIdFunc: importID("sendAs")},
		{ResourceName: "office365_mailbox_send_on_behalf_permission.jane", ImportState: true, ImportStateVerify: true, ImportStateIdFunc: importID("sendOnBehalf")},
		{ResourceName: "office365_mailbox_permission.jane", ImportState: true, ImportStateId: "support/jane", ExpectError: regexp.MustCompile(`Unexpected import ID`)},
		{ // the value reaches Exchange only with a new permission
			Config: grants(map[string]string{"jane": jane}, `automapping_enabled = false`),
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction("office365_mailbox_permission.jane", plancheck.ResourceActionReplace),
			}},
			Check: holders("jane"),
		},
	}})
}

func TestPermissions_sharedMailboxAsPrincipal(t *testing.T) {
	_, f := emulated(t)
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: f, Steps: []resource.TestStep{{
		Config: lines(mailbox(`display_name = "Support"`, `primary_smtp_address = "support@example.com"`),
			`resource "office365_shared_mailbox" "other" {`, `mail_nickname = "other"`, `display_name = "Other"`, `primary_smtp_address = "other@example.com"`, `deletion_protection_enabled = false`, `}`,
			`resource "office365_mailbox_send_on_behalf_permission" "other" {`, `mailbox_id = office365_shared_mailbox.test.id`, `principal_object_id = office365_shared_mailbox.other.object_id`, `}`),
	}}})
}

func TestPermissions_refusals(t *testing.T) {
	s, f := emulated(t)
	jane := s.AddUser("jane")
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: f, Steps: []resource.TestStep{
		{Config: grants(map[string]string{"nobody": "00000000-0000-0000-0000-00000000dead"}, ""), ExpectError: regexp.MustCompile(`does\s+not\s+exist\s+in\s+Exchange\s+Online`)},
		{Config: grants(map[string]string{"jane": "jane@example.com"}, ""), ExpectError: regexp.MustCompile(`valid UUID`)},
		{Config: grants(map[string]string{"jane": jane}, "")},
		{ // the same permission described twice
			Config:      lines(grants(map[string]string{"jane": jane}, ""), `resource "office365_mailbox_permission" "again" {`, `mailbox_id = office365_shared_mailbox.test.id`, fmt.Sprintf(`principal_object_id = %q`, jane), `}`),
			ExpectError: regexp.MustCompile(`already exists`),
		},
	}})
	if s.Get("support") != nil {
		t.Fatal(errors.New("the mailbox was not destroyed"))
	}
}
