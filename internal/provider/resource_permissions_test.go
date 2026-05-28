package provider

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"testing"

	"github.com/valiparsa/terraform-provider-sonarcloud/internal/sonarqube"
)

// fakePermissionAPI records calls and returns canned errors keyed by verb.
type fakePermissionAPI struct {
	addCalls    []permCall
	removeCalls []permCall
	addErr      error
	removeErr   error

	// getPermsRes/getPermsErr stub GetTemplateGroupPermissions; getPermsCalls
	// counts invocations so tests can verify Read consulted the server.
	getPermsRes   []string
	getPermsErr   error
	getPermsCalls int
}

type permCall struct {
	templateID   string
	groupName    string
	permission   string
	organization string
}

func (f *fakePermissionAPI) AddGroupToTemplate(_ context.Context, templateID, groupName, permission, organization string) error {
	f.addCalls = append(f.addCalls, permCall{templateID, groupName, permission, organization})
	return f.addErr
}

func (f *fakePermissionAPI) RemoveGroupFromTemplate(_ context.Context, templateID, groupName, permission, organization string) error {
	f.removeCalls = append(f.removeCalls, permCall{templateID, groupName, permission, organization})
	return f.removeErr
}

func (f *fakePermissionAPI) GetPermissionTemplate(_ context.Context, _, _ string) (*sonarqube.PermissionTemplate, error) {
	return nil, errors.New("GetPermissionTemplate not implemented in this fake")
}

func (f *fakePermissionAPI) GetTemplateGroupPermissions(_ context.Context, _, _, _ string) ([]string, error) {
	f.getPermsCalls++
	if f.getPermsErr != nil {
		return nil, f.getPermsErr
	}
	return f.getPermsRes, nil
}

func TestAddGroupPermissions_CallsForEach(t *testing.T) {
	api := &fakePermissionAPI{}
	err := addGroupPermissions(context.Background(), api, "tpl", "grp", "org",
		[]string{"admin", "user"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []permCall{
		{"tpl", "grp", "admin", "org"},
		{"tpl", "grp", "user", "org"},
	}
	if !reflect.DeepEqual(api.addCalls, want) {
		t.Errorf("addCalls = %+v, want %+v", api.addCalls, want)
	}
}

func TestAddGroupPermissions_AbortsOnFirstError(t *testing.T) {
	api := &fakePermissionAPI{addErr: errors.New("boom")}
	err := addGroupPermissions(context.Background(), api, "tpl", "grp", "org",
		[]string{"admin", "user"})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if len(api.addCalls) != 1 {
		t.Errorf("expected exactly 1 call before abort, got %d", len(api.addCalls))
	}
}

func TestRemoveGroupPermissions_IgnoreNotFoundSwallowsNotFoundError(t *testing.T) {
	api := &fakePermissionAPI{removeErr: &sonarqube.NotFoundError{Resource: "permission_template", Key: "tpl"}}
	err := removeGroupPermissions(context.Background(), api, "tpl", "grp", "org",
		[]string{"admin"}, true)
	if err != nil {
		t.Errorf("expected nil with ignoreNotFound=true, got %v", err)
	}
}

func TestRemoveGroupPermissions_IgnoreNotFoundSwallows404APIError(t *testing.T) {
	api := &fakePermissionAPI{removeErr: &sonarqube.APIError{StatusCode: http.StatusNotFound}}
	err := removeGroupPermissions(context.Background(), api, "tpl", "grp", "org",
		[]string{"admin"}, true)
	if err != nil {
		t.Errorf("expected nil for 404 with ignoreNotFound=true, got %v", err)
	}
}

func TestRemoveGroupPermissions_IgnoreNotFoundDoesNotSwallowOtherErrors(t *testing.T) {
	api := &fakePermissionAPI{removeErr: &sonarqube.APIError{StatusCode: http.StatusForbidden}}
	err := removeGroupPermissions(context.Background(), api, "tpl", "grp", "org",
		[]string{"admin"}, true)
	if err == nil {
		t.Fatal("expected error for non-404, got nil")
	}
}

func TestRemoveGroupPermissions_NoIgnore_PropagatesNotFound(t *testing.T) {
	api := &fakePermissionAPI{removeErr: &sonarqube.NotFoundError{Resource: "x"}}
	err := removeGroupPermissions(context.Background(), api, "tpl", "grp", "org",
		[]string{"admin"}, false)
	if err == nil {
		t.Fatal("expected error with ignoreNotFound=false, got nil")
	}
}

func TestIsNotFound(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"NotFoundError", &sonarqube.NotFoundError{Resource: "x"}, true},
		{"APIError 404", &sonarqube.APIError{StatusCode: http.StatusNotFound}, true},
		{"APIError 500", &sonarqube.APIError{StatusCode: http.StatusInternalServerError}, false},
		{"generic", errors.New("other"), false},
		{"nil", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isNotFound(tc.err); got != tc.want {
				t.Errorf("isNotFound(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}
