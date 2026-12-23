package im

import (
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestHashAppKey(t *testing.T) {
	// 已知 SHA-256 向量，确保算法与编码稳定。
	const helloHash = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	if got := HashAppKey("hello"); got != helloHash {
		t.Fatalf("HashAppKey(hello) = %q, 期望 %q", got, helloHash)
	}
	// 确定性：多次计算相同。
	a := HashAppKey("app-key")
	b := HashAppKey("app-key")
	if a != b {
		t.Fatalf("HashAppKey 不确定: %q != %q", a, b)
	}
	if len(a) != 64 {
		t.Errorf("哈希长度 = %d, 期望 64", len(a))
	}
	// 不同输入产生不同哈希。
	if HashAppKey("app-key") == HashAppKey("app-key2") {
		t.Error("不同 key 不应产生相同哈希")
	}
	if got := HashAppKey(""); len(got) != 64 {
		t.Errorf("空 key 哈希长度 = %d, 期望 64", len(got))
	}
}

func TestVerifyAppKey(t *testing.T) {
	hash := HashAppKey("correct-key")
	if !VerifyAppKey(hash, "correct-key") {
		t.Error("正确 key 应校验通过")
	}
	if VerifyAppKey(hash, "wrong-key") {
		t.Error("错误 key 不应通过")
	}
	if VerifyAppKey(hash, "") {
		t.Error("空 key 不应通过")
	}
	// 长度不同（截断/追加）应直接返回 false。
	if VerifyAppKey(hash[:32], "correct-key") {
		t.Error("长度不同的哈希不应通过")
	}
	if VerifyAppKey(hash+"00", "correct-key") {
		t.Error("长度更长的哈希不应通过")
	}
	if VerifyAppKey("", "correct-key") {
		t.Error("空哈希不应通过")
	}
}

func TestIssueAndParseTokenRoundTrip(t *testing.T) {
	auth := NewAuth("test-secret", 90*time.Minute)
	// 使用当前时间附近的时间点，避免 token 因历史固定时间被判过期。
	fixed := time.Now().UTC().Truncate(time.Second)
	auth.now = func() time.Time { return fixed }

	token, exp, err := auth.IssueToken("app-1", "user-1")
	if err != nil {
		t.Fatalf("IssueToken 失败: %v", err)
	}
	if token == "" {
		t.Fatal("签发 token 不应为空")
	}
	if !exp.Equal(fixed.Add(90 * time.Minute)) {
		t.Errorf("过期时间 = %v, 期望 %v", exp, fixed.Add(90*time.Minute))
	}

	claims, err := auth.ParseToken(token)
	if err != nil {
		t.Fatalf("ParseToken 失败: %v", err)
	}
	if claims.AppID != "app-1" || claims.UID != "user-1" {
		t.Errorf("claims = app_id:%q uid:%q, 期望 app-1/user-1", claims.AppID, claims.UID)
	}
	if claims.ExpiresAt == nil || !claims.ExpiresAt.Time.Equal(exp) {
		t.Errorf("claims.exp = %v, 期望 %v", claims.ExpiresAt, exp)
	}
	if claims.IssuedAt == nil || !claims.IssuedAt.Time.Equal(fixed) {
		t.Errorf("claims.iat = %v, 期望 %v", claims.IssuedAt, fixed)
	}
}

func TestNewAuthDefaultTTL(t *testing.T) {
	fixed := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	for _, ttl := range []time.Duration{0, -time.Hour} {
		auth := NewAuth("secret", ttl)
		auth.now = func() time.Time { return fixed }
		_, exp, err := auth.IssueToken("app", "uid")
		if err != nil {
			t.Fatalf("ttl=%v 时 IssueToken 失败: %v", ttl, err)
		}
		if !exp.Equal(fixed.Add(24 * time.Hour)) {
			t.Errorf("ttl=%v 时默认有效期 = %v, 期望 24h", ttl, exp.Sub(fixed))
		}
	}
}

func TestParseTokenRejectsNonHS256(t *testing.T) {
	auth := NewAuth("secret", time.Hour)
	claims := ClientClaims{
		AppID: "app",
		UID:   "uid",
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}

	// HS512 签名应被拒绝。
	hs512 := jwt.NewWithClaims(jwt.SigningMethodHS512, claims)
	signed512, err := hs512.SignedString([]byte("secret"))
	if err != nil {
		t.Fatalf("构造 HS512 token 失败: %v", err)
	}
	if _, err := auth.ParseToken(signed512); err == nil {
		t.Error("HS512 token 应被拒绝")
	}

	// alg=none 应被拒绝。
	none := jwt.NewWithClaims(jwt.SigningMethodNone, claims)
	signedNone, err := none.SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatalf("构造 none token 失败: %v", err)
	}
	if _, err := auth.ParseToken(signedNone); err == nil {
		t.Error("alg=none token 应被拒绝")
	}
}

