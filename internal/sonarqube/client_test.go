package sonarqube

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// stubServer wires httptest.Server with a small router so each test can declare
// the expected method/path/handler without repeating boilerplate.
type stubServer struct {
	t       *testing.T
	mux     *http.ServeMux
	server  *httptest.Server
	calls   map[string]int
	authHdr string
}

func newStub(t *testing.T) *stubServer {
	t.Helper()
	s := &stubServer{t: t, mux: http.NewServeMux(), calls: map[string]int{}}
	s.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.authHdr = r.Header.Get("Authorization")
		s.calls[r.Method+" "+r.URL.Path]++
		s.mux.ServeHTTP(w, r)
	}))
	t.Cleanup(s.server.Close)
	return s
}

func (s *stubServer) handle(method, path string, h func(w http.ResponseWriter, r *http.Request)) {
	s.mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != method {
			s.t.Fatalf("expected %s on %s, got %s", method, path, r.Method)
		}
		h(w, r)
	})
}

func (s *stubServer) client() *Client {
	return &Client{
		BaseURL:             s.server.URL,
		Token:               "test-token",
		DefaultOrganization: "test-org",
		HTTPClient:          s.server.Client(),
		// Empty retry delays — tests that exercise retry override this.
	}
}

func mustForm(t *testing.T, r *http.Request) {
	t.Helper()
	if err := r.ParseForm(); err != nil {
		t.Fatalf("parsing form: %v", err)
	}
}

// ---- Permission templates ---------------------------------------------------

func TestCreatePermissionTemplate(t *testing.T) {
	s := newStub(t)
	s.handle(http.MethodPost, "/api/permissions/create_template", func(w http.ResponseWriter, r *http.Request) {
		mustForm(t, r)
		if got, want := r.Form.Get("name"), "Finance"; got != want {
			t.Errorf("name = %q, want %q", got, want)
		}
		if got, want := r.Form.Get("organization"), "test-org"; got != want {
			t.Errorf("organization = %q, want %q", got, want)
		}
		if got, want := r.Form.Get("description"), "Permissions for finance projects"; got != want {
			t.Errorf("description = %q, want %q", got, want)
		}
		if got, want := r.Form.Get("projectKeyPattern"), `.*\.finance\..*`; got != want {
			t.Errorf("projectKeyPattern = %q, want %q", got, want)
		}
		if got, want := r.Header.Get("Content-Type"), "application/x-www-form-urlencoded"; got != want {
			t.Errorf("content-type = %q, want %q", got, want)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
            "permissionTemplate": {
                "id": "abc-123",
                "name": "Finance",
                "description": "Permissions for finance projects",
                "projectKeyPattern": ".*\\.finance\\..*",
                "createdAt": "2024-01-01T00:00:00+0000",
                "updatedAt": "2024-01-01T00:00:00+0000"
            }
        }`))
	})

	tpl, err := s.client().CreatePermissionTemplate(context.Background(), PermissionTemplateInput{
		Name:              "Finance",
		Description:       new("Permissions for finance projects"),
		ProjectKeyPattern: new(`.*\.finance\..*`),
	})
	if err != nil {
		t.Fatalf("CreatePermissionTemplate: %v", err)
	}
	if tpl.ID != "abc-123" {
		t.Errorf("id = %q, want abc-123", tpl.ID)
	}
	if s.authHdr != "Bearer test-token" {
		t.Errorf("auth header = %q, want Bearer test-token", s.authHdr)
	}
}

func TestCreatePermissionTemplate_OrganizationOverride(t *testing.T) {
	s := newStub(t)
	s.handle(http.MethodPost, "/api/permissions/create_template", func(w http.ResponseWriter, r *http.Request) {
		mustForm(t, r)
		if got, want := r.Form.Get("organization"), "other-org"; got != want {
			t.Errorf("organization = %q, want %q", got, want)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"permissionTemplate":{"id":"x","name":"n"}}`))
	})

	_, err := s.client().CreatePermissionTemplate(context.Background(), PermissionTemplateInput{
		Name:         "n",
		Organization: "other-org",
	})
	if err != nil {
		t.Fatalf("CreatePermissionTemplate: %v", err)
	}
}

func TestCreatePermissionTemplate_OrganizationMissing(t *testing.T) {
	c := &Client{BaseURL: "http://localhost", Token: "t"}
	_, err := c.CreatePermissionTemplate(context.Background(), PermissionTemplateInput{Name: "n"})
	if err == nil || !strings.Contains(err.Error(), "organization") {
		t.Fatalf("expected organization-required error, got %v", err)
	}
}

