package provider

import (
	"context"
	"reflect"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestSplitImportID(t *testing.T) {
	cases := []struct {
		raw             string
		wantOrg, wantID string
		wantOK          bool
	}{
		{"my-org/abc-123", "my-org", "abc-123", true},
		{"my-org/", "", "", false},
		{"/abc-123", "", "", false},
		{"single", "", "", false},
		{"", "", "", false},
		{"a/b/c", "a", "b/c", true},
	}
	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			gotOrg, gotID, gotOK := splitImportID(tc.raw)
			if gotOrg != tc.wantOrg || gotID != tc.wantID || gotOK != tc.wantOK {
				t.Errorf("got (%q,%q,%v), want (%q,%q,%v)",
					gotOrg, gotID, gotOK, tc.wantOrg, tc.wantID, tc.wantOK)
			}
		})
	}
}

func TestSplitPermissionsID(t *testing.T) {
	cases := []struct {
		raw                string
		wantTpl, wantGroup string
		wantOK             bool
	}{
		{"abc-123:developers", "abc-123", "developers", true},
		{"abc-123:my-group:with-colon", "abc-123", "my-group:with-colon", true},
		{":developers", "", "", false},
		{"abc-123:", "", "", false},
		{"no-colon", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			gotTpl, gotGroup, gotOK := splitPermissionsID(tc.raw)
			if gotTpl != tc.wantTpl || gotGroup != tc.wantGroup || gotOK != tc.wantOK {
				t.Errorf("got (%q,%q,%v), want (%q,%q,%v)",
					gotTpl, gotGroup, gotOK, tc.wantTpl, tc.wantGroup, tc.wantOK)
			}
		})
	}
}

func TestPermissionsID(t *testing.T) {
	got := permissionsID("abc-123", "developers")
	if got != "abc-123:developers" {
		t.Errorf("got %q, want abc-123:developers", got)
	}
}

func TestStrPtrIfKnown(t *testing.T) {
	cases := []struct {
		name string
		in   types.String
		want *string
	}{
		{"null", types.StringNull(), nil},
		{"unknown", types.StringUnknown(), nil},
		{"empty", types.StringValue(""), new("")},
		{"non-empty", types.StringValue("abc"), new("abc")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := strPtrIfKnown(tc.in)
			switch {
			case tc.want == nil && got == nil:
				return
			case tc.want == nil || got == nil:
				t.Fatalf("got %v, want %v", deref(got), deref(tc.want))
			case *tc.want != *got:
				t.Errorf("got %q, want %q", *got, *tc.want)
			}
		})
	}
}

func deref(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

func TestExtractPermissions(t *testing.T) {
	ctx := context.Background()
	t.Run("nil set returns nil", func(t *testing.T) {
		got, diags := extractPermissions(ctx, types.SetNull(types.StringType))
		if diags.HasError() {
			t.Fatalf("unexpected diags: %v", diags)
		}
		if got != nil {
			t.Errorf("got %v, want nil", got)
		}
	})

	t.Run("unknown set returns nil", func(t *testing.T) {
		got, diags := extractPermissions(ctx, types.SetUnknown(types.StringType))
		if diags.HasError() {
			t.Fatalf("unexpected diags: %v", diags)
		}
		if got != nil {
			t.Errorf("got %v, want nil", got)
		}
	})

	t.Run("returns sorted strings", func(t *testing.T) {
		set, diags := types.SetValue(types.StringType, []attr.Value{
			types.StringValue("user"),
			types.StringValue("admin"),
			types.StringValue("codeviewer"),
		})
		if diags.HasError() {
			t.Fatalf("building set: %v", diags)
		}
		got, diags := extractPermissions(ctx, set)
		if diags.HasError() {
			t.Fatalf("extractPermissions: %v", diags)
		}
		want := []string{"admin", "codeviewer", "user"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})
}
