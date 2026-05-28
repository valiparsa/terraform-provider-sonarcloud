# Contributing

## Build and test

```sh
make build         # compiles ./terraform-provider-sonarcloud
make install       # installs into ~/.terraform.d/plugins/...
make test          # go test ./... (unit tests, httptest-stubbed)
make vet           # go vet ./...
make fmt           # gofmt -s -w .
make docs          # regenerate docs/ via tfplugindocs
make vulncheck     # govulncheck ./...
```

The build stamps the binary with `git describe --tags --always --dirty`
(falling back to `dev`) via `-ldflags "-X main.version=..."`. The version is
sent in the `User-Agent` header and surfaced in the provider's `Metadata`
response, so SonarCloud audit logs can identify the binary.

Use a local `~/.terraformrc` with a `dev_overrides` block pointing at the
`make install` location to test changes against real configurations without
running a release.

## Debugging

The binary supports the standard plugin-framework debug entrypoint. Start it
under a debugger:

```sh
dlv exec --headless --listen=:2345 --api-version=2 -- ./terraform-provider-sonarcloud -debug
```

Export the printed `TF_REATTACH_PROVIDERS=...` line in the shell that runs
`terraform plan|apply` and Terraform will reattach instead of spawning its own
process.

## Acceptance tests

Acceptance tests hit the real SonarCloud API and create/delete real resources.
They are skipped unless `TF_ACC=1` is set:

```sh
TF_ACC=1 \
  SONARCLOUD_TOKEN=squ_xxx \
  SONARCLOUD_ORGANIZATION=my-org \
  go test ./internal/provider/ -run TestAcc -v -timeout 30m
```

Optional: `SONARCLOUD_TEST_GROUP` overrides the default `Members` group used
by the permissions acceptance test.

## Documentation

`docs/` is regenerated from the schema and `examples/` tree by
[`terraform-plugin-docs`](https://github.com/hashicorp/terraform-plugin-docs).
The dependency is held behind a `tools` build tag in `tools/tools.go` so it is
not linked into the production binary.

```sh
go generate ./...    # equivalent to: make docs
```

The Terraform Registry renders the committed `docs/` Markdown verbatim — there
is no docs build step on its side. Always regenerate and commit before tagging
a release; the `generate` job in `.github/workflows/test.yml` enforces this on
every PR.

## Releasing to the Registry

1. Tag a semver release: `git tag v0.1.0 && git push --tags`.
2. `.github/workflows/release.yml` runs GoReleaser against `.goreleaser.yml`,
   producing per-OS zips, `_SHA256SUMS`, a GPG signature, and the
   `terraform-registry-manifest.json` attached as a release asset.
3. The Registry polls GitHub Releases under the namespace you registered at
   <https://registry.terraform.io/publish/provider>; it ingests the new
   version automatically once the GPG signature validates against the public
   key you uploaded.
4. Required repo secrets: `GPG_PRIVATE_KEY`, `PASSPHRASE`.

## Security model

- `Authorization: Bearer <token>` per the official [Web API guidance](https://docs.sonarsource.com/sonarqube-cloud/appendices/web-api/).
- The `token` attribute is `Sensitive` (redacted in plan output) and masked in
  SDK logs via `tflog.MaskFieldValuesWithFieldKeys("token")`.
- The provider rejects `http://` URLs (except loopback) at configure time so
  the bearer token is never sent in cleartext.
- The HTTP client also refuses to follow any redirect whose target is not
  HTTPS (or http loopback) — Go's net/http strips `Authorization` on cross-host
  redirects but not on same-host scheme downgrades, so we close that gap.
- POST bodies are form-encoded, not URL-query — *"If you use URI query
  parameters instead then these parameters won't be securely passed to the
  endpoint."*
- 429 responses are retried up to three times, honoring `Retry-After` (seconds
  or HTTP-date per RFC 9110 §10.2.3), capped at 10 minutes.
- Provider-config values that resolve to `unknown` at plan time (e.g. a token
  sourced from a not-yet-read `data.vault_*` resource) are rejected with a
  clear diagnostic rather than silently falling through to environment vars.

## Supply chain

The runtime binary links only the `github.com/hashicorp/terraform-plugin-*`
families. Heavier indirect modules visible in `go.mod` (`go-git`, `hc-install`,
`terraform-exec`, `terraform-plugin-sdk/v2`, `terraform-plugin-docs`, …) are
pulled in by `terraform-plugin-testing` or by `tools/tools.go` and are **not**
linked into the production binary — they are compiled only when running
acceptance tests or generating docs.

`make vulncheck` runs `govulncheck` against the current module graph.

## API conformance

Every endpoint, parameter name, and response shape used by the provider has
been cross-checked against the live SonarCloud introspection endpoint
(`https://sonarcloud.io/api/webservices/list`, [official docs](https://docs.sonarsource.com/sonarqube-cloud/appendices/web-api/)).
All endpoints used are marked `internal: false`.

| Action            | Method | Path                                          | Notes                                                                                       |
|-------------------|--------|-----------------------------------------------|---------------------------------------------------------------------------------------------|
| Create template   | POST   | `/api/permissions/create_template`            | `organization` required.                                                                    |
| Update template   | POST   | `/api/permissions/update_template`            | `id` required; rename is in-place.                                                          |
| Delete template   | POST   | `/api/permissions/delete_template`            | Either `templateId` or `templateName` required; provider always sends `templateId`.         |
| Search templates  | GET    | `/api/permissions/search_templates`           | `organization` required; no paging in the spec.                                             |
| Add group         | POST   | `/api/permissions/add_group_to_template`      | Idempotent (204); uses `groupName` (`groupId` was deprecated 2025-04-07).                   |
| Remove group      | POST   | `/api/permissions/remove_group_from_template` | Idempotent (204); uses `groupName` (as above).                                              |
| List group perms  | GET    | `/api/permissions/template_groups`            | Used by Read for drift detection. Absent from `/api/webservices/list` on Cloud but the route is functional and returns the documented shape — verified empirically. |

SonarSource is rolling out a Web API v2 that will "gradually replace the Web
API V1 as endpoints get deprecated and replaced." None of the v1 endpoints
above currently have a v2 replacement on SonarCloud, so the provider remains
on v1. Re-check `/api/webservices/list` periodically.