func TestUpdatePermissionTemplate_OmitsNilFields(t *testing.T) {
	s := newStub(t)
	s.handle(http.MethodPost, "/api/permissions/update_template", func(w http.ResponseWriter, r *http.Request) {
		mustForm(t, r)
		if got := r.Form.Get("id"); got != "abc-123" {
			t.Errorf("id = %q, want abc-123", got)
		}
		// nil pointer => key is absent so the server preserves the existing value
		if _, ok := r.Form["description"]; ok {
			t.Error("description must NOT be sent when input pointer is nil")
		}
		if _, ok := r.Form["projectKeyPattern"]; ok {
			t.Error("projectKeyPattern must NOT be sent when input pointer is nil")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"permissionTemplate":{"id":"abc-123","name":"n"}}`))
	})

	_, err := s.client().UpdatePermissionTemplate(context.Background(), "abc-123", PermissionTemplateInput{
		Name: "n",
	})
	if err != nil {
		t.Fatalf("UpdatePermissionTemplate: %v", err)
	}
}

func TestUpdatePermissionTemplate_SendsEmptyPointersToClear(t *testing.T) {
	s := newStub(t)
	s.handle(http.MethodPost, "/api/permissions/update_template", func(w http.ResponseWriter, r *http.Request) {
		mustForm(t, r)
		// explicit empty-string pointer => key present with empty value (clear semantics)
		if _, ok := r.Form["description"]; !ok {
			t.Error("description must be present when input pointer is *empty*")
		}
		if got := r.Form.Get("description"); got != "" {
			t.Errorf("description = %q, want empty", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"permissionTemplate":{"id":"abc-123","name":"n","description":""}}`))
	})

	_, err := s.client().UpdatePermissionTemplate(context.Background(), "abc-123", PermissionTemplateInput{
		Name:        "n",
		Description: new(""),
	})
	if err != nil {
		t.Fatalf("UpdatePermissionTemplate: %v", err)
	}
}

func TestUpdatePermissionTemplate_RequiresID(t *testing.T) {
	c := &Client{BaseURL: "http://localhost", Token: "t"}
	_, err := c.UpdatePermissionTemplate(context.Background(), "", PermissionTemplateInput{Name: "n"})
	if err == nil || !strings.Contains(err.Error(), "templateID is required") {
		t.Fatalf("expected templateID-required error, got %v", err)
	}
}

func TestDeletePermissionTemplate(t *testing.T) {
	s := newStub(t)
	s.handle(http.MethodPost, "/api/permissions/delete_template", func(w http.ResponseWriter, r *http.Request) {
		mustForm(t, r)
		if got, want := r.Form.Get("templateId"), "abc-123"; got != want {
			t.Errorf("templateId = %q, want %q", got, want)
		}
		if got, want := r.Form.Get("organization"), "test-org"; got != want {
			t.Errorf("organization = %q, want %q", got, want)
		}
		w.WriteHeader(http.StatusNoContent)
	})

	if err := s.client().DeletePermissionTemplate(context.Background(), "abc-123", ""); err != nil {
		t.Fatalf("DeletePermissionTemplate: %v", err)
	}
}

func TestDeletePermissionTemplate_NotFound(t *testing.T) {
	s := newStub(t)
	s.handle(http.MethodPost, "/api/permissions/delete_template", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"errors":[{"msg":"Permission template not found"}]}`))
	})

	err := s.client().DeletePermissionTemplate(context.Background(), "abc-123", "")
	var notFound *NotFoundError
	if !errors.As(err, &notFound) {
		t.Fatalf("expected *NotFoundError, got %v", err)
	}
}

func TestGetPermissionTemplate_Found(t *testing.T) {
	s := newStub(t)
	s.handle(http.MethodGet, "/api/permissions/search_templates", func(w http.ResponseWriter, r *http.Request) {
		if got, want := r.URL.Query().Get("organization"), "test-org"; got != want {
			t.Errorf("organization = %q, want %q", got, want)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"permissionTemplates":[
            {"id":"other","name":"Other"},
            {"id":"abc-123","name":"Finance","description":"d","projectKeyPattern":"p"}
        ]}`))
	})

	tpl, err := s.client().GetPermissionTemplate(context.Background(), "abc-123", "")
	if err != nil {
		t.Fatalf("GetPermissionTemplate: %v", err)
	}
	if tpl.Name != "Finance" {
		t.Errorf("name = %q, want Finance", tpl.Name)
	}
}

