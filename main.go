package main

import (
	"context"
	"flag"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"

	"github.com/valiparsa/terraform-provider-sonarcloud/internal/provider"
)

// version is overridden at build time via:
//
//	go build -ldflags "-X main.version=$(git describe --tags --always)"
var version = "dev"

// Run `go generate` from the repo root to regenerate the docs/ directory. The
// docs/ output is what registry.terraform.io renders for this provider.
//
//go:generate go run github.com/hashicorp/terraform-plugin-docs/cmd/tfplugindocs generate --provider-name sonarcloud

func main() {
	var debug bool
	flag.BoolVar(&debug, "debug", false, "start in debug mode for tfplugindebug / IDE attach")
	flag.Parse()

	err := providerserver.Serve(context.Background(), provider.New(version), providerserver.ServeOpts{
		Address: "registry.terraform.io/valiparsa/sonarcloud",
		Debug:   debug,
	})
	if err != nil {
		log.Fatal(err)
	}
}
