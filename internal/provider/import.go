package provider

import "strings"

// splitImportID parses an "<organization>/<id>" import identifier.
func splitImportID(raw string) (organization, id string, ok bool) {
	parts := strings.SplitN(raw, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}
