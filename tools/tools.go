//go:build tools

package tools

// Build-tagged so the dependency only resolves when documentation is being
// generated; production builds do not pull tfplugindocs into the binary.
import (
	_ "github.com/hashicorp/terraform-plugin-docs/cmd/tfplugindocs"
)
