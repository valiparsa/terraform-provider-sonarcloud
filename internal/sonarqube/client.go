// Package sonarqube provides a small HTTP client for the SonarCloud Web API.
//
// Authentication uses a bearer token. The base URL is typically https://sonarcloud.io
// (no trailing /api). Each resource call requires a SonarCloud organization key,
// which may be set per-call or fall back to the client's default organization.
package sonarqube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	defaultHTTPTimeout = 30 * time.Second
	defaultUserAgent   = "terraform-provider-sonarcloud"

	// maxErrorBodyBytes caps how much of an error response we read into memory.
	// SonarSource error envelopes are typically a few hundred bytes; 64 KiB is
	// a generous ceiling that bounds memory pressure under a misbehaving server
	// or accidental binary payload.
	maxErrorBodyBytes = 64 * 1024

	// maxRetryAfterDelay caps a server-provided Retry-After value so a
	// misconfigured CDN cannot stall a Terraform apply for hours.
	maxRetryAfterDelay = 10 * time.Minute
)

// defaultRetryDelays are applied between 429-retry attempts when the server
// does not return a Retry-After header. SonarSource's published guidance is to
// wait "several minutes" after hitting the rate limit. Three retries spaced
// 30 s / 60 s / 120 s is a compromise: short enough for a Terraform run to not
// stall indefinitely, long enough to actually clear a rate-limit window.
var defaultRetryDelays = []time.Duration{
	30 * time.Second,
	60 * time.Second,
	120 * time.Second,
}

// Client talks to the SonarCloud Web API.
type Client struct {
	BaseURL             string
	Token               string
	DefaultOrganization string
	HTTPClient          *http.Client

	// UserAgent is sent on every request. Empty falls back to defaultUserAgent.
	// Production builds set this to "terraform-provider-sonarcloud/<version>"
	// from the provider's version string.
	UserAgent string

	// RetryDelays controls 429 retry behavior. Each entry is the delay before
	// the next attempt. Empty slice disables retry. nil means use defaults.
	RetryDelays []time.Duration
}

// NewClient returns a Client with sensible defaults.
// baseURL should not include the /api suffix.
//
// The default HTTP client refuses to follow redirects that would expose the
// bearer Authorization header over an insecure scheme. Go's net/http strips
// Authorization on cross-host redirects but NOT on same-host https→http
// downgrades, so a hostile or misconfigured upstream could otherwise leak the
// token. We block any redirect target whose scheme is not https (loopback http
// is allowed for local proxies and tests, mirroring validateBaseURL).
func NewClient(baseURL, token, organization string) *Client {
	return &Client{
		BaseURL:             strings.TrimRight(baseURL, "/"),
		Token:               token,
		DefaultOrganization: organization,
		HTTPClient: &http.Client{
			Timeout:       defaultHTTPTimeout,
			CheckRedirect: refuseInsecureRedirect,
		},
		RetryDelays: defaultRetryDelays,
	}
}

// refuseInsecureRedirect returns an error from http.Client when a redirect
// target would carry the Authorization header over a non-https URL.
func refuseInsecureRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if req.URL.Scheme == "https" {
		return nil
	}
	if req.URL.Scheme == "http" && isLoopbackHost(req.URL.Hostname()) {
		return nil
	}
	return fmt.Errorf(
		"refusing redirect to %q: scheme %q would transmit the bearer token in cleartext",
		req.URL.Redacted(), req.URL.Scheme,
	)
}

