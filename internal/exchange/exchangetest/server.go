// Package exchangetest emulates the part of the Exchange Online admin API that the provider
// uses, including the behaviour that differs from what one would expect.
package exchangetest

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/go-uuid"
)

// Object is a mailbox or a user.
type Object struct {
	Name, Alias, DisplayName, PrimarySmtpAddress  string
	WindowsLiveID, RecipientTypeDetails           string
	Guid, ExchangeGuid, ExternalDirectoryObjectId string
	EmailAddresses, GrantSendOnBehalfTo           []string
	HiddenFromAddressListsEnabled                 bool
	MessageCopyForSentAsEnabled                   bool
	MessageCopyForSendOnBehalfEnabled             bool
	WhenSoftDeleted                               *string
	fullAccess, sendAs                            []*Object
	items                                         int
	visibleFrom                                   time.Time
}

// Server is the emulator. The exported fields may be changed between requests.
type Server struct {
	*httptest.Server

	// Lag is how long new mailboxes stay invisible to -Filter.
	Lag time.Duration
	// Fail, when set, may answer a request instead of the emulator.
	Fail func(cmdlet string, w http.ResponseWriter) bool

	mu      sync.Mutex
	objects []*Object
	calls   []string
}

// New starts an emulator. Close it after use.
func New() *Server {
	s := &Server{}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// AddUser creates a user with a mailbox and returns the object ID.
func (s *Server) AddUser(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.add(name, name+"@example.com", "UserMailbox").ExternalDirectoryObjectId
}

// Edit changes an active object outside of Terraform.
func (s *Server) Edit(name string, f func(*Object)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, e := s.find(name, false)
	if e != nil {
		panic(e.text)
	}
	f(o)
}

// SetItems sets the number of items in the mailbox.
func (s *Server) SetItems(name string, n int) { s.Edit(name, func(o *Object) { o.items = n }) }

// RevokeAll removes every permission on the mailbox outside of Terraform.
func (s *Server) RevokeAll(name string) {
	s.Edit(name, func(o *Object) { o.fullAccess, o.sendAs, o.GrantSendOnBehalfTo = nil, nil, nil })
}

// Get returns a copy of an active object, or nil.
func (s *Server) Get(name string) *Object {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, e := s.find(name, false)
	if e != nil {
		return nil
	}
	c := *o
	return &c
}

// FullAccess lists the names of the principals that can open the mailbox.
func (s *Server) FullAccess(name string) (out []string) {
	for _, p := range s.Get(name).fullAccess {
		out = append(out, p.Name)
	}
	slices.Sort(out)
	return out
}

// Calls returns the cmdlets that were run, and forgets them.
func (s *Server) Calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.calls
	s.calls = nil
	return c
}

type failure struct {
	status           int
	code, kind, text string
}

func notFound(id string) *failure {
	return &failure{404, "NotFound", "Microsoft.Exchange.Configuration.Tasks.ManagementObjectNotFoundException", fmt.Sprintf("The operation couldn't be performed because object '%s' couldn't be found.", id)}
}

func badRequest(text string) *failure {
	return &failure{400, "BadRequest", "Microsoft.Exchange.Configuration.Tasks.TaskException", text}
}

func newID() string { id, _ := uuid.GenerateUUID(); return id }

func (s *Server) add(name, address, kind string) *Object {
	o := &Object{Name: name, Alias: name, DisplayName: name, PrimarySmtpAddress: address, WindowsLiveID: address, RecipientTypeDetails: kind,
		Guid: newID(), ExchangeGuid: newID(), ExternalDirectoryObjectId: newID(),
		EmailAddresses: []string{"smtp:" + name + "@example.onmicrosoft.com", "SMTP:" + address}, GrantSendOnBehalfTo: []string{}, visibleFrom: time.Now().Add(s.Lag)}
	s.objects = append(s.objects, o)
	return o
}

func (s *Server) find(id string, deleted bool) (*Object, *failure) {
	var hit []*Object
	for _, o := range s.objects {
		names := append([]string{o.Name, o.Alias, o.Guid, o.ExchangeGuid, o.ExternalDirectoryObjectId}, bare(o.EmailAddresses)...)
		if (o.WhenSoftDeleted != nil) == deleted && slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, id) }) {
			hit = append(hit, o)
		}
	}
	switch len(hit) {
	case 0:
		return nil, notFound(id)
	case 1:
		return hit[0], nil
	}
	return nil, &failure{409, "Conflict", "Microsoft.Exchange.Configuration.Tasks.ManagementObjectAmbiguousException", id + " matches multiple entries"}
}

func bare(proxies []string) []string {
	out := make([]string, len(proxies))
	for i, p := range proxies {
		_, out[i], _ = strings.Cut(p, ":")
	}
	return out
}

