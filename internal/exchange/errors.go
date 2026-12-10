package exchange

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

// Error is a failed cmdlet.
type Error struct {
	Cmdlet  string
	Code    string
	Type    string // .NET exception type, the only reliable discriminator
	Message string
	Status  int // 0 = no HTTP answer
}

func (e *Error) Error() string {
	parts := []string{e.Cmdlet + ":"}
	if e.Status != 0 {
		parts = append(parts, fmt.Sprintf("unexpected status %d", e.Status))
	}
	if e.Code != "" {
		parts = append(parts, "("+e.Code+")")
	}
	if t := e.Type[strings.LastIndex(e.Type, ".")+1:]; t != "" {
		parts = append(parts, "with "+t)
	}
	return strings.Join(parts, " ") + ": " + e.Message
}

// Some "not found" answers carry no exception type, only this text.
var notFoundText = regexp.MustCompile(`The operation couldn't be performed because object '.*' couldn't be found on '`)

// IsNotFound reports that Exchange itself said that the object does not exist.
// A bare 404, for example from a gateway, does not count.
func IsNotFound(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusNotFound &&
		(strings.HasSuffix(e.Type, "ManagementObjectNotFoundException") || notFoundText.MatchString(e.Message))
}

// IsAmbiguous reports that the identity matches several objects.
func IsAmbiguous(err error) bool {
	var e *Error
	return errors.As(err, &e) && strings.HasSuffix(e.Type, "ManagementObjectAmbiguousException")
}

// IsOutcomeUnknown reports that the cmdlet may have been executed although no success came back.
func IsOutcomeUnknown(err error) bool {
	var e *Error
	return errors.As(err, &e) && (e.Status == 0 || e.Status >= 500)
}

func parseError(cmdlet string, status int, body []byte) *Error {
	var b struct {
		Error struct {
			Code, Message string
			Details       []struct{ Message string }
			InnerError    struct {
				InternalException struct{ Message string }
			}
		}
	}
	e := &Error{Cmdlet: cmdlet, Status: status}
	if json.Unmarshal(body, &b) != nil || b.Error.Code == "" {
		e.Message = http.StatusText(status)
		return e
	}
	e.Code, e.Message = b.Error.Code, b.Error.Message
	// On 404 this text is only "Exception of type ... was thrown", the useful one is in details.
	if m := b.Error.InnerError.InternalException.Message; m != "" && !strings.HasPrefix(m, "Exception of type") {
		e.Message = m
	}
	for _, d := range b.Error.Details { // "<context>|<exception type>|<text>"
		if p := strings.SplitN(d.Message, "|", 3); len(p) == 3 {
			e.Type, e.Message = p[1], p[2]
			break
		}
	}
	return e
}