func TestGetPermissionTemplate_NotFound(t *testing.T) {
	s := newStub(t)
	s.handle(http.MethodGet, "/api/permissions/search_templates", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"permissionTemplates":[]}`))
	})

	_, err := s.client().GetPermissionTemplate(context.Background(), "abc-123", "")
	var notFound *NotFoundError
	if !errors.As(err, &notFound) {
		t.Fatalf("expected *NotFoundError, got %v", err)
	}
}

// ---- Group permissions ------------------------------------------------------

func TestAddGroupToTemplate(t *testing.T) {
	s := newStub(t)
	s.handle(http.MethodPost, "/api/permissions/add_group_to_template", func(w http.ResponseWriter, r *http.Request) {
		mustForm(t, r)
		want := map[string]string{
			"templateId":   "abc-123",
			"groupName":    "developers",
			"permission":   "admin",
			"organization": "test-org",
		}
		for k, v := range want {
			if got := r.Form.Get(k); got != v {
				t.Errorf("form[%s] = %q, want %q", k, got, v)
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})

	err := s.client().AddGroupToTemplate(context.Background(), "abc-123", "developers", "admin", "")
	if err != nil {
		t.Fatalf("AddGroupToTemplate: %v", err)
	}
}

func TestAddGroupToTemplate_APIError(t *testing.T) {
	s := newStub(t)
	s.handle(http.MethodPost, "/api/permissions/add_group_to_template", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errors":[{"msg":"Permission 'foo' is invalid"}]}`))
	})

	err := s.client().AddGroupToTemplate(context.Background(), "abc-123", "developers", "foo", "")
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected *APIError, got %v", err)
	}
	if apiErr.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", apiErr.StatusCode)
	}
	if len(apiErr.Messages) != 1 || apiErr.Messages[0] != "Permission 'foo' is invalid" {
		t.Errorf("messages = %v, want one message", apiErr.Messages)
	}
}

// ---- GetTemplateGroupPermissions -------------------------------------------

func TestGetTemplateGroupPermissions_ExactMatchAmongSubstrings(t *testing.T) {
	// SonarCloud treats `q` as a substring filter on the group name, so
	// the response can include extra rows. The client must lock onto the
	// exact-name row, not the first substring match.
	s := newStub(t)
	s.handle(http.MethodGet, "/api/permissions/template_groups", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if got, want := q.Get("organization"), "test-org"; got != want {
			t.Errorf("organization = %q, want %q", got, want)
		}
		if got, want := q.Get("templateId"), "tpl-1"; got != want {
			t.Errorf("templateId = %q, want %q", got, want)
		}
		if got, want := q.Get("q"), "owners"; got != want {
			t.Errorf("q = %q, want %q", got, want)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"paging":{"pageIndex":1,"pageSize":99,"total":2},"groups":[
            {"name":"sub-owners-foo","permissions":["admin"]},
            {"name":"owners","permissions":["admin","user","scan"]}
        ]}`))
	})

	perms, err := s.client().GetTemplateGroupPermissions(context.Background(), "tpl-1", "owners", "")
	if err != nil {
		t.Fatalf("GetTemplateGroupPermissions: %v", err)
	}
	sort.Strings(perms)
	want := []string{"admin", "scan", "user"}
	if !reflect.DeepEqual(perms, want) {
		t.Errorf("perms = %v, want %v", perms, want)
	}
}

// TestGetTemplateGroupPermissions_GroupListedWithEmptyPermissions is the exact
// shape that produced an observed production drift incident: the server
// returned
//
//	{ "name": "my-group", "permissions": [] }
//
// for the group, while Terraform state still claimed six permissions. The
// client must surface the empty list verbatim so Read can push the divergence
// into state.
func TestGetTemplateGroupPermissions_GroupListedWithEmptyPermissions(t *testing.T) {
	s := newStub(t)
	s.handle(http.MethodGet, "/api/permissions/template_groups", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"paging":{"pageIndex":1,"pageSize":99,"total":1},"groups":[
            {"name":"my-group","permissions":[]}
        ]}`))
	})

	perms, err := s.client().GetTemplateGroupPermissions(context.Background(), "tpl-1", "my-group", "")
	if err != nil {
		t.Fatalf("GetTemplateGroupPermissions: %v", err)
	}
	if perms == nil {
		t.Fatal("perms must be a non-nil empty slice so callers can distinguish 'looked up' from 'unknown'")
	}
	if len(perms) != 0 {
		t.Errorf("perms = %v, want empty", perms)
	}
}

func TestGetTemplateGroupPermissions_NoMatchReturnsEmpty(t *testing.T) {
	// Caller must read this as "group has no permissions on this template",
	// which subsumes both "group not on template" and "group does not exist".
	// We do NOT return NotFoundError — the parent template's existence check
	// is what drives state removal.
	s := newStub(t)
	s.handle(http.MethodGet, "/api/permissions/template_groups", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"paging":{"pageIndex":1,"pageSize":99,"total":0},"groups":[]}`))
	})

	perms, err := s.client().GetTemplateGroupPermissions(context.Background(), "tpl-1", "missing", "")
	if err != nil {
		t.Fatalf("GetTemplateGroupPermissions: %v", err)
	}
	if len(perms) != 0 {
		t.Errorf("perms = %v, want empty", perms)
	}
}

func TestGetTemplateGroupPermissions_IgnoresSubstringOnlyMatches(t *testing.T) {
	// Belt to TestGetTemplateGroupPermissions_ExactMatchAmongSubstrings's
	// braces: when *only* substring matches come back, the client returns
	// empty rather than leaking another group's permissions into state.
	s := newStub(t)
	s.handle(http.MethodGet, "/api/permissions/template_groups", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"paging":{"pageIndex":1,"pageSize":99,"total":1},"groups":[
            {"name":"sub-owners-foo","permissions":["admin"]}
        ]}`))
	})

	perms, err := s.client().GetTemplateGroupPermissions(context.Background(), "tpl-1", "owners", "")
	if err != nil {
		t.Fatalf("GetTemplateGroupPermissions: %v", err)
	}
	if len(perms) != 0 {
		t.Errorf("perms = %v, want empty (substring-only matches must not be returned)", perms)
	}
}