func (s *Server) free(address string, except *Object) *failure {
	for _, o := range s.objects {
		if o != except && o.WhenSoftDeleted == nil && slices.ContainsFunc(bare(o.EmailAddresses), func(a string) bool { return strings.EqualFold(a, address) }) {
			return &failure{409, "Conflict", "Microsoft.Exchange.Management.Tasks.WLCDManagedMemberExistsException", "The proxy address is already being used"}
		}
	}
	return nil
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	var in struct {
		CmdletInput struct {
			CmdletName string
			Parameters map[string]any
		}
	}
	if !strings.HasSuffix(r.URL.Path, "/InvokeCommand") || r.Header.Get("Authorization") != "Bearer test" || json.NewDecoder(r.Body).Decode(&in) != nil {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	cmdlet, p := in.CmdletInput.CmdletName, in.CmdletInput.Parameters
	s.mu.Lock()
	s.calls = append(s.calls, cmdlet)
	fail := s.Fail
	s.mu.Unlock()
	if fail != nil && fail(cmdlet, w) {
		return
	}

	// Parallel permission changes of one mailbox: each starts from the list it has read, and
	// the last one wins.
	if strings.HasSuffix(cmdlet, "MailboxPermission") && !strings.HasPrefix(cmdlet, "Get-") || strings.HasSuffix(cmdlet, "RecipientPermission") && !strings.HasPrefix(cmdlet, "Get-") {
		s.respond(w, nil, nil, s.changePermission(cmdlet, p))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	value, warnings, f := s.run(cmdlet, p, r.Header.Get("X-AnchorMailbox"))
	s.respond(w, value, warnings, f)
}

func (s *Server) respond(w http.ResponseWriter, value any, warnings []string, f *failure) {
	w.Header().Set("Content-Type", "application/json")
	if f != nil {
		w.WriteHeader(f.status)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": f.code, "message": "Error executing cmdlet",
			"details":    []any{map[string]any{"message": "Ex000000|" + f.kind + "|" + f.text}},
			"innererror": map[string]any{"internalexception": map[string]any{"message": "Exception of type 'DirectInvokeCmdletExecutionException' was thrown."}}}})
		return
	}
	if value == nil {
		value = []any{}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"value": value, "@adminapi.warnings": warnings})
}

func (s *Server) changePermission(cmdlet string, p map[string]any) *failure {
	s.mu.Lock()
	o, f := s.find(text(p, "Identity"), false)
	if f == nil {
		var who *Object
		if who, f = s.find(text(p, "User")+text(p, "Trustee"), false); f == nil {
			list := &o.fullAccess
			if strings.HasSuffix(cmdlet, "RecipientPermission") {
				list = &o.sendAs
			}
			next := slices.DeleteFunc(slices.Clone(*list), func(x *Object) bool { return x == who })
			if strings.HasPrefix(cmdlet, "Add-") {
				next = append(next, who)
			}
			s.mu.Unlock()
			time.Sleep(20 * time.Millisecond)
			s.mu.Lock()
			*list = next
		}
	}
	s.mu.Unlock()
	return f
}

func text(p map[string]any, key string) string { v, _ := p[key].(string); return v }

func list(v any) (out []string) {
	a, _ := v.([]any)
	for _, x := range a {
		out = append(out, fmt.Sprint(x))
	}
	return out
}

var filter = regexp.MustCompile(`^Alias -eq '(.*)'$`)

