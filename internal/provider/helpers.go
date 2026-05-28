package provider

import (
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// strPtrIfKnown returns a pointer to the underlying string iff the value is
// known and non-null. Empty string is preserved as a non-nil pointer; only
// null/unknown values yield nil. Callers use the nil/non-nil distinction to
// decide whether to send the field to the API at all.
func strPtrIfKnown(s types.String) *string {
	if s.IsNull() || s.IsUnknown() {
		return nil
	}
	v := s.ValueString()
	return &v
}
