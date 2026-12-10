package exchange

import (
	"encoding/json"
	"slices"
	"strings"
)

// IsServiceAddress reports addresses that Exchange adds and removes on its own.
func IsServiceAddress(a string) bool {
	return strings.HasSuffix(strings.ToLower(a), ".onmicrosoft.com")
}

// Aliases returns the secondary SMTP addresses in a list of proxy addresses. The primary
// address (SMTP:), other address types and service addresses are left out.
func Aliases(proxies []string) []string {
	out := []string{}
	for _, p := range proxies {
		if a, ok := strings.CutPrefix(p, "smtp:"); ok && !IsServiceAddress(a) {
			out = append(out, a)
		}
	}
	slices.Sort(out)
	return out
}

// Diff compares two lists as case-insensitive sets.
func Diff(want, have []string) (add, remove []string) {
	w, h := fold(want), fold(have)
	for k, v := range w {
		if _, ok := h[k]; !ok {
			add = append(add, v)
		}
	}
	for k, v := range h {
		if _, ok := w[k]; !ok {
			remove = append(remove, v)
		}
	}
	slices.Sort(add)
	slices.Sort(remove)
	return add, remove
}

func fold(in []string) map[string]string {
	m := make(map[string]string, len(in))
	for _, s := range in {
		m[strings.ToLower(s)] = s
	}
	return m
}

// hasRight understands the joined form ["FullAccess, ReadPermission"].
func hasRight(rights []string, want string) bool {
	for _, r := range rights {
		for x := range strings.SplitSeq(r, ",") {
			if strings.EqualFold(strings.TrimSpace(x), want) {
				return true
			}
		}
	}
	return false
}

// baseName removes the suffix of a conflict object: "<name>\nCNF:<guid>".
func baseName(n string) string {
	n, _, _ = strings.Cut(n, "\n")
	return n
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// stringList accepts both "a" and ["a", "b"].
type stringList []string

func (l *stringList) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var one string
		if err := json.Unmarshal(b, &one); err != nil {
			return err
		}
		*l = stringList{one}
		return nil
	}
	return json.Unmarshal(b, (*[]string)(l))
}

// boolean accepts both true and "True".
type boolean bool

func (f *boolean) UnmarshalJSON(b []byte) error {
	*f = boolean(strings.EqualFold(strings.Trim(string(b), `"`), "true"))
	return nil
}