func TestGetTemplateGroupPermissions_OrganizationRequired(t *testing.T) {
	c := &Client{BaseURL: "http://localhost", Token: "t"}
	_, err := c.GetTemplateGroupPermissions(context.Background(), "tpl", "g", "")
	if err == nil || !strings.Contains(err.Error(), "organization") {
		t.Fatalf("expected organization-required error, got %v", err)
	}
}

func TestGetTemplateGroupPermissions_TemplateIDRequired(t *testing.T) {
	c := &Client{BaseURL: "http://localhost", Token: "t", DefaultOrganization: "o"}
	_, err := c.GetTemplateGroupPermissions(context.Background(), "", "g", "")
	if err == nil || !strings.Contains(err.Error(), "templateID") {
		t.Fatalf("expected templateID-required error, got %v", err)
	}
}

func TestGetTemplateGroupPermissions_GroupNameRequired(t *testing.T) {
	c := &Client{BaseURL: "http://localhost", Token: "t", DefaultOrganization: "o"}
	_, err := c.GetTemplateGroupPermissions(context.Background(), "tpl", "", "")
	if err == nil || !strings.Contains(err.Error(), "groupName") {
		t.Fatalf("expected groupName-required error, got %v", err)
	}
}

func TestGetTemplateGroupPermissions_PropagatesAPIError(t *testing.T) {
	s := newStub(t)
	s.handle(http.MethodGet, "/api/permissions/template_groups", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"errors":[{"msg":"boom"}]}`))
	})
	_, err := s.client().GetTemplateGroupPermissions(context.Background(), "tpl-1", "owners", "")
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected *APIError, got %v", err)
	}
	if apiErr.StatusCode != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", apiErr.StatusCode)
	}
}

func TestRemoveGroupFromTemplate(t *testing.T) {
	s := newStub(t)
	s.handle(http.MethodPost, "/api/permissions/remove_group_from_template", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	if err := s.client().RemoveGroupFromTemplate(context.Background(), "abc-123", "developers", "admin", ""); err != nil {
		t.Fatalf("RemoveGroupFromTemplate: %v", err)
	}
}

// ---- HTTP plumbing ----------------------------------------------------------

func TestDo_DrainsBodyOnSuccess(t *testing.T) {
	// We can't easily inspect connection reuse, but we can verify the response
	// body is fully consumed by checking the server saw exactly one request.
	s := newStub(t)
	s.handle(http.MethodGet, "/api/permissions/search_templates", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"permissionTemplates":[{"id":"x","name":"X"}]}`)
	})

	c := s.client()
	if _, err := c.GetPermissionTemplate(context.Background(), "x", ""); err != nil {
		t.Fatalf("GetPermissionTemplate: %v", err)
	}
	if got := s.calls["GET /api/permissions/search_templates"]; got != 1 {
		t.Errorf("call count = %d, want 1", got)
	}
}

func TestDo_NetworkError(t *testing.T) {
	c := &Client{BaseURL: "http://127.0.0.1:1", Token: "t", DefaultOrganization: "o", HTTPClient: &http.Client{}}
	_, err := c.CreatePermissionTemplate(context.Background(), PermissionTemplateInput{Name: "x"})
	if err == nil {
		t.Fatal("expected network error, got nil")
	}
}

func TestDo_ContextCancellation(t *testing.T) {
	s := newStub(t)
	s.handle(http.MethodPost, "/api/permissions/create_template", func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := s.client().CreatePermissionTemplate(ctx, PermissionTemplateInput{Name: "x"})
	if err == nil {
		t.Fatal("expected context cancellation error")
	}
}

// ---- DiffPermissions --------------------------------------------------------

func TestDiffPermissions(t *testing.T) {
	cases := []struct {
		name             string
		current, desired []string
		wantAdd, wantRem []string
	}{
		{"identical", []string{"a", "b"}, []string{"a", "b"}, nil, nil},
		{"add one", []string{"a"}, []string{"a", "b"}, []string{"b"}, nil},
		{"remove one", []string{"a", "b"}, []string{"a"}, nil, []string{"b"}},
		{"replace", []string{"a"}, []string{"b"}, []string{"b"}, []string{"a"}},
		{"empty current", nil, []string{"a"}, []string{"a"}, nil},
		{"empty desired", []string{"a"}, nil, nil, []string{"a"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotAdd, gotRem := DiffPermissions(tc.current, tc.desired)
			sort.Strings(gotAdd)
			sort.Strings(gotRem)
			sort.Strings(tc.wantAdd)
			sort.Strings(tc.wantRem)
			if !reflect.DeepEqual(gotAdd, tc.wantAdd) {
				t.Errorf("add = %v, want %v", gotAdd, tc.wantAdd)
			}
			if !reflect.DeepEqual(gotRem, tc.wantRem) {
				t.Errorf("remove = %v, want %v", gotRem, tc.wantRem)
			}
		})
	}
}

// ---- IsAPIErrorWithStatus ---------------------------------------------------

func TestIsAPIErrorWithStatus(t *testing.T) {
	apiErr := &APIError{StatusCode: 404}
	if !IsAPIErrorWithStatus(apiErr, 404) {
		t.Error("expected match for 404")
	}
	if IsAPIErrorWithStatus(apiErr, 500) {
		t.Error("unexpected match for 500")
	}
	if IsAPIErrorWithStatus(errors.New("other"), 404) {
		t.Error("unexpected match for non-APIError")
	}
}

func TestParseAPIError_NoBody(t *testing.T) {
	s := newStub(t)
	s.handle(http.MethodPost, "/api/permissions/create_template", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})

	_, err := s.client().CreatePermissionTemplate(context.Background(), PermissionTemplateInput{Name: "x"})
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected *APIError, got %v", err)
	}
	if apiErr.StatusCode != 500 || len(apiErr.Messages) != 0 {
		t.Errorf("got %+v, want status 500 with no messages", apiErr)
	}
}

