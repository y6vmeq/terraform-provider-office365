package provider

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/y6vmeq/terraform-provider-office365/internal/exchange/exchangetest"
)

const box = "office365_shared_mailbox.test"

func mailbox(body ...string) string {
	if !slices.ContainsFunc(body, func(s string) bool { return strings.HasPrefix(s, "deletion_protection_enabled") }) {
		body = append(slices.Clone(body), "deletion_protection_enabled = false")
	}
	return lines(append(append([]string{`resource "office365_shared_mailbox" "test" {`, `  mail_nickname = "support"`}, body...), "}")...)
}

func inPlace(address string) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)}}
}

func verify(f func() error) resource.TestCheckFunc {
	return func(*terraform.State) error { return f() }
}

func TestSharedMailbox_lifecycle(t *testing.T) {
	s, f := emulated(t)
	var id string
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: f,
		CheckDestroy: verify(func() error {
			if s.Get("support") != nil {
				return errors.New("the mailbox still exists")
			}
			return nil
		}),
		Steps: []resource.TestStep{
			{
				Config: mailbox(`display_name = "Support"`, `primary_smtp_address = "Support@example.com"`, `email_aliases = ["help@example.com"]`),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(box, "name", "support"),
					resource.TestCheckResourceAttr(box, "primary_smtp_address", "Support@example.com"),
					resource.TestCheckResourceAttr(box, "email_aliases.#", "1"),
					resource.TestCheckResourceAttrPair(box, "id", box, "object_id"),
					verify(func() error { id = s.Get("support").ExternalDirectoryObjectId; return nil }),
				),
			},
			{ // letter case is not a change
				Config:   mailbox(`display_name = "Support"`, `primary_smtp_address = "support@example.com"`, `email_aliases = ["HELP@example.com"]`),
				PlanOnly: true,
			},
			{
				Config: mailbox(`display_name = "Support team"`, `primary_smtp_address = "support@example.com"`, `email_aliases = ["sos@example.com"]`,
					`hidden_from_address_lists_enabled = true`, `message_copy_for_sent_as_enabled = true`, `message_copy_for_send_on_behalf_enabled = true`),
				ConfigPlanChecks: inPlace(box),
				Check: verify(func() error {
					o := s.Get("support")
					if !o.HiddenFromAddressListsEnabled || !o.MessageCopyForSentAsEnabled || !o.MessageCopyForSendOnBehalfEnabled || o.DisplayName != "Support team" ||
						!slices.Contains(o.EmailAddresses, "smtp:sos@example.com") || slices.Contains(o.EmailAddresses, "smtp:help@example.com") {
						return fmt.Errorf("%+v", o)
					}
					return nil
				}),
			},
			{ // a new primary address replaces the old one although that is the sign-in name
				Config:           mailbox(`display_name = "Support team"`, `primary_smtp_address = "care@example.com"`),
				ConfigPlanChecks: inPlace(box),
				Check: verify(func() error {
					o := s.Get("support")
					want := []string{"SMTP:care@example.com", "smtp:support@example.onmicrosoft.com"}
					if !reflect.DeepEqual(o.EmailAddresses, want) || o.ExternalDirectoryObjectId != id {
						return fmt.Errorf("%+v", o)
					}
					return nil
				}),
			},
			{ // changes made outside of Terraform are found and repaired
				PreConfig: func() {
					s.Edit("support", func(o *exchangetest.Object) {
						o.DisplayName = "Changed"
						o.EmailAddresses = append(o.EmailAddresses, "smtp:rogue@example.com")
					})
				},
				Config:           mailbox(`display_name = "Support team"`, `primary_smtp_address = "care@example.com"`),
				ConfigPlanChecks: inPlace(box),
				Check: verify(func() error {
					if o := s.Get("support"); o.DisplayName != "Support team" || slices.Contains(o.EmailAddresses, "smtp:rogue@example.com") {
						return fmt.Errorf("%+v", o)
					}
					return nil
				}),
			},
			{ResourceName: box, ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"deletion_protection_enabled"}},
			{ResourceName: box, ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"deletion_protection_enabled"}, ImportStateId: "care@example.com"},
		},
	})
}

func TestSharedMailbox_disappears(t *testing.T) {
	s, f := emulated(t)
	config := mailbox(`display_name = "Support"`, `primary_smtp_address = "support@example.com"`, `recover_soft_deleted = true`)
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: f, Steps: []resource.TestStep{
		{Config: config},
		{
			PreConfig: func() {
				now := "2026-01-01T00:00:00Z"
				s.Edit("support", func(o *exchangetest.Object) { o.WhenSoftDeleted = &now })
			},
			Config:           config,
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(box, plancheck.ResourceActionCreate)}},
			Check: verify(func() error {
				if s.Get("support") == nil || slices.Contains(s.Calls(), "Undo-SoftDeletedMailbox") == false {
					return errors.New("the mailbox was not recovered")
				}
				return nil
			}),
		},
	}})
}

