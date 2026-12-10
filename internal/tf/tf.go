// Package tf holds small helpers shared by resources.
package tf

import (
	"fmt"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

var uuid = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

// IsUUID reports whether the string is a UUID.
func IsUUID(s string) bool { return uuid.MatchString(s) }

// UUID validates object IDs.
func UUID() validator.String {
	return stringvalidator.RegexMatches(uuid, "must be a valid UUID")
}

// Email validates a bare SMTP address.
func Email() validator.String {
	return stringvalidator.RegexMatches(regexp.MustCompile(`^[^@\s:]+@[^@\s:]+\.[^@\s:]+$`), "must be an email address without a prefix such as smtp:")
}

// ImportAsExists is the error for an object that already exists, worded as in azurerm.
func ImportAsExists(resourceName, id string) (summary, detail string) {
	return "Resource already exists", fmt.Sprintf("A resource with the ID %q already exists - to be managed via Terraform this resource needs to be imported into the State. Please see the resource documentation for %q for more information.", id, resourceName)
}