// ---- Bounded error body ------------------------------------------------------

func TestParseAPIError_BoundedBody(t *testing.T) {
	// Server returns a body well above maxErrorBodyBytes; parser must not blow
	// up and must surface an *APIError without the unmarshalled messages slice
	// (the truncated body is no longer valid JSON).
	s := newStub(t)
	s.handle(http.MethodPost, "/api/permissions/create_template", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusInternalServerError)
		buf := make([]byte, 1024)
		for i := range buf {
			buf[i] = 'x'
		}
		// Write ~10x the cap to confirm truncation kicks in.
		for i := 0; i < maxErrorBodyBytes*10/len(buf)+1; i++ {
			_, _ = w.Write(buf)
		}
	})

	_, err := s.client().CreatePermissionTemplate(context.Background(), PermissionTemplateInput{Name: "x"})
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected *APIError, got %v", err)
	}
	if apiErr.StatusCode != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", apiErr.StatusCode)
	}
	if len(apiErr.Messages) != 0 {
		t.Errorf("messages should be empty for non-JSON body, got %v", apiErr.Messages)
	}
}

// ---- User-Agent honored -----------------------------------------------------

func TestRequest_SendsConfiguredUserAgent(t *testing.T) {
	s := newStub(t)
	var seenUA string
	s.handle(http.MethodGet, "/api/permissions/search_templates", func(w http.ResponseWriter, r *http.Request) {
		seenUA = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"permissionTemplates":[]}`))
	})

	c := s.client()
	c.UserAgent = "terraform-provider-sonarcloud/9.9.9"
	_, _ = c.GetPermissionTemplate(context.Background(), "absent", "")
	if seenUA != "terraform-provider-sonarcloud/9.9.9" {
		t.Errorf("User-Agent = %q, want terraform-provider-sonarcloud/9.9.9", seenUA)
	}
}

func TestRequest_FallsBackToDefaultUserAgent(t *testing.T) {
	s := newStub(t)
	var seenUA string
	s.handle(http.MethodGet, "/api/permissions/search_templates", func(w http.ResponseWriter, r *http.Request) {
		seenUA = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"permissionTemplates":[]}`))
	})

	// Client without UserAgent set — should use the package default.
	_, _ = s.client().GetPermissionTemplate(context.Background(), "absent", "")
	if seenUA != defaultUserAgent {
		t.Errorf("User-Agent = %q, want %q", seenUA, defaultUserAgent)
	}
}

// ---- 429 retry --------------------------------------------------------------