func isLoopbackHost(host string) bool {
	switch host {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

func (c *Client) userAgent() string {
	if c.UserAgent != "" {
		return c.UserAgent
	}
	return defaultUserAgent
}

// orgFor returns the override when non-empty, otherwise the client default.
func (c *Client) orgFor(override string) string {
	if override != "" {
		return override
	}
	return c.DefaultOrganization
}

// NotFoundError is returned when a resource lookup yields nothing.
type NotFoundError struct {
	Resource string
	Key      string
}

func (e *NotFoundError) Error() string {
	return fmt.Sprintf("%s not found: %s", e.Resource, e.Key)
}

// APIError represents a non-2xx response from the SonarCloud API.
type APIError struct {
	StatusCode int
	Messages   []string
}

func (e *APIError) Error() string {
	if len(e.Messages) > 0 {
		return fmt.Sprintf("SonarCloud API error (HTTP %d): %s", e.StatusCode, strings.Join(e.Messages, "; "))
	}
	return fmt.Sprintf("SonarCloud API error (HTTP %d)", e.StatusCode)
}

// IsAPIErrorWithStatus reports whether err is an *APIError with the given status code.
func IsAPIErrorWithStatus(err error, status int) bool {
	if apiErr, ok := errors.AsType[*APIError](err); ok {
		return apiErr.StatusCode == status
	}
	return false
}

// ---- Permission templates ----------------------------------------------------

// PermissionTemplate mirrors the fields returned by SonarCloud's
// /api/permissions endpoints under the "permissionTemplate(s)" key.
type PermissionTemplate struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	Description       string `json:"description"`
	ProjectKeyPattern string `json:"projectKeyPattern"`
	CreatedAt         string `json:"createdAt"`
	UpdatedAt         string `json:"updatedAt"`
}

type permissionTemplateEnvelope struct {
	PermissionTemplate PermissionTemplate `json:"permissionTemplate"`
}

type searchTemplatesResponse struct {
	PermissionTemplates []PermissionTemplate `json:"permissionTemplates"`
}

// PermissionTemplateInput carries the fields accepted by create/update_template.
//
// Description and ProjectKeyPattern are pointers so callers can distinguish
// "do not send this field" (nil) from "send empty string" (pointer to ""):
//   - On create, a nil field means the server applies its default (empty).
//   - On update, a nil field means the server preserves the existing value;
//     an explicit empty-string pointer is the documented way to clear it.
//
// Organization, when empty, falls back to the client default.
type PermissionTemplateInput struct {
	Name              string
	Description       *string
	ProjectKeyPattern *string
	Organization      string
}

// CreatePermissionTemplate calls POST /api/permissions/create_template.
func (c *Client) CreatePermissionTemplate(ctx context.Context, in PermissionTemplateInput) (*PermissionTemplate, error) {
	org := c.orgFor(in.Organization)
	if org == "" {
		return nil, errors.New("organization is required to create a permission template")
	}
	params := url.Values{
		"name":         {in.Name},
		"organization": {org},
	}
	if in.Description != nil {
		params.Set("description", *in.Description)
	}
	if in.ProjectKeyPattern != nil {
		params.Set("projectKeyPattern", *in.ProjectKeyPattern)
	}

	var env permissionTemplateEnvelope
	if err := c.do(ctx, http.MethodPost, "/api/permissions/create_template", params, http.StatusOK, &env); err != nil {
		return nil, err
	}
	return &env.PermissionTemplate, nil
}

// UpdatePermissionTemplate calls POST /api/permissions/update_template.
// templateID is required. Fields are only sent when non-nil; nil values leave
// the existing server-side value untouched.
func (c *Client) UpdatePermissionTemplate(ctx context.Context, templateID string, in PermissionTemplateInput) (*PermissionTemplate, error) {
	if templateID == "" {
		return nil, errors.New("templateID is required to update a permission template")
	}
	params := url.Values{"id": {templateID}}
	if in.Name != "" {
		params.Set("name", in.Name)
	}
	if in.Description != nil {
		params.Set("description", *in.Description)
	}
	if in.ProjectKeyPattern != nil {
		params.Set("projectKeyPattern", *in.ProjectKeyPattern)
	}

	var env permissionTemplateEnvelope
	if err := c.do(ctx, http.MethodPost, "/api/permissions/update_template", params, http.StatusOK, &env); err != nil {
		return nil, err
	}
	return &env.PermissionTemplate, nil
}

// DeletePermissionTemplate calls POST /api/permissions/delete_template.
// A 404 is reported as *NotFoundError.
//
// Per the API contract, organization is optional when deleting by templateId
// (the id is globally unique). We pass it through when we have one as a
// belt-and-braces measure.
func (c *Client) DeletePermissionTemplate(ctx context.Context, templateID, organization string) error {
	if templateID == "" {
		return errors.New("templateID is required to delete a permission template")
	}
	params := url.Values{"templateId": {templateID}}
	if org := c.orgFor(organization); org != "" {
		params.Set("organization", org)
	}
	err := c.do(ctx, http.MethodPost, "/api/permissions/delete_template", params, http.StatusNoContent, nil)
	if IsAPIErrorWithStatus(err, http.StatusNotFound) {
		return &NotFoundError{Resource: "permission_template", Key: templateID}
	}
	return err
}

// GetPermissionTemplate looks up a template by id within the given organization.
// Returns *NotFoundError when no template matches.
//
// SonarCloud's /api/permissions/search_templates returns all templates for
// the organization in a single response (no paging in the published spec), so
// we scan client-side. The 'q' filter would search by name, not id.
func (c *Client) GetPermissionTemplate(ctx context.Context, templateID, organization string) (*PermissionTemplate, error) {
	org := c.orgFor(organization)
	if org == "" {
		return nil, errors.New("organization is required to look up a permission template")
	}
	params := url.Values{"organization": {org}}

	var body searchTemplatesResponse
	if err := c.do(ctx, http.MethodGet, "/api/permissions/search_templates", params, http.StatusOK, &body); err != nil {
		return nil, err
	}
	for i := range body.PermissionTemplates {
		if body.PermissionTemplates[i].ID == templateID {
			return &body.PermissionTemplates[i], nil
		}
	}
	return nil, &NotFoundError{Resource: "permission_template", Key: templateID}
}

// ---- Template group permissions ---------------------------------------------

// AddGroupToTemplate grants one permission to a group on a permission template.
// The SonarCloud API is idempotent: granting an already-present permission returns 204.
func (c *Client) AddGroupToTemplate(ctx context.Context, templateID, groupName, permission, organization string) error {
	org := c.orgFor(organization)
	if org == "" {
		return errors.New("organization is required to add a group to a template")
	}
	params := url.Values{
		"templateId":   {templateID},
		"groupName":    {groupName},
		"permission":   {permission},
		"organization": {org},
	}
	return c.do(ctx, http.MethodPost, "/api/permissions/add_group_to_template", params, http.StatusNoContent, nil)
}

// RemoveGroupFromTemplate revokes one permission from a group on a permission template.
// Idempotent like AddGroupToTemplate.
func (c *Client) RemoveGroupFromTemplate(ctx context.Context, templateID, groupName, permission, organization string) error {
	org := c.orgFor(organization)
	if org == "" {
		return errors.New("organization is required to remove a group from a template")
	}
	params := url.Values{
		"templateId":   {templateID},
		"groupName":    {groupName},
		"permission":   {permission},
		"organization": {org},
	}
	return c.do(ctx, http.MethodPost, "/api/permissions/remove_group_from_template", params, http.StatusNoContent, nil)
}

// templateGroupsResponse mirrors /api/permissions/template_groups. We only
// pull the fields the provider needs; the endpoint also returns id and
// description, which we ignore.
type templateGroupsResponse struct {
	Paging struct {
		PageIndex int `json:"pageIndex"`
		PageSize  int `json:"pageSize"`
		Total     int `json:"total"`
	} `json:"paging"`
	Groups []struct {
		Name        string   `json:"name"`
		Permissions []string `json:"permissions"`
	} `json:"groups"`
}

// GetTemplateGroupPermissions returns the permissions currently granted to the
// named group on the given permission template. An empty slice means the group
// has no permissions on the template — either because all were revoked
// out-of-band or because the group no longer matches an exact-name row in the
// response. Both cases must surface to Terraform as drift on the permissions
// set, not as a missing resource: the parent template's existence is checked
// separately by GetPermissionTemplate.
//
// The endpoint's `q` parameter is a substring filter, not an exact match, so
// the client iterates the response and matches by exact name. We request the
// maximum page size SonarCloud accepts on this endpoint (99 — the server
// rejects ps>=100 with HTTP 400) and do not paginate; a substring search for
// a full, uniquely-prefixed SonarQube group name returns at most a handful
// of rows.
func (c *Client) GetTemplateGroupPermissions(ctx context.Context, templateID, groupName, organization string) ([]string, error) {
	org := c.orgFor(organization)
	if org == "" {
		return nil, errors.New("organization is required to look up template group permissions")
	}
	if templateID == "" {
		return nil, errors.New("templateID is required to look up template group permissions")
	}
	if groupName == "" {
		return nil, errors.New("groupName is required to look up template group permissions")
	}
	params := url.Values{
		"organization": {org},
		"templateId":   {templateID},
		"q":            {groupName},
		"ps":           {"99"},
	}
	var body templateGroupsResponse
	if err := c.do(ctx, http.MethodGet, "/api/permissions/template_groups", params, http.StatusOK, &body); err != nil {
		return nil, err
	}
	for i := range body.Groups {
		if body.Groups[i].Name == groupName {
			perms := body.Groups[i].Permissions
			if perms == nil {
				perms = []string{}
			}
			return perms, nil
		}
	}
	return []string{}, nil
}

// DiffPermissions returns the permissions to add and remove to transition from
// current to desired. The output slices are deterministically ordered.
func DiffPermissions(current, desired []string) (toAdd, toRemove []string) {
	currentSet := make(map[string]struct{}, len(current))
	for _, p := range current {
		currentSet[p] = struct{}{}
	}
	desiredSet := make(map[string]struct{}, len(desired))
	for _, p := range desired {
		desiredSet[p] = struct{}{}
	}
	for _, p := range desired {
		if _, ok := currentSet[p]; !ok {
			toAdd = append(toAdd, p)
		}
	}
	for _, p := range current {
		if _, ok := desiredSet[p]; !ok {
			toRemove = append(toRemove, p)
		}
	}
	return toAdd, toRemove
}

// ---- User groups ------------------------------------------------------------

// Group mirrors the SonarCloud user-group shape returned by
// /api/user_groups/search and /api/user_groups/create.
//
// SonarCloud returns the group id as a JSON number. We unmarshal it into
// json.Number so callers receive a stable string regardless of whether the
// server returns "42" or 42, and so future SonarQube Server compatibility
// (UUID strings) does not require a struct change.
type Group struct {
	ID           json.Number `json:"id"`
	Name         string      `json:"name"`
	Description  string      `json:"description"`
	MembersCount int         `json:"membersCount"`
	Default      bool        `json:"default"`
	Organization string      `json:"organization"`
}

// GroupInput carries the fields accepted by user_groups/create and user_groups/update.
//
// Description is a pointer so callers can distinguish "do not send this field"
// (nil) from "send empty string" (pointer to ""), mirroring PermissionTemplateInput:
//   - On create, nil applies the server default (empty).
//   - On update, nil preserves the existing value; explicit empty-string clears it.
//
// Organization, when empty, falls back to the client default. The update
// endpoint does not take an organization parameter — ids are globally unique.
type GroupInput struct {
	Name         string
	Description  *string
	Organization string
}

type groupEnvelope struct {
	Group Group `json:"group"`
}

type searchGroupsResponse struct {
	Paging struct {
		PageIndex int `json:"pageIndex"`
		PageSize  int `json:"pageSize"`
		Total     int `json:"total"`
	} `json:"paging"`
	Groups []Group `json:"groups"`
}

// CreateGroup calls POST /api/user_groups/create.
// organization is required and falls back to the client default.
func (c *Client) CreateGroup(ctx context.Context, in GroupInput) (*Group, error) {
	org := c.orgFor(in.Organization)
	if org == "" {
		return nil, errors.New("organization is required to create a user group")
	}
	params := url.Values{
		"name":         {in.Name},
		"organization": {org},
	}
	if in.Description != nil {
		params.Set("description", *in.Description)
	}

	var env groupEnvelope
	if err := c.do(ctx, http.MethodPost, "/api/user_groups/create", params, http.StatusOK, &env); err != nil {
		return nil, err
	}
	return &env.Group, nil
}

// UpdateGroup calls POST /api/user_groups/update.
// groupID is required. Fields are only sent when non-nil/non-empty; sending
// "" via a non-nil Description pointer clears the description server-side.
//
// SonarCloud's update endpoint returns 204 No Content, so callers that
// need the updated record should call GetGroup afterwards.
func (c *Client) UpdateGroup(ctx context.Context, groupID string, in GroupInput) error {
	if groupID == "" {
		return errors.New("groupID is required to update a user group")
	}
	params := url.Values{"id": {groupID}}
	if in.Name != "" {
		params.Set("name", in.Name)
	}
	if in.Description != nil {
		params.Set("description", *in.Description)
	}
	return c.do(ctx, http.MethodPost, "/api/user_groups/update", params, http.StatusNoContent, nil)
}

// DeleteGroup calls POST /api/user_groups/delete by id.
// A 404 is reported as *NotFoundError.
func (c *Client) DeleteGroup(ctx context.Context, groupID string) error {
	if groupID == "" {
		return errors.New("groupID is required to delete a user group")
	}
	params := url.Values{"id": {groupID}}
	err := c.do(ctx, http.MethodPost, "/api/user_groups/delete", params, http.StatusNoContent, nil)
	if IsAPIErrorWithStatus(err, http.StatusNotFound) {
		return &NotFoundError{Resource: "user_group", Key: groupID}
	}
	return err
}

// GetGroup looks up a group by exact name within the organization. Returns
// *NotFoundError when no group matches.
//
// /api/user_groups/search treats `q` as a substring filter, so we still
// compare names client-side and walk pages until we find the row or exhaust
// the result set. The max page size on SonarCloud is 500.
func (c *Client) GetGroup(ctx context.Context, name, organization string) (*Group, error) {
	org := c.orgFor(organization)
	if org == "" {
		return nil, errors.New("organization is required to look up a user group")
	}
	const pageSize = 500
	for page := 1; ; page++ {
		params := url.Values{
			"organization": {org},
			"q":            {name},
			"ps":           {strconv.Itoa(pageSize)},
			"p":            {strconv.Itoa(page)},
		}
		var body searchGroupsResponse
		if err := c.do(ctx, http.MethodGet, "/api/user_groups/search", params, http.StatusOK, &body); err != nil {
			return nil, err
		}
		for i := range body.Groups {
			if body.Groups[i].Name == name {
				return &body.Groups[i], nil
			}
		}
		if len(body.Groups) == 0 || page*pageSize >= body.Paging.Total {
			return nil, &NotFoundError{Resource: "user_group", Key: name}
		}
	}
}

// ---- HTTP plumbing ----------------------------------------------------------

// do executes a request and decodes the response into out (if non-nil and the
// status matches wantStatus). A non-2xx response is returned as *APIError.
//
// 429 responses are retried with delays from c.RetryDelays. When the server
// includes a Retry-After header, that value is preferred over the configured
// delay (capped at maxRetryAfterDelay so a hostile CDN cannot stall apply).
func (c *Client) do(ctx context.Context, method, path string, params url.Values, wantStatus int, out any) error {
	delays := c.RetryDelays
	for attempt := 0; ; attempt++ {
		resp, err := c.doOnce(ctx, method, path, params)
		if err != nil {
			return err
		}
		if resp.StatusCode == http.StatusTooManyRequests && attempt < len(delays) {
			delay := delays[attempt]
			if hinted, ok := parseRetryAfter(resp.Header.Get("Retry-After")); ok {
				if hinted > maxRetryAfterDelay {
					hinted = maxRetryAfterDelay
				}
				delay = hinted
			}
			drainAndClose(resp)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
			continue
		}

		defer drainAndClose(resp)
		if resp.StatusCode != wantStatus {
			return parseAPIError(resp)
		}
		if out == nil || resp.StatusCode == http.StatusNoContent {
			return nil
		}
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return fmt.Errorf("decoding response for %s %s: %w", method, path, err)
		}
		return nil
	}
}

