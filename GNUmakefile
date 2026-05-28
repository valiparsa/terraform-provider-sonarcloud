VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
INSTALL_VERSION ?= 0.1.0
NAMESPACE ?= valiparsa
NAME ?= sonarcloud
BINARY ?= terraform-provider-$(NAME)
LDFLAGS := -ldflags "-X main.version=$(VERSION)"

default: build

build:
	go build $(LDFLAGS) -o $(BINARY)

install: build
	mkdir -p ~/.terraform.d/plugins/registry.terraform.io/$(NAMESPACE)/$(NAME)/$(INSTALL_VERSION)/$$(go env GOOS)_$$(go env GOARCH)
	cp $(BINARY) ~/.terraform.d/plugins/registry.terraform.io/$(NAMESPACE)/$(NAME)/$(INSTALL_VERSION)/$$(go env GOOS)_$$(go env GOARCH)/

test:
	go test ./...

# Regenerate docs/ from the schema and examples/ tree. Uses the tools/tools.go
# build-tag pin so the tfplugindocs version is reproducible.
docs:
	go generate ./...

generate: docs

fmt:
	gofmt -s -w .

vet:
	go vet ./...

# Supply-chain CVE scan. Uses `go run` so we don't depend on $GOPATH/bin being
# on PATH and contributors don't have to install govulncheck beforehand.
vulncheck:
	go run golang.org/x/vuln/cmd/govulncheck@latest ./...

.PHONY: build install test docs generate fmt vet vulncheck
