package im

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestAdminAuthCredentials(t *testing.T) {
	a := NewAdminAuth("secret", time.Hour, "admin", "pass123")
	if !a.CredentialsConfigured() {
		t.Fatal("expected credentials configured")
	}
	if !a.VerifyCredentials("admin", "pass123") {
		t.Error("valid credentials should pass")
	}
	if a.VerifyCredentials("admin", "wrong") {
		t.Error("wrong password should fail")
	}
	if a.VerifyCredentials("root", "pass123") {
		t.Error("wrong username should fail")
	}
	disabled := NewAdminAuth("secret", time.Hour, "admin", "")
	if disabled.CredentialsConfigured() {
		t.Error("empty password should disable credentials")
	}
	if disabled.VerifyCredentials("admin", "") {
		t.Error("disabled credentials must never verify")
	}
}

func TestAdminAuthIssueAndParse(t *testing.T) {
	a := NewAdminAuth("secret", time.Hour, "admin", "pass")
	token, exp, err := a.IssueToken(AdminRoleSuper, "")
	if err != nil {
		t.Fatalf("IssueToken admin: %v", err)
	}
	if token == "" || !exp.After(time.Now()) {
		t.Fatalf("unexpected token/exp: %q %v", token, exp)
	}
	claims, err := a.ParseToken(token)
	if err != nil {
		t.Fatalf("ParseToken admin: %v", err)
	}
	if claims.Role != AdminRoleSuper || claims.AppID != "" {
		t.Errorf("unexpected admin claims: %+v", claims)
	}

	appToken, _, err := a.IssueToken(AdminRoleApp, "app1")
	if err != nil {
		t.Fatalf("IssueToken app: %v", err)
	}
	appClaims, err := a.ParseToken(appToken)
	if err != nil {
		t.Fatalf("ParseToken app: %v", err)
	}
	if appClaims.Role != AdminRoleApp || appClaims.AppID != "app1" {
		t.Errorf("unexpected app claims: %+v", appClaims)
	}
}

func TestAdminAuthIssueInvalid(t *testing.T) {
	a := NewAdminAuth("secret", time.Hour, "admin", "pass")
	if _, _, err := a.IssueToken("root", ""); err == nil {
		t.Error("invalid role should fail")
	}
	if _, _, err := a.IssueToken(AdminRoleApp, ""); err == nil {
		t.Error("app role without app id should fail")
	}
}

func TestAdminAuthParseRejects(t *testing.T) {
	a := NewAdminAuth("secret", time.Hour, "admin", "pass")
	if _, err := a.ParseToken(""); err == nil {
		t.Error("empty token should fail")
	}
	if _, err := a.ParseToken("not-a-jwt"); err == nil {
		t.Error("malformed token should fail")
	}
	other := NewAdminAuth("other-secret", time.Hour, "admin", "pass")
	token, _, _ := other.IssueToken(AdminRoleSuper, "")
	if _, err := a.ParseToken(token); err == nil {
		t.Error("wrong signature should fail")
	}

	// 过期 token。
	expClaims := AdminClaims{
		Role: AdminRoleSuper,
		RegisteredClaims: jwt.RegisteredClaims{
			IssuedAt:  jwt.NewNumericDate(time.Now().Add(-2 * time.Hour)),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(-time.Hour)),
		},
	}
	expToken, err := jwt.NewWithClaims(jwt.SigningMethodHS256, expClaims).SignedString([]byte("secret"))
	if err != nil {
		t.Fatalf("sign expired: %v", err)
	}
	if _, err := a.ParseToken(expToken); err == nil {
		t.Error("expired token should fail")
	}

	// 无过期时间。
	noExpClaims := AdminClaims{Role: AdminRoleSuper}
	noExpToken, err := jwt.NewWithClaims(jwt.SigningMethodHS256, noExpClaims).SignedString([]byte("secret"))
	if err != nil {
		t.Fatalf("sign no-exp: %v", err)
	}
	if _, err := a.ParseToken(noExpToken); err == nil {
		t.Error("token without exp should fail")
	}

	// 非法角色。
	badRoleClaims := AdminClaims{
		Role: "root",
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}
	badRoleToken, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, badRoleClaims).SignedString([]byte("secret"))
	if _, err := a.ParseToken(badRoleToken); err == nil {
		t.Error("invalid role token should fail")
	}

	// app 角色缺少 app_id。
	badAppClaims := AdminClaims{
		Role: AdminRoleApp,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}
	badAppToken, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, badAppClaims).SignedString([]byte("secret"))
	if _, err := a.ParseToken(badAppToken); err == nil {
		t.Error("app token missing app_id should fail")
	}

	// 非 HS256。
	rsaToken, err := jwt.NewWithClaims(jwt.SigningMethodNone, AdminClaims{
		Role: AdminRoleSuper,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}).SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err == nil {
		if _, err := a.ParseToken(rsaToken); err == nil {
			t.Error("none-alg token should fail")
		}
	}
}
