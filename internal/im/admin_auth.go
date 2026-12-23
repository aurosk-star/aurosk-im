package im

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// 管理端角色。
const (
	AdminRoleSuper = "admin" // 超级管理员，可查看/切换所有应用
	AdminRoleApp   = "app"   // 应用级管理员，仅可查看登录应用
)

// AdminClaims 是监控面板 token 的 claims。
type AdminClaims struct {
	Role  string `json:"role"`
	AppID string `json:"app_id,omitempty"`
	jwt.RegisteredClaims
}

// AdminAuth 负责监控面板登录校验与管理员 token 签发/验证。
type AdminAuth struct {
	secret   []byte
	ttl      time.Duration
	username string
	password string
	now      func() time.Time
}

// NewAdminAuth 创建管理端鉴权组件。
func NewAdminAuth(secret string, ttl time.Duration, username, password string) *AdminAuth {
	if ttl <= 0 {
		ttl = 12 * time.Hour
	}
	return &AdminAuth{
		secret:   []byte(secret),
		ttl:      ttl,
		username: username,
		password: password,
		now:      func() time.Time { return time.Now().UTC() },
	}
}

// CredentialsConfigured 表示是否配置了管理员用户名密码登录。
func (a *AdminAuth) CredentialsConfigured() bool {
	return a != nil && a.password != ""
}

// VerifyCredentials 常量时间校验管理员用户名与密码。
func (a *AdminAuth) VerifyCredentials(username, password string) bool {
	if a == nil || a.password == "" {
		return false
	}
	wantUser := sha256.Sum256([]byte(a.username))
	gotUser := sha256.Sum256([]byte(username))
	wantPass := sha256.Sum256([]byte(a.password))
	gotPass := sha256.Sum256([]byte(password))
	return subtle.ConstantTimeCompare(wantUser[:], gotUser[:]) == 1 &&
		subtle.ConstantTimeCompare(wantPass[:], gotPass[:]) == 1
}

// IssueToken 签发管理端 JWT（role=admin 或 role=app）。
func (a *AdminAuth) IssueToken(role, appID string) (string, time.Time, error) {
	if role != AdminRoleSuper && role != AdminRoleApp {
		return "", time.Time{}, fmt.Errorf("invalid admin role: %s", role)
	}
	if role == AdminRoleApp && appID == "" {
		return "", time.Time{}, fmt.Errorf("app role requires app_id")
	}
	now := a.now()
	exp := now.Add(a.ttl)
	claims := AdminClaims{
		Role:  role,
		AppID: appID,
		RegisteredClaims: jwt.RegisteredClaims{
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(exp),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString(a.secret)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("sign admin token: %w", err)
	}
	return signed, exp, nil
}

// ParseToken 校验管理端 token，仅接受 HS256 且必须包含合法 role 与过期时间。
func (a *AdminAuth) ParseToken(tokenStr string) (*AdminClaims, error) {
	if tokenStr == "" {
		return nil, fmt.Errorf("empty token")
	}
	claims := &AdminClaims{}
	parsed, err := jwt.ParseWithClaims(tokenStr, claims, func(t *jwt.Token) (any, error) {
		if t.Method.Alg() != jwt.SigningMethodHS256.Alg() {
			return nil, fmt.Errorf("unexpected signing method: %s", t.Method.Alg())
		}
		return a.secret, nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithExpirationRequired())
	if err != nil {
		return nil, err
	}
	if !parsed.Valid {
		return nil, fmt.Errorf("invalid token")
	}
	if claims.Role != AdminRoleSuper && claims.Role != AdminRoleApp {
		return nil, fmt.Errorf("invalid admin role")
	}
	if claims.Role == AdminRoleApp && claims.AppID == "" {
		return nil, fmt.Errorf("app role missing app_id")
	}
	return claims, nil
}
