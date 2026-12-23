package im

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Auth 负责应用密钥校验与客户端 JWT 签发/验证。
type Auth struct {
	secret []byte
	ttl    time.Duration
	now    func() time.Time
}

// NewAuth 创建鉴权组件。
func NewAuth(secret string, ttl time.Duration) *Auth {
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	return &Auth{
		secret: []byte(secret),
		ttl:    ttl,
		now:    func() time.Time { return time.Now().UTC() },
	}
}

// HashAppKey 计算应用密钥哈希（SHA-256 hex）。
func HashAppKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// VerifyAppKey 常量时间比较应用密钥。
func VerifyAppKey(hash, key string) bool {
	got := HashAppKey(key)
	if len(got) != len(hash) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(hash)) == 1
}

// ClientClaims 是客户端 token 的 claims。
// TokenVersion 与用户文档中的 token_version 一致，递增后旧 token 立即失效。
type ClientClaims struct {
	AppID        string `json:"app_id"`
	UID          string `json:"uid"`
	TokenVersion int64  `json:"ver,omitempty"`
	jwt.RegisteredClaims
}

// IssueToken 为指定 app 与用户签发 HS256 JWT；version 可选，用于 token 吊销。
func (a *Auth) IssueToken(appID, uid string, version ...int64) (string, time.Time, error) {
	now := a.now()
	exp := now.Add(a.ttl)
	var ver int64
	if len(version) > 0 {
		ver = version[0]
	}
	claims := ClientClaims{
		AppID:        appID,
		UID:          uid,
		TokenVersion: ver,
		RegisteredClaims: jwt.RegisteredClaims{
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(exp),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString(a.secret)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("sign token: %w", err)
	}
	return signed, exp, nil
}

// ParseToken 验证客户端 token，仅接受 HS256 且必须包含 app_id、uid 与过期时间。
func (a *Auth) ParseToken(tokenStr string) (*ClientClaims, error) {
	if tokenStr == "" {
		return nil, fmt.Errorf("empty token")
	}
	claims := &ClientClaims{}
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
	if claims.AppID == "" || claims.UID == "" {
		return nil, fmt.Errorf("token missing app_id or uid")
	}
	return claims, nil
}