func TestParseTokenRejectsWrongSecret(t *testing.T) {
	issuer := NewAuth("secret-a", time.Hour)
	verifier := NewAuth("secret-b", time.Hour)
	token, _, err := issuer.IssueToken("app", "uid")
	if err != nil {
		t.Fatalf("IssueToken 失败: %v", err)
	}
	if _, err := verifier.ParseToken(token); err == nil {
		t.Error("使用错误 secret 校验应失败")
	}
}

func TestParseTokenRejectsExpired(t *testing.T) {
	auth := NewAuth("secret", time.Hour)
	// 将签发时间拨回过去，使 token 在真实当前时间下已过期。
	auth.now = func() time.Time { return time.Now().UTC().Add(-2 * time.Hour) }
	token, _, err := auth.IssueToken("app", "uid")
	if err != nil {
		t.Fatalf("IssueToken 失败: %v", err)
	}
	auth.now = func() time.Time { return time.Now().UTC() }
	if _, err := auth.ParseToken(token); err == nil {
		t.Error("过期 token 应被拒绝")
	} else if !strings.Contains(strings.ToLower(err.Error()), "expired") {
		t.Logf("过期 token 返回错误: %v", err)
	}
}

func TestParseTokenRejectsMissingClaims(t *testing.T) {
	auth := NewAuth("secret", time.Hour)

	tokenNoApp, _, err := auth.IssueToken("", "uid")
	if err != nil {
		t.Fatalf("IssueToken(空 app) 失败: %v", err)
	}
	if _, err := auth.ParseToken(tokenNoApp); err == nil {
		t.Error("缺少 app_id 的 token 应被拒绝")
	}

	tokenNoUID, _, err := auth.IssueToken("app", "")
	if err != nil {
		t.Fatalf("IssueToken(空 uid) 失败: %v", err)
	}
	if _, err := auth.ParseToken(tokenNoUID); err == nil {
		t.Error("缺少 uid 的 token 应被拒绝")
	}

	// 缺少 exp 的 token 应被拒绝。
	noExp := jwt.NewWithClaims(jwt.SigningMethodHS256, ClientClaims{AppID: "app", UID: "uid"})
	signedNoExp, err := noExp.SignedString([]byte("secret"))
	if err != nil {
		t.Fatalf("构造无 exp token 失败: %v", err)
	}
	if _, err := auth.ParseToken(signedNoExp); err == nil {
		t.Error("缺少 exp 的 token 应被拒绝")
	}
}

func TestParseTokenRejectsEmptyAndMalformed(t *testing.T) {
	auth := NewAuth("secret", time.Hour)
	for _, token := range []string{"", "not-a-token", "a.b.c", "eyJhbGciOiJIUzI1NiJ9.invalid.sig"} {
		if _, err := auth.ParseToken(token); err == nil {
			t.Errorf("token %q 应被拒绝", token)
		}
	}
}