func TestSharedMailbox_refusals(t *testing.T) {
	s, f := emulated(t)
	s.AddUser("jane")
	good := mailbox(`display_name = "Support"`, `primary_smtp_address = "support@example.com"`, `deletion_protection_enabled = true`)
	fail := func(text string, body ...string) resource.TestStep {
		return resource.TestStep{Config: mailbox(append([]string{`display_name = "Support"`}, body...)...), ExpectError: regexp.MustCompile(text)}
	}
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: f, Steps: []resource.TestStep{
		fail(`already in use`, `primary_smtp_address = "jane@example.com"`),
		fail(`managed by\s+Exchange`, `primary_smtp_address = "support@example.com"`, `email_aliases = ["a@example.onmicrosoft.com"]`),
		fail(`already the`, `primary_smtp_address = "support@example.com"`, `email_aliases = ["SUPPORT@example.com"]`),
		fail(`without a\s+prefix`, `primary_smtp_address = "smtp:support@example.com"`),
		{Config: good},
		{ // protected by default
			Config:      good,
			Destroy:     true,
			ExpectError: regexp.MustCompile(`protected from deletion`),
		},
		{Config: mailbox(`display_name = "Support"`, `primary_smtp_address = "support@example.com"`, `deletion_protection_enabled = false`)},
		{Config: mailbox(`display_name = "Support"`, `primary_smtp_address = "support@example.com"`, `deletion_protection_enabled = false`), Destroy: true},
		{Config: good, ExpectError: regexp.MustCompile(`recover_soft_deleted = true`)},
	}})
	if slices.Contains(s.Calls(), "Undo-SoftDeletedMailbox") {
		t.Fatal("a mailbox was recovered without permission")
	}
}

func TestSharedMailbox_existing(t *testing.T) {
	s, f := emulated(t)
	s.AddUser("support")
	s.Edit("support", func(o *exchangetest.Object) { o.RecipientTypeDetails = "SharedMailbox" })
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: f, Steps: []resource.TestStep{
		{Config: mailbox(`display_name = "Support"`, `primary_smtp_address = "support@example.com"`), ExpectError: regexp.MustCompile(`needs to be\s+imported`)},
	}})
}

// Throttling, a lost answer to New-Mailbox and a slow index must not create a second mailbox.
func TestSharedMailbox_unreliable(t *testing.T) {
	s, f := emulated(t)
	s.Lag = 300 * time.Millisecond
	var n, created atomic.Int32
	s.Fail = func(cmdlet string, w http.ResponseWriter) bool {
		if cmdlet == "New-Mailbox" && created.Add(1) == 1 {
			http.Error(w, "", http.StatusBadGateway)
			time.AfterFunc(30*time.Millisecond, func() {
				s.AddUser("support")
				s.Edit("support", func(o *exchangetest.Object) { o.RecipientTypeDetails = "SharedMailbox" })
			})
			return true
		}
		switch n.Add(1) % 7 {
		case 3:
			http.Error(w, "", http.StatusTooManyRequests)
			return true
		case 5:
			if cmdlet != "New-Mailbox" {
				http.Error(w, "", http.StatusServiceUnavailable)
				return true
			}
		}
		return false
	}
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: f, Steps: []resource.TestStep{
		{Config: mailbox(`display_name = "Support"`, `primary_smtp_address = "support@example.com"`, `email_aliases = ["help@example.com"]`)},
	}})
	if created.Load() != 1 {
		t.Fatalf("New-Mailbox was sent %d times", created.Load())
	}
}

func TestSharedMailbox_forbidden(t *testing.T) {
	s, f := emulated(t)
	s.Fail = func(cmdlet string, w http.ResponseWriter) bool {
		if cmdlet != "New-Mailbox" {
			return false
		}
		w.Header().Set("Content-Encoding", "gzip") // as the service does: the body is not gzip
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write(make([]byte, 64))
		return true
	}
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: f, Steps: []resource.TestStep{
		{Config: mailbox(`display_name = "Support"`, `primary_smtp_address = "support@example.com"`), ExpectError: regexp.MustCompile(`no\s+Exchange\s+Online\s+role`)},
	}})
}

func TestSharedMailboxDataSource(t *testing.T) {
	_, f := emulated(t)
	base := mailbox(`display_name = "Support"`, `primary_smtp_address = "support@example.com"`, `email_aliases = ["help@example.com"]`)
	read := func(arg string) string {
		return lines(base, `data "office365_shared_mailbox" "test" {`, arg, `depends_on = [office365_shared_mailbox.test]`, `}`)
	}
	const d = "data.office365_shared_mailbox.test"
	same := resource.ComposeTestCheckFunc(
		resource.TestCheckResourceAttrPair(d, "id", box, "id"),
		resource.TestCheckResourceAttrPair(d, "primary_smtp_address", box, "primary_smtp_address"),
		resource.TestCheckResourceAttr(d, "email_aliases.#", "1"),
	)
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: f, Steps: []resource.TestStep{
		{Config: read(``), ExpectError: regexp.MustCompile(`(?i)exactly one`)},
		{Config: read(`primary_smtp_address = "support@example.com"`), Check: same},
		{Config: read(`mail_nickname = "support"`), Check: same},
		{Config: read(`object_id = office365_shared_mailbox.test.id`), Check: same},
		{Config: read(`mail_nickname = "absent"`), ExpectError: regexp.MustCompile(`was not found`)},
		{Config: base},
	}})
}