// parseRetryAfter decodes the value of a Retry-After response header per
// RFC 9110 §10.2.3: either delta-seconds or an HTTP-date. A non-positive or
// unparseable value yields ok=false so the caller falls back to its default.
func parseRetryAfter(value string) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	if secs, err := strconv.Atoi(value); err == nil {
		if secs <= 0 {
			return 0, false
		}
		return time.Duration(secs) * time.Second, true
	}
	if when, err := http.ParseTime(value); err == nil {
		if d := time.Until(when); d > 0 {
			return d, true
		}
	}
	return 0, false
}

// doOnce builds and sends a single request without retry logic.
func (c *Client) doOnce(ctx context.Context, method, path string, params url.Values) (*http.Response, error) {
	var (
		req *http.Request
		err error
	)
	switch method {
	case http.MethodGet:
		reqURL := c.BaseURL + path
		if len(params) > 0 {
			reqURL += "?" + params.Encode()
		}
		req, err = http.NewRequestWithContext(ctx, method, reqURL, nil)
	default:
		req, err = http.NewRequestWithContext(ctx, method, c.BaseURL+path, strings.NewReader(params.Encode()))
		if err == nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	}
	if err != nil {
		return nil, fmt.Errorf("building request for %s %s: %w", method, path, err)
	}

	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent())

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("calling %s %s: %w", method, path, err)
	}
	return resp, nil
}

// drainAndClose reads and discards the response body so the underlying
// connection can be reused, then closes it.
func drainAndClose(resp *http.Response) {
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
}

// parseAPIError reads an error envelope of the form {"errors":[{"msg":"..."}]}
// and falls back to a status-only error when the body is missing or unparseable.
// The body read is bounded by maxErrorBodyBytes to avoid memory exhaustion from
// a misbehaving server.
func parseAPIError(resp *http.Response) error {
	apiErr := &APIError{StatusCode: resp.StatusCode}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
	if readErr != nil || len(body) == 0 {
		return apiErr
	}
	var envelope struct {
		Errors []struct {
			Msg string `json:"msg"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(body, &envelope); err == nil && len(envelope.Errors) > 0 {
		apiErr.Messages = make([]string, len(envelope.Errors))
		for i, e := range envelope.Errors {
			apiErr.Messages[i] = e.Msg
		}
	}
	return apiErr
}