func (s *Server) run(cmdlet string, p map[string]any, anchor string) (any, []string, *failure) {
	p = maps.Clone(p)
	delete(p, "Confirm")
	id := text(p, "Identity")
	switch cmdlet {
	case "Get-Mailbox", "Get-Recipient":
		deleted, _ := p["SoftDeletedMailbox"].(bool)
		if id != "" {
			o, f := s.find(id, deleted)
			if f != nil {
				return nil, nil, f
			}
			return []*Object{o}, nil, nil
		}
		out := []*Object{}
		m := filter.FindStringSubmatch(text(p, "Filter"))
		for _, o := range s.objects {
			if (o.WhenSoftDeleted != nil) == deleted && (m == nil || strings.EqualFold(o.Alias, strings.ReplaceAll(m[1], "''", "'")) && time.Now().After(o.visibleFrom)) {
				out = append(out, o)
			}
		}
		return out, nil, nil

	case "New-Mailbox":
		address := text(p, "PrimarySmtpAddress")
		if shared, _ := p["Shared"].(bool); !shared {
			return nil, nil, badRequest("the emulator creates only shared mailboxes")
		}
		if f := s.free(address, nil); f != nil {
			return nil, nil, f
		}
		o := s.add(text(p, "Name"), address, "SharedMailbox")
		o.Alias, o.DisplayName = text(p, "Alias"), text(p, "DisplayName")
		return []*Object{o}, nil, nil

	case "Remove-Mailbox":
		o, f := s.find(id, false)
		if f != nil {
			return nil, nil, f
		}
		now := time.Now().UTC().Format(time.RFC3339)
		o.WhenSoftDeleted = &now
		return nil, nil, nil

	case "Undo-SoftDeletedMailbox":
		o, f := s.find(text(p, "SoftDeletedObject"), true)
		if f != nil {
			return nil, nil, f
		}
		if !strings.HasPrefix(anchor, "MBX:"+o.ExchangeGuid+"@") {
			return nil, nil, &failure{400, "BadRequest", "Microsoft.Exchange.Configuration.Tasks.CmdletProxyNotAvailableException", "Cmdlet needs proxy"}
		}
		o.WhenSoftDeleted = nil
		return []*Object{o}, nil, nil

	case "Get-MailboxStatistics":
		o, f := s.find(id, false)
		if f != nil {
			return nil, nil, f
		}
		return []any{map[string]any{"ItemCount": o.items}}, nil, nil

	case "Get-MailboxPermission", "Get-RecipientPermission":
		o, f := s.find(id, false)
		if f != nil {
			return nil, nil, f
		}
		key, rights, holders := "User", []string{"FullAccess, ReadPermission"}, o.fullAccess
		if cmdlet == "Get-RecipientPermission" {
			key, rights, holders = "Trustee", []string{"SendAs"}, o.sendAs
		}
		rows := []any{map[string]any{key: `NT AUTHORITY\SELF`, "AccessRights": rights}}
		for _, h := range holders {
			rows = append(rows, map[string]any{key: h.PrimarySmtpAddress, "AccessRights": rights, "IsInherited": false, "Deny": false})
		}
		return rows, nil, nil

	case "Set-Mailbox":
		o, f := s.find(id, false)
		if f != nil {
			return nil, nil, f
		}
		delete(p, "Identity")
		warnings, f := s.set(o, p)
		return nil, warnings, f
	}
	return nil, nil, badRequest("the emulator does not know " + cmdlet)
}

func (s *Server) set(o *Object, p map[string]any) (warnings []string, f *failure) {
	for k, v := range p {
		table, isTable := v.(map[string]any)
		if isTable && table["@odata.type"] != "#Exchange.GenericHashTable" {
			return nil, badRequest("Conversion from Newtonsoft.Json.Linq.JProperty has not been implemented")
		}
		switch k {
		case "Name":
			o.Name = v.(string)
		case "Alias":
			o.Alias = v.(string)
		case "DisplayName":
			o.DisplayName = v.(string)
		case "HiddenFromAddressListsEnabled":
			o.HiddenFromAddressListsEnabled = v.(bool)
		case "MessageCopyForSentAsEnabled":
			o.MessageCopyForSentAsEnabled = v.(bool)
		case "MessageCopyForSendOnBehalfEnabled":
			o.MessageCopyForSendOnBehalfEnabled = v.(bool)
		case "MicrosoftOnlineServicesID":
			o.WindowsLiveID = v.(string)
		case "WindowsEmailAddress":
			if f := s.free(v.(string), o); f != nil {
				return nil, f
			}
			next := []string{"SMTP:" + v.(string)}
			for _, a := range bare(o.EmailAddresses) {
				if !strings.EqualFold(a, v.(string)) {
					next = append(next, "smtp:"+a)
				}
			}
			o.EmailAddresses, o.PrimarySmtpAddress = next, v.(string)
		case "EmailAddresses":
			for _, a := range list(table["Add"]) {
				if f := s.free(strings.TrimPrefix(a, "smtp:"), o); f != nil {
					return nil, f
				}
				o.EmailAddresses = append(o.EmailAddresses, a)
			}
			for _, a := range list(table["Remove"]) {
				if strings.EqualFold(a, "smtp:"+o.WindowsLiveID) {
					warnings = append(warnings, fmt.Sprintf("Proxy address %q is used as WindowsLiveId. So it can't be removed from list of email addresses.", o.WindowsLiveID))
					continue
				}
				o.EmailAddresses = slices.DeleteFunc(o.EmailAddresses, func(x string) bool { return strings.EqualFold(x, a) })
			}
		case "GrantSendOnBehalfTo":
			for verb, names := range table {
				for _, n := range list(names) {
					who, f := s.find(n, false)
					if f != nil {
						return nil, f
					}
					// A shared mailbox is reported by name, a user by object ID.
					n = who.ExternalDirectoryObjectId
					if who.RecipientTypeDetails == "SharedMailbox" {
						n = who.Name
					}
					o.GrantSendOnBehalfTo = slices.DeleteFunc(o.GrantSendOnBehalfTo, func(x string) bool { return x == n })
					if verb == "Add" {
						o.GrantSendOnBehalfTo = append(o.GrantSendOnBehalfTo, n)
					}
				}
			}
		default:
			return nil, badRequest("A parameter cannot be found that matches parameter name '" + k + "'.")
		}
	}
	return warnings, nil
}
