package auth

import (
	"strings"
	"testing"
)

func TestHashPasswordRejectsShortPasswords(t *testing.T) {
	if _, err := HashPassword("short"); err == nil {
		t.Fatal("11-character password must be rejected")
	}
	if _, err := HashPassword(strings.Repeat("a", 2048)); err == nil {
		t.Fatal("oversized password must be rejected")
	}
}

func TestVerifyPasswordRoundTrip(t *testing.T) {
	const pw = "correct horse battery staple"
	hash, err := HashPassword(pw)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=65536,t=3,p=2$") {
		t.Fatalf("unexpected PHC encoding: %s", hash)
	}
	ok, err := VerifyPassword(pw, hash)
	if err != nil || !ok {
		t.Fatalf("verify valid password: ok=%v err=%v", ok, err)
	}
	ok, err = VerifyPassword(pw+"x", hash)
	if err != nil {
		t.Fatalf("verify wrong password: %v", err)
	}
	if ok {
		t.Fatal("wrong password must not verify")
	}
}

func TestVerifyPasswordRejectsMalformedHashes(t *testing.T) {
	for _, bad := range []string{"", "plaintext", "$argon2i$v=19$m=1,t=1,p=1$aa$bb", "$argon2id$v=99$m=65536,t=3,p=2$aa$bb"} {
		if ok, err := VerifyPassword("whatever", bad); ok || err == nil {
			t.Fatalf("hash %q must be rejected, got ok=%v err=%v", bad, ok, err)
		}
	}
}

func TestAPIKeyRoundTripAndParsing(t *testing.T) {
	plain, prefix, hash, err := NewAPIKey("agent")
	if err != nil {
		t.Fatalf("new key: %v", err)
	}
	if !strings.HasPrefix(plain, "ac_agent_"+prefix+"_") {
		t.Fatalf("unexpected key format: %s", plain)
	}
	if hash == plain || len(hash) != 64 {
		t.Fatalf("hash must be a 64-char sha256 hex, got %q", hash)
	}
	kind, gotPrefix, ok := ParseAPIKey(plain)
	if !ok || kind != "agent" || gotPrefix != prefix {
		t.Fatalf("parse: ok=%v kind=%s prefix=%s", ok, kind, gotPrefix)
	}
	// A secret containing underscores (base64url) must still parse.
	kind, _, ok = ParseAPIKey("ac_user_ab12_cd_ef_gh")
	if !ok || kind != "user" {
		t.Fatalf("underscore-containing secret must parse, got ok=%v kind=%s", ok, kind)
	}
	for _, bad := range []string{"", "ac_", "ac_agent_x", "xx_agent_ab12_secret", "ac_bogus_ab12_secret"} {
		if _, _, ok := ParseAPIKey(bad); ok {
			t.Fatalf("key %q must be rejected", bad)
		}
	}
}

func TestHasPermission(t *testing.T) {
	perms := RolePermissions[RoleDeveloper]
	if !HasPermission(perms, PermLockManage) {
		t.Fatal("developers must hold lock.manage")
	}
	if HasPermission(perms, PermSystemManage) {
		t.Fatal("developers must not hold system.manage")
	}
	if !HasPermission(RolePermissions[RoleSuperAdmin], PermSystemManage) {
		t.Fatal("super admins must hold every permission")
	}
}

func TestPrincipalPermissionChecks(t *testing.T) {
	var nilPrincipal *Principal
	if nilPrincipal.Can(PermWorkspaceRead) {
		t.Fatal("nil principal must not pass checks")
	}
	viewer := &Principal{Permissions: RolePermissions[RoleViewer]}
	if viewer.Can(PermLockManage) {
		t.Fatal("viewer must not manage locks")
	}
	super := &Principal{IsSuperAdmin: true}
	if !super.Can(PermSystemManage) {
		t.Fatal("super admin must pass every check")
	}
	if err := viewer.Require(PermLockManage); err == nil {
		t.Fatal("Require must return an error without the permission")
	}
}