func TestDo_RetriesOn429AndSucceeds(t *testing.T) {
	s := newStub(t)
	var calls atomic.Int32
	s.handle(http.MethodPost, "/api/permissions/create_template", func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n < 3 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"errors":[{"msg":"rate limit"}]}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"permissionTemplate":{"id":"abc","name":"n"}}`))
	})

	c := s.client()
	c.RetryDelays = []time.Duration{1 * time.Millisecond, 1 * time.Millisecond}

	tpl, err := c.CreatePermissionTemplate(context.Background(), PermissionTemplateInput{Name: "n"})
	if err != nil {
		t.Fatalf("expected success after retry, got %v", err)
	}
	if tpl.ID != "abc" {
		t.Errorf("id = %q, want abc", tpl.ID)
	}
	if got := calls.Load(); got != 3 {
		t.Errorf("server call count = %d, want 3 (2 rate-limited + 1 success)", got)
	}
}

func TestDo_429ExhaustsRetriesAndReturnsAPIError(t *testing.T) {
	s := newStub(t)
	var calls atomic.Int32
	s.handle(http.MethodPost, "/api/permissions/create_template", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
	})

	c := s.client()
	c.RetryDelays = []time.Duration{1 * time.Millisecond}

	_, err := c.CreatePermissionTemplate(context.Background(), PermissionTemplateInput{Name: "n"})
	if !IsAPIErrorWithStatus(err, http.StatusTooManyRequests) {
		t.Fatalf("expected 429 APIError, got %v", err)
	}
	if got := calls.Load(); got != 2 {
		t.Errorf("server call count = %d, want 2 (initial + 1 retry)", got)
	}
}

func TestDo_429RespectsContextCancellation(t *testing.T) {
	s := newStub(t)
	s.handle(http.MethodPost, "/api/permissions/create_template", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	})

	c := s.client()
	// Long retry delay; we'll cancel before it fires.
	c.RetryDelays = []time.Duration{1 * time.Hour}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(10 * time.Millisecond)
		cancel()
	}()
	_, err := c.CreatePermissionTemplate(ctx, PermissionTemplateInput{Name: "n"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

// ---- Delete without organization --------------------------------------------

func TestDeletePermissionTemplate_OrgOptional(t *testing.T) {
	s := newStub(t)
	s.handle(http.MethodPost, "/api/permissions/delete_template", func(w http.ResponseWriter, r *http.Request) {
		mustForm(t, r)
		if got := r.Form.Get("templateId"); got != "abc-123" {
			t.Errorf("templateId = %q, want abc-123", got)
		}
		if _, ok := r.Form["organization"]; ok {
			t.Errorf("organization should be absent when not configured, got %q", r.Form.Get("organization"))
		}
		w.WriteHeader(http.StatusNoContent)
	})

	// Client with no DefaultOrganization, call passes no override either.
	c := &Client{
		BaseURL:    s.server.URL,
		Token:      "t",
		HTTPClient: s.server.Client(),
	}
	if err := c.DeletePermissionTemplate(context.Background(), "abc-123", ""); err != nil {
		t.Fatalf("DeletePermissionTemplate: %v", err)
	}
}

func TestDeletePermissionTemplate_RequiresTemplateID(t *testing.T) {
	c := &Client{BaseURL: "http://localhost", Token: "t"}
	err := c.DeletePermissionTemplate(context.Background(), "", "")
	if err == nil || !strings.Contains(err.Error(), "templateID is required") {
		t.Fatalf("expected templateID-required error, got %v", err)
	}
}

// ---- NewClient defaults -----------------------------------------------------

func TestNewClient_DefaultsAndTrimsTrailingSlash(t *testing.T) {
	c := NewClient("https://sonarcloud.io/", "tok", "org")
	if c.BaseURL != "https://sonarcloud.io" {
		t.Errorf("BaseURL = %q, want trailing slash trimmed", c.BaseURL)
	}
	if c.HTTPClient == nil {
		t.Error("HTTPClient should be non-nil")
	}
	if c.HTTPClient.Timeout != defaultHTTPTimeout {
		t.Errorf("HTTPClient.Timeout = %v, want %v", c.HTTPClient.Timeout, defaultHTTPTimeout)
	}
	if len(c.RetryDelays) == 0 {
		t.Error("RetryDelays should be populated by default")
	}
	if c.DefaultOrganization != "org" {
		t.Errorf("DefaultOrganization = %q, want org", c.DefaultOrganization)
	}
}

// ---- Retry-After honored ----------------------------------------------------

func TestDo_429HonorsRetryAfterSeconds(t *testing.T) {
	s := newStub(t)
	var calls atomic.Int32
	s.handle(http.MethodPost, "/api/permissions/create_template", func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			// 1-second hint, capped further by our test override below.
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"permissionTemplate":{"id":"x","name":"n"}}`))
	})

	c := s.client()
	// Configured retry is 1 hour, but Retry-After should preempt it.
	c.RetryDelays = []time.Duration{1 * time.Hour}

	start := time.Now()
	_, err := c.CreatePermissionTemplate(context.Background(), PermissionTemplateInput{Name: "n"})
	if err != nil {
		t.Fatalf("expected success, got %v", err)
	}
	if elapsed := time.Since(start); elapsed >= 30*time.Second {
		t.Errorf("expected Retry-After (~1s) to win over RetryDelays (1h), waited %v", elapsed)
	}
}

