package authn

import (
	"testing"
	"time"
)

func TestPrincipalCan(t *testing.T) {
	finance := Principal{Role: RoleAdmin, AdminRoles: []string{AdminFinance}}
	if !finance.Can(PermPaymentsWrite) || finance.Can(PermCatalogWrite) || finance.Can(PermSettingsWrite) {
		t.Fatal("finance permissions wrong")
	}
	multi := Principal{Role: RoleAdmin, AdminRoles: []string{AdminContent, AdminSupport}}
	if !multi.Can(PermCatalogWrite) || !multi.Can(PermSupportChat) || multi.Can(PermPayoutsWrite) {
		t.Fatal("multi-role union wrong")
	}
	super := Principal{Role: RoleAdmin, AdminRoles: []string{AdminSuper}}
	for _, p := range AllPermissions {
		if !super.Can(p) {
			t.Fatalf("super admin lacks %s", p)
		}
	}
	// Sub-roles mean nothing outside the admin role, and an admin without sub-roles has nothing.
	if (Principal{Role: RoleTraveller, AdminRoles: []string{AdminSuper}}).Can(PermUsersRead) {
		t.Fatal("non-admin granted permission")
	}
	if (Principal{Role: RoleAdmin}).Can(PermUsersRead) {
		t.Fatal("admin without sub-roles granted permission")
	}
}

func TestMatrixOnlyUsesKnownPermissions(t *testing.T) {
	known := map[Permission]bool{}
	for _, p := range AllPermissions {
		known[p] = true
	}
	for role, perms := range RolePermissions {
		if !ValidAdminRole(role) {
			t.Fatalf("unknown role %s", role)
		}
		for _, p := range perms {
			if !known[p] {
				t.Fatalf("%s has unknown permission %s", role, p)
			}
		}
	}
	if got := PermissionsFor([]string{AdminContent, AdminContent}); len(got) != len(RolePermissions[AdminContent]) {
		t.Fatalf("PermissionsFor duplicates: %v", got)
	}
}

func TestAdminRolesClaimRoundTrip(t *testing.T) {
	i := NewIssuer([]byte("0123456789abcdef0123456789abcdef"), time.Minute)
	tok, _, err := i.IssueAccess("u1", RoleAdmin, []string{AdminOps})
	if err != nil {
		t.Fatal(err)
	}
	c, err := i.Parse(tok, TypeAccess)
	if err != nil || len(c.AdminRoles) != 1 || c.AdminRoles[0] != AdminOps {
		t.Fatalf("claims = %+v, err = %v", c, err)
	}
}
