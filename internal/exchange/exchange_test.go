package exchange

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestAliases(t *testing.T) {
	got := Aliases([]string{"smtp:Extra@example.com", "SMTP:main@example.com", "smtp:main@example.onmicrosoft.com", "X500:/o=ExchangeLabs/cn=x", "SIP:main@example.com", "smtp:a@example.com"})
	if want := []string{"Extra@example.com", "a@example.com"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := Aliases(nil); got == nil || len(got) != 0 {
		t.Fatalf("expected an empty, non-nil list, got %#v", got)
	}
}

func TestDiff(t *testing.T) {
	add, remove := Diff([]string{"A@x", "new@x"}, []string{"a@X", "old@x"})
	if !reflect.DeepEqual(add, []string{"new@x"}) || !reflect.DeepEqual(remove, []string{"old@x"}) {
		t.Fatalf("add=%v remove=%v", add, remove)
	}
}

func TestParseError(t *testing.T) {
	const generic = `"innererror":{"internalexception":{"message":"Exception of type 'X' was thrown."}}`
	for name, c := range map[string]struct {
		body     string
		notFound bool
		text     string
	}{
		"typed":   {`{"error":{"code":"NotFound","message":"Error","details":[{"message":"Ex1|Microsoft.Exchange.Configuration.Tasks.ManagementObjectNotFoundException|no such object"}],` + generic + `}}`, true, "no such object"},
		"untyped": {`{"error":{"code":"NotFound","message":"Error","details":[{"message":"||The operation couldn't be performed because object 'a' couldn't be found on 'dc'."}],` + generic + `}}`, true, "The operation couldn't be performed because object 'a' couldn't be found on 'dc'."},
		"gateway": {`<html>not found</html>`, false, "Not Found"},
	} {
		e := parseError("Get-Mailbox", 404, []byte(c.body))
		if IsNotFound(e) != c.notFound || e.Message != c.text {
			t.Errorf("%s: %+v", name, e)
		}
	}
}

func TestAccessRowDecoding(t *testing.T) {
	var r accessRow
	if err := json.Unmarshal([]byte(`{"User":"jane@example.com","AccessRights":"FullAccess, ReadPermission","IsInherited":"False","Deny":true}`), &r); err != nil {
		t.Fatal(err)
	}
	if !hasRight(r.AccessRights, "fullaccess") || hasRight(r.AccessRights, "SendAs") || bool(r.IsInherited) || !bool(r.Deny) {
		t.Fatalf("%+v", r)
	}
}