func TestDo_429IgnoresMalformedRetryAfter(t *testing.T) {
	s := newStub(t)
	var calls atomic.Int32
	s.handle(http.MethodPost, "/api/permissions/create_template", func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "not-a-number")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"permissionTemplate":{"id":"x","name":"n"}}`))
	})

	c := s.client()
	c.RetryDelays = []time.Duration{1 * time.Millisecond}

	if _, err := c.CreatePermissionTemplate(context.Background(), PermissionTemplateInput{Name: "n"}); err != nil {
		t.Fatalf("expected success, got %v", err)
	}
}

func TestParseRetryAfter(t *testing.T) {
	t.Run("seconds", func(t *testing.T) {
		d, ok := parseRetryAfter("42")
		if !ok || d != 42*time.Second {
			t.Errorf("got (%v,%v), want (42s,true)", d, ok)
		}
	})
	t.Run("zero rejected", func(t *testing.T) {
		if _, ok := parseRetryAfter("0"); ok {
			t.Error("expected ok=false for zero seconds")
		}
	})
	t.Run("negative rejected", func(t *testing.T) {
		if _, ok := parseRetryAfter("-5"); ok {
			t.Error("expected ok=false for negative seconds")
		}
	})
	t.Run("empty rejected", func(t *testing.T) {
		if _, ok := parseRetryAfter(""); ok {
			t.Error("expected ok=false for empty")
		}
	})
	t.Run("malformed rejected", func(t *testing.T) {
		if _, ok := parseRetryAfter("soon"); ok {
			t.Error("expected ok=false for malformed value")
		}
	})
	t.Run("http-date in future accepted", func(t *testing.T) {
		future := time.Now().UTC().Add(10 * time.Second).Format(http.TimeFormat)
		d, ok := parseRetryAfter(future)
		if !ok || d <= 0 || d > 11*time.Second {
			t.Errorf("got (%v,%v), want positive ~10s", d, ok)
		}
	})
	t.Run("http-date in past rejected", func(t *testing.T) {
		past := time.Now().UTC().Add(-10 * time.Second).Format(http.TimeFormat)
		if _, ok := parseRetryAfter(past); ok {
			t.Error("expected ok=false for past date")
		}
	})
}

func TestDo_429RetryAfterCapped(t *testing.T) {
	s := newStub(t)
	s.handle(http.MethodPost, "/api/permissions/create_template", func(w http.ResponseWriter, r *http.Request) {
		// 24-hour hint must be capped — without the cap this test would hang.
		w.Header().Set("Retry-After", "86400")
		w.WriteHeader(http.StatusTooManyRequests)
	})

	c := s.client()
	c.RetryDelays = []time.Duration{1 * time.Millisecond}

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	// Capped at maxRetryAfterDelay (10m), so context will fire first.
	_, err := c.CreatePermissionTemplate(ctx, PermissionTemplateInput{Name: "n"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded (cap honored), got %v", err)
	}
}

// ---- Redirect hardening -----------------------------------------------------

func TestNewClient_RefusesInsecureRedirect(t *testing.T) {
	// SonarCloud-like origin (TLS) that 302s to a plain-http, non-loopback URL.
	// We use TEST-NET-1 (192.0.2.0/24, RFC 5737) so even if CheckRedirect were
	// broken, the connection would not reach a real server.
	httpsServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://192.0.2.1"+r.URL.Path, http.StatusFound)
	}))
	t.Cleanup(httpsServer.Close)

	c := NewClient(httpsServer.URL, "tok", "org")
	// Use the TLS server's certificate trust so the initial https hop succeeds,
	// then verify the CheckRedirect short-circuits the follow-up.
	c.HTTPClient.Transport = httpsServer.Client().Transport

	_, err := c.GetPermissionTemplate(context.Background(), "tpl", "")
	if err == nil {
		t.Fatal("expected redirect to be refused")
	}
	if !strings.Contains(err.Error(), "refusing redirect") {
		t.Errorf("error = %v, want substring %q", err, "refusing redirect")
	}
}

func TestRefuseInsecureRedirect_AllowsHTTPS(t *testing.T) {
	req, _ := http.NewRequest(http.MethodGet, "https://sonarcloud.io/api/x", nil)
	if err := refuseInsecureRedirect(req, nil); err != nil {
		t.Errorf("https redirect rejected: %v", err)
	}
}

func TestRefuseInsecureRedirect_AllowsLoopbackHTTP(t *testing.T) {
	for _, target := range []string{"http://localhost:8080/x", "http://127.0.0.1:8080/x", "http://[::1]:8080/x"} {
		req, _ := http.NewRequest(http.MethodGet, target, nil)
		if err := refuseInsecureRedirect(req, nil); err != nil {
			t.Errorf("loopback redirect %q rejected: %v", target, err)
		}
	}
}

func TestRefuseInsecureRedirect_StopsAfter10Hops(t *testing.T) {
	req, _ := http.NewRequest(http.MethodGet, "https://sonarcloud.io/x", nil)
	via := make([]*http.Request, 10)
	if err := refuseInsecureRedirect(req, via); err == nil || !strings.Contains(err.Error(), "stopped after 10") {
		t.Errorf("expected 10-redirect cap, got %v", err)
	}
}

// ---- User groups ------------------------------------------------------------

func TestCreateGroup_SendsOrganizationAndDescription(t *testing.T) {
	s := newStub(t)
	s.handle(http.MethodPost, "/api/user_groups/create", func(w http.ResponseWriter, r *http.Request) {
		mustForm(t, r)
		if got, want := r.Form.Get("name"), "AZ_CAS_CP_X_SONARQUBE_OWNER_NP"; got != want {
			t.Errorf("name = %q, want %q", got, want)
		}
		if got, want := r.Form.Get("organization"), "test-org"; got != want {
			t.Errorf("organization = %q, want %q", got, want)
		}
		if got, want := r.Form.Get("description"), "Owners of CAS X"; got != want {
			t.Errorf("description = %q, want %q", got, want)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"group":{"id":42,"name":"AZ_CAS_CP_X_SONARQUBE_OWNER_NP","description":"Owners of CAS X","membersCount":0,"default":false}}`))
	})
	desc := "Owners of CAS X"
	g, err := s.client().CreateGroup(context.Background(), GroupInput{
		Name:        "AZ_CAS_CP_X_SONARQUBE_OWNER_NP",
		Description: &desc,
	})
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if g.ID.String() != "42" {
		t.Errorf("id = %q, want 42", g.ID.String())
	}
	if g.Name != "AZ_CAS_CP_X_SONARQUBE_OWNER_NP" {
		t.Errorf("name = %q", g.Name)
	}
}

func TestCreateGroup_OmitsDescriptionWhenNil(t *testing.T) {
	s := newStub(t)
	s.handle(http.MethodPost, "/api/user_groups/create", func(w http.ResponseWriter, r *http.Request) {
		mustForm(t, r)
		if _, ok := r.Form["description"]; ok {
			t.Errorf("description should not be sent when nil")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"group":{"id":1,"name":"g"}}`))
	})
	if _, err := s.client().CreateGroup(context.Background(), GroupInput{Name: "g"}); err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
}

func TestCreateGroup_OrganizationRequired(t *testing.T) {
	c := &Client{BaseURL: "http://localhost", Token: "t"}
	_, err := c.CreateGroup(context.Background(), GroupInput{Name: "g"})
	if err == nil || !strings.Contains(err.Error(), "organization") {
		t.Fatalf("expected organization-required error, got %v", err)
	}
}

func TestUpdateGroup_SendsExplicitFields(t *testing.T) {
	s := newStub(t)
	s.handle(http.MethodPost, "/api/user_groups/update", func(w http.ResponseWriter, r *http.Request) {
		mustForm(t, r)
		if got := r.Form.Get("id"); got != "42" {
			t.Errorf("id = %q, want 42", got)
		}
		if got := r.Form.Get("name"); got != "renamed" {
			t.Errorf("name = %q, want renamed", got)
		}
		if got, want := r.Form.Get("description"), "new desc"; got != want {
			t.Errorf("description = %q, want %q", got, want)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	desc := "new desc"
	if err := s.client().UpdateGroup(context.Background(), "42", GroupInput{
		Name:        "renamed",
		Description: &desc,
	}); err != nil {
		t.Fatalf("UpdateGroup: %v", err)
	}
}

func TestUpdateGroup_RequiresID(t *testing.T) {
	c := &Client{BaseURL: "http://localhost", Token: "t"}
	err := c.UpdateGroup(context.Background(), "", GroupInput{})
	if err == nil || !strings.Contains(err.Error(), "groupID") {
		t.Fatalf("expected groupID-required error, got %v", err)
	}
}

func TestDeleteGroup_NotFound(t *testing.T) {
	s := newStub(t)
	s.handle(http.MethodPost, "/api/user_groups/delete", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	err := s.client().DeleteGroup(context.Background(), "missing")
	var nf *NotFoundError
	if !errors.As(err, &nf) {
		t.Fatalf("expected *NotFoundError, got %v", err)
	}
}

func TestGetGroup_FoundExactMatch(t *testing.T) {
	s := newStub(t)
	s.handle(http.MethodGet, "/api/user_groups/search", func(w http.ResponseWriter, r *http.Request) {
		if got, want := r.URL.Query().Get("organization"), "test-org"; got != want {
			t.Errorf("organization = %q, want %q", got, want)
		}
		if got, want := r.URL.Query().Get("q"), "owners"; got != want {
			t.Errorf("q = %q, want %q", got, want)
		}
		// SonarCloud's search returns substring matches; the client must still
		// pick the exact-name match.
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"paging":{"pageIndex":1,"pageSize":500,"total":2},"groups":[
            {"id":7,"name":"sub-owners-foo"},
            {"id":8,"name":"owners"}
        ]}`))
	})
	g, err := s.client().GetGroup(context.Background(), "owners", "")
	if err != nil {
		t.Fatalf("GetGroup: %v", err)
	}
	if g.ID.String() != "8" || g.Name != "owners" {
		t.Errorf("got %+v, want id=8 name=owners", g)
	}
}

func TestGetGroup_NotFound(t *testing.T) {
	s := newStub(t)
	s.handle(http.MethodGet, "/api/user_groups/search", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"paging":{"pageIndex":1,"pageSize":500,"total":0},"groups":[]}`))
	})
	_, err := s.client().GetGroup(context.Background(), "missing", "")
	var nf *NotFoundError
	if !errors.As(err, &nf) {
		t.Fatalf("expected *NotFoundError, got %v", err)
	}
}

