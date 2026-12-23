package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// envVars 列出 config 包读取的全部环境变量，用于测试前清理，避免宿主环境污染。
var envVars = []string{
	"IM_PORT",
	"IM_PUBLIC_BASE_URL",
	"IM_PUBLIC_WS_URL",
	"IM_TIMEZONE",
	"IM_MONGO_URI",
	"IM_MONGO_DATABASE",
	"IM_MONGO_CONNECT_TIMEOUT",
	"IM_REDIS_ADDR",
	"IM_REDIS_PASSWORD",
	"IM_REDIS_DB",
	"IM_TOKEN_SECRET",
	"IM_ADMIN_TOKEN_SECRET",
	"IM_TOKEN_TTL",
	"IM_BOOTSTRAP_APP_ID",
	"IM_BOOTSTRAP_APP_KEY",
	"IM_BOOTSTRAP_APP_NAME",
	"IM_ADMIN_USERNAME",
	"IM_ADMIN_PASSWORD",
	"IM_ADMIN_TOKEN_TTL",
	"IM_ORIGIN_WHITELIST",
	"IM_CLUSTER_ENABLED",
	"IM_CLUSTER_NODE_ID",
	"IM_CLUSTER_BIND_ADDR",
	"IM_CLUSTER_BIND_PORT",
	"IM_CLUSTER_ADVERTISE_ADDR",
	"IM_CLUSTER_ADVERTISE_PORT",
	"IM_CLUSTER_INTERNAL_URL",
	"IM_CLUSTER_SEEDS",
	"IM_CLUSTER_SECRET_KEY",
	"IM_INTERNAL_TOKEN",
}

func clearEnv(t *testing.T) {
	t.Helper()
	for _, k := range envVars {
		// 先 Setenv 登记恢复，再 Unsetenv 真正移除，避免 LookupEnv 命中空值覆盖 YAML。
		t.Setenv(k, "")
		if err := os.Unsetenv(k); err != nil {
			t.Fatalf("unset %s: %v", k, err)
		}
	}
}

func writeTempYAML(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write temp yaml: %v", err)
	}
	return path
}

func TestDefault(t *testing.T) {
	cfg := Default()
	if cfg.Server.Port != 8081 {
		t.Errorf("默认端口 = %d, 期望 8081", cfg.Server.Port)
	}
	if cfg.Server.PublicBaseURL != "" || cfg.Server.PublicWSURL != "" {
		t.Errorf("默认 public url 应为空: %+v", cfg.Server)
	}
	if cfg.Mongo.Database != "heart_im" {
		t.Errorf("默认 mongo.database = %q, 期望 heart_im", cfg.Mongo.Database)
	}
	if cfg.Mongo.ConnectTimeout != "10s" {
		t.Errorf("默认 mongo.connect_timeout = %q, 期望 10s", cfg.Mongo.ConnectTimeout)
	}
	if cfg.Mongo.URI != "" {
		t.Errorf("默认 mongo.uri 应为空, 实际 %q", cfg.Mongo.URI)
	}
	if cfg.Auth.TokenTTL != "24h" {
		t.Errorf("默认 auth.token_ttl = %q, 期望 24h", cfg.Auth.TokenTTL)
	}
	if cfg.Auth.TokenSecret != "" {
		t.Errorf("默认 auth.token_secret 应为空, 实际 %q", cfg.Auth.TokenSecret)
	}
	if cfg.CORS.OriginWhitelist == nil || len(cfg.CORS.OriginWhitelist) != 0 {
		t.Errorf("默认 origin_whitelist 应为非 nil 空切片: %#v", cfg.CORS.OriginWhitelist)
	}
	if cfg.Server.Timezone != "Asia/Shanghai" {
		t.Errorf("默认 server.timezone = %q, 期望 Asia/Shanghai", cfg.Server.Timezone)
	}
	if cfg.Admin.Username != "admin" || cfg.Admin.Password != "" || cfg.Admin.TokenTTL != "12h" {
		t.Errorf("默认 admin 配置不符合预期: %+v", cfg.Admin)
	}
}

func TestValidate(t *testing.T) {
	valid := func() *Config {
		cfg := Default()
		cfg.Mongo.URI = "mongodb://localhost:27017"
		cfg.Auth.TokenSecret = "client-token-secret-0123456789abcdef"
		cfg.Auth.AdminTokenSecret = "admin-token-secret-0123456789abcdef"
		return cfg
	}

	cases := []struct {
		name    string
		mutate  func(*Config)
		wantErr string
	}{
		{"合法配置", func(*Config) {}, ""},
		{"端口为 0", func(c *Config) { c.Server.Port = 0 }, "server.port"},
		{"端口为负数", func(c *Config) { c.Server.Port = -1 }, "server.port"},
		{"端口超过上限", func(c *Config) { c.Server.Port = 65536 }, "server.port"},
		{"端口为最大合法值", func(c *Config) { c.Server.Port = 65535 }, ""},
		{"mongo.uri 为空", func(c *Config) { c.Mongo.URI = "" }, "mongo.uri"},
		{"mongo.uri 仅空白", func(c *Config) { c.Mongo.URI = "   " }, "mongo.uri"},
		{"mongo.database 为空", func(c *Config) { c.Mongo.Database = "" }, "mongo.database"},
		{"mongo.database 仅空白", func(c *Config) { c.Mongo.Database = "\t " }, "mongo.database"},
		{"token_secret 为空", func(c *Config) { c.Auth.TokenSecret = "" }, "auth.token_secret"},
		{"token_secret 仅空白", func(c *Config) { c.Auth.TokenSecret = "  " }, "auth.token_secret"},
		{"token_secret 过短", func(c *Config) { c.Auth.TokenSecret = "short" }, "auth.token_secret"},
		{"token_secret 默认弱值", func(c *Config) { c.Auth.TokenSecret = "change-me" }, "auth.token_secret"},
		{"admin_token_secret 为空", func(c *Config) { c.Auth.AdminTokenSecret = "" }, "auth.admin_token_secret"},
		{"admin_token_secret 过短", func(c *Config) { c.Auth.AdminTokenSecret = "short" }, "auth.admin_token_secret"},
		{"admin_token_secret 与客户端相同", func(c *Config) { c.Auth.AdminTokenSecret = c.Auth.TokenSecret }, "auth.admin_token_secret"},
		{"bootstrap_app_key 默认弱值", func(c *Config) { c.Auth.BootstrapAppKey = "change-me" }, "auth.bootstrap_app_key"},
		{"admin.password 默认弱值", func(c *Config) { c.Admin.Password = "change-me-admin" }, "admin.password"},
		{"token_ttl 非法", func(c *Config) { c.Auth.TokenTTL = "not-a-duration" }, "auth.token_ttl"},
		{"token_ttl 为负数", func(c *Config) { c.Auth.TokenTTL = "-1h" }, "auth.token_ttl"},
		{"token_ttl 为零", func(c *Config) { c.Auth.TokenTTL = "0s" }, "auth.token_ttl"},
		{"token_ttl 为空使用默认", func(c *Config) { c.Auth.TokenTTL = "" }, ""},
		{"connect_timeout 非法", func(c *Config) { c.Mongo.ConnectTimeout = "xyz" }, "mongo.connect_timeout"},
		{"connect_timeout 为负数", func(c *Config) { c.Mongo.ConnectTimeout = "-5s" }, "mongo.connect_timeout"},
		{"connect_timeout 为零", func(c *Config) { c.Mongo.ConnectTimeout = "0s" }, "mongo.connect_timeout"},
		{"connect_timeout 为空使用默认", func(c *Config) { c.Mongo.ConnectTimeout = "" }, ""},
		{"timezone 非法", func(c *Config) { c.Server.Timezone = "Mars/Olympus" }, "server.timezone"},
		{"timezone 为空使用默认", func(c *Config) { c.Server.Timezone = "" }, ""},
		{"timezone 合法 UTC", func(c *Config) { c.Server.Timezone = "UTC" }, ""},
		{"admin.token_ttl 非法", func(c *Config) { c.Admin.TokenTTL = "xyz" }, "admin.token_ttl"},
		{"admin.token_ttl 为负数", func(c *Config) { c.Admin.TokenTTL = "-1h" }, "admin.token_ttl"},
		{"admin.token_ttl 为零", func(c *Config) { c.Admin.TokenTTL = "0s" }, "admin.token_ttl"},
		{"admin.token_ttl 为空使用默认", func(c *Config) { c.Admin.TokenTTL = "" }, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := valid()
			tc.mutate(cfg)
			err := cfg.Validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("期望校验通过, 实际错误: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("期望校验失败包含 %q, 实际通过", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("错误信息 %q 未包含 %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestTokenTTLAndConnectTimeout(t *testing.T) {
	cfg := Default()
	if d, err := cfg.TokenTTL(); err != nil || d != 24*time.Hour {
		t.Fatalf("默认 TokenTTL = %v, %v; 期望 24h", d, err)
	}
	if d, err := cfg.ConnectTimeout(); err != nil || d != 10*time.Second {
		t.Fatalf("默认 ConnectTimeout = %v, %v; 期望 10s", d, err)
	}

	cfg.Auth.TokenTTL = " 45m "
	if d, err := cfg.TokenTTL(); err != nil || d != 45*time.Minute {
		t.Fatalf("TokenTTL = %v, %v; 期望 45m", d, err)
	}
	cfg.Auth.TokenTTL = "bad"
	if d, err := cfg.TokenTTL(); err == nil || d != 0 {
		t.Fatalf("非法 TokenTTL 应返回错误, 实际 d=%v err=%v", d, err)
	}

	cfg.Mongo.ConnectTimeout = "3s"
	if d, err := cfg.ConnectTimeout(); err != nil || d != 3*time.Second {
		t.Fatalf("ConnectTimeout = %v, %v; 期望 3s", d, err)
	}
	cfg.Mongo.ConnectTimeout = "-1s"
	if d, err := cfg.ConnectTimeout(); err == nil || d != 0 {
		t.Fatalf("非法 ConnectTimeout 应返回错误, 实际 d=%v err=%v", d, err)
	}
}

func TestLocationAndAdminTokenTTL(t *testing.T) {
	cfg := Default()
	loc, err := cfg.Location()
	if err != nil || loc.String() != "Asia/Shanghai" {
		t.Fatalf("默认 Location = %v, %v; 期望 Asia/Shanghai", loc, err)
	}
	if d, err := cfg.AdminTokenTTL(); err != nil || d != 12*time.Hour {
		t.Fatalf("默认 AdminTokenTTL = %v, %v; 期望 12h", d, err)
	}
	cfg.Server.Timezone = " UTC "
	loc, err = cfg.Location()
	if err != nil || loc.String() != "UTC" {
		t.Fatalf("Location(UTC) = %v, %v", loc, err)
	}
	cfg.Server.Timezone = ""
	loc, err = cfg.Location()
	if err != nil || loc.String() != "Asia/Shanghai" {
		t.Fatalf("空时区应回退 Asia/Shanghai, 实际 %v, %v", loc, err)
	}
	cfg.Server.Timezone = "Not/AZone"
	if _, err := cfg.Location(); err == nil {
		t.Error("非法时区应返回错误")
	}
	cfg.Admin.TokenTTL = "30m"
	if d, err := cfg.AdminTokenTTL(); err != nil || d != 30*time.Minute {
		t.Fatalf("AdminTokenTTL = %v, %v; 期望 30m", d, err)
	}
	cfg.Admin.TokenTTL = ""
	if d, err := cfg.AdminTokenTTL(); err != nil || d != 12*time.Hour {
		t.Fatalf("空 AdminTokenTTL 应回退 12h, 实际 %v, %v", d, err)
	}
	cfg.Admin.TokenTTL = "bad"
	if _, err := cfg.AdminTokenTTL(); err == nil {
		t.Error("非法 AdminTokenTTL 应返回错误")
	}
}

func TestLoadOptionalFromYAML(t *testing.T) {
	clearEnv(t)
	path := writeTempYAML(t, `
server:
  port: 9090
  public_base_url: "http://example.com"
  public_ws_url: "ws://example.com/ws"
  timezone: "UTC"
mongo:
  uri: "mongodb://localhost:27017"
auth:
  token_secret: "yaml-client-token-secret-0123456789abcdef"
  admin_token_secret: "yaml-admin-token-secret-0123456789abcdef"
  bootstrap_app_id: "app-yaml"
  bootstrap_app_key: "bootstrap-key-yaml-0123456789"
admin:
  username: "root"
  password: "yaml-admin-pass"
  token_ttl: "6h"
cors:
  origin_whitelist:
    - "http://a.example.com"
    - "https://b.example.com"
`)
	cfg, err := LoadOptional(path)
	if err != nil {
		t.Fatalf("LoadOptional 失败: %v", err)
	}
	if cfg.Server.Port != 9090 {
		t.Errorf("port = %d, 期望 9090", cfg.Server.Port)
	}
	if cfg.Server.PublicBaseURL != "http://example.com" {
		t.Errorf("public_base_url = %q", cfg.Server.PublicBaseURL)
	}
	if cfg.Server.PublicWSURL != "ws://example.com/ws" {
		t.Errorf("public_ws_url = %q", cfg.Server.PublicWSURL)
	}
	if cfg.Mongo.URI != "mongodb://localhost:27017" {
		t.Errorf("mongo.uri = %q", cfg.Mongo.URI)
	}
	// YAML 未覆盖的字段应保留默认值。
	if cfg.Mongo.Database != "heart_im" {
		t.Errorf("mongo.database = %q, 期望默认 heart_im", cfg.Mongo.Database)
	}
	if cfg.Mongo.ConnectTimeout != "10s" {
		t.Errorf("mongo.connect_timeout = %q, 期望默认 10s", cfg.Mongo.ConnectTimeout)
	}
	if cfg.Auth.TokenTTL != "24h" {
		t.Errorf("auth.token_ttl = %q, 期望默认 24h", cfg.Auth.TokenTTL)
	}
	if cfg.Auth.TokenSecret != "yaml-client-token-secret-0123456789abcdef" {
		t.Errorf("token_secret = %q", cfg.Auth.TokenSecret)
	}
	if cfg.Auth.BootstrapAppID != "app-yaml" || cfg.Auth.BootstrapAppKey != "bootstrap-key-yaml-0123456789" {
		t.Errorf("bootstrap 配置错误: %+v", cfg.Auth)
	}
	if cfg.Server.Timezone != "UTC" {
		t.Errorf("server.timezone = %q, 期望 UTC", cfg.Server.Timezone)
	}
	if cfg.Admin.Username != "root" || cfg.Admin.Password != "yaml-admin-pass" || cfg.Admin.TokenTTL != "6h" {
		t.Errorf("admin 配置错误: %+v", cfg.Admin)
	}
	if len(cfg.CORS.OriginWhitelist) != 2 || cfg.CORS.OriginWhitelist[0] != "http://a.example.com" || cfg.CORS.OriginWhitelist[1] != "https://b.example.com" {
		t.Errorf("origin_whitelist = %#v", cfg.CORS.OriginWhitelist)
	}
}

func TestLoadOptionalMissingFileUsesDefaultsAndEnv(t *testing.T) {
	clearEnv(t)
	t.Setenv("IM_MONGO_URI", "mongodb://env-host:27017")
	t.Setenv("IM_TOKEN_SECRET", "env-client-token-secret-0123456789abcdef")
	t.Setenv("IM_ADMIN_TOKEN_SECRET", "env-admin-token-secret-0123456789abcdef")

	cfg, err := LoadOptional(filepath.Join(t.TempDir(), "does-not-exist.yaml"))
	if err != nil {
		t.Fatalf("缺失文件时应使用默认值+环境变量, 实际错误: %v", err)
	}
	if cfg.Server.Port != 8081 {
		t.Errorf("port = %d, 期望默认 8081", cfg.Server.Port)
	}
	if cfg.Mongo.Database != "heart_im" {
		t.Errorf("mongo.database = %q, 期望默认 heart_im", cfg.Mongo.Database)
	}
	if cfg.Mongo.URI != "mongodb://env-host:27017" {
		t.Errorf("mongo.uri = %q, 期望来自环境变量", cfg.Mongo.URI)
	}
	if cfg.Auth.TokenSecret != "env-client-token-secret-0123456789abcdef" {
		t.Errorf("token_secret = %q, 期望来自环境变量", cfg.Auth.TokenSecret)
	}
	if cfg.Auth.TokenTTL != "24h" {
		t.Errorf("token_ttl = %q, 期望默认 24h", cfg.Auth.TokenTTL)
	}
}

func TestLoadOptionalEmptyPath(t *testing.T) {
	clearEnv(t)
	t.Setenv("IM_MONGO_URI", "mongodb://env")
	t.Setenv("IM_TOKEN_SECRET", "env-client-token-secret-0123456789abcdef")
	t.Setenv("IM_ADMIN_TOKEN_SECRET", "env-admin-token-secret-0123456789abcdef")
	cfg, err := LoadOptional("")
	if err != nil {
		t.Fatalf("空路径应使用默认值+环境变量: %v", err)
	}
	if cfg.Server.Port != 8081 || cfg.Mongo.URI != "mongodb://env" {
		t.Errorf("配置不符合预期: %+v", cfg)
	}
}

func TestLoadOptionalInvalidYAML(t *testing.T) {
	clearEnv(t)
	path := writeTempYAML(t, "server: [unclosed")
	if _, err := LoadOptional(path); err == nil || !strings.Contains(err.Error(), "parse config") {
		t.Fatalf("非法 YAML 应返回解析错误, 实际: %v", err)
	}
}

func TestLoadOptionalValidationFailure(t *testing.T) {
	clearEnv(t)
	// 既无文件也无必需环境变量，应校验失败。
	if _, err := LoadOptional(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Fatal("缺少 mongo.uri/token_secret 应返回校验错误")
	}
}

func TestEnvOverrides(t *testing.T) {
	clearEnv(t)
	t.Setenv("IM_PORT", "9091")
	t.Setenv("IM_PUBLIC_BASE_URL", "http://env.example.com")
	t.Setenv("IM_PUBLIC_WS_URL", "ws://env.example.com/ws")
	t.Setenv("IM_TIMEZONE", "UTC")
	t.Setenv("IM_MONGO_URI", "mongodb://env-mongo:27017")
	t.Setenv("IM_MONGO_DATABASE", "env_im")
	t.Setenv("IM_MONGO_CONNECT_TIMEOUT", "3s")
	t.Setenv("IM_TOKEN_SECRET", "env-client-token-secret-0123456789abcdef")
	t.Setenv("IM_ADMIN_TOKEN_SECRET", "env-admin-token-secret-0123456789abcdef")
	t.Setenv("IM_TOKEN_TTL", "2h")
	t.Setenv("IM_BOOTSTRAP_APP_ID", "app-env")
	t.Setenv("IM_BOOTSTRAP_APP_KEY", "bootstrap-key-env-0123456789")
	t.Setenv("IM_BOOTSTRAP_APP_NAME", "name-env")
	t.Setenv("IM_ADMIN_USERNAME", "env-admin")
	t.Setenv("IM_ADMIN_PASSWORD", "env-pass")
	t.Setenv("IM_ADMIN_TOKEN_TTL", "8h")
	t.Setenv("IM_ORIGIN_WHITELIST", " http://a.example.com , https://b.example.com ,, ")

	cfg, err := LoadOptional(filepath.Join(t.TempDir(), "missing.yaml"))
	if err != nil {
		t.Fatalf("LoadOptional 失败: %v", err)
	}
	if cfg.Server.Port != 9091 {
		t.Errorf("port = %d", cfg.Server.Port)
	}
	if cfg.Server.PublicBaseURL != "http://env.example.com" || cfg.Server.PublicWSURL != "ws://env.example.com/ws" {
		t.Errorf("public url 覆盖失败: %+v", cfg.Server)
	}
	if cfg.Mongo.URI != "mongodb://env-mongo:27017" || cfg.Mongo.Database != "env_im" || cfg.Mongo.ConnectTimeout != "3s" {
		t.Errorf("mongo 覆盖失败: %+v", cfg.Mongo)
	}
	if cfg.Auth.TokenSecret != "env-client-token-secret-0123456789abcdef" || cfg.Auth.TokenTTL != "2h" {
		t.Errorf("auth 覆盖失败: %+v", cfg.Auth)
	}
	if cfg.Auth.BootstrapAppID != "app-env" || cfg.Auth.BootstrapAppKey != "bootstrap-key-env-0123456789" || cfg.Auth.BootstrapAppName != "name-env" {
		t.Errorf("bootstrap 覆盖失败: %+v", cfg.Auth)
	}
	if cfg.Server.Timezone != "UTC" {
		t.Errorf("timezone 覆盖失败: %+v", cfg.Server)
	}
	if cfg.Admin.Username != "env-admin" || cfg.Admin.Password != "env-pass" || cfg.Admin.TokenTTL != "8h" {
		t.Errorf("admin 覆盖失败: %+v", cfg.Admin)
	}
	wantList := []string{"http://a.example.com", "https://b.example.com"}
	if len(cfg.CORS.OriginWhitelist) != len(wantList) {
		t.Fatalf("origin_whitelist = %#v", cfg.CORS.OriginWhitelist)
	}
	for i, w := range wantList {
		if cfg.CORS.OriginWhitelist[i] != w {
			t.Errorf("origin_whitelist[%d] = %q, 期望 %q", i, cfg.CORS.OriginWhitelist[i], w)
		}
	}
	if d, err := cfg.TokenTTL(); err != nil || d != 2*time.Hour {
		t.Errorf("TokenTTL = %v, %v; 期望 2h", d, err)
	}
	if d, err := cfg.ConnectTimeout(); err != nil || d != 3*time.Second {
		t.Errorf("ConnectTimeout = %v, %v; 期望 3s", d, err)
	}
}

func TestEnvOverridesYAML(t *testing.T) {
	clearEnv(t)
	path := writeTempYAML(t, `
server:
  port: 7000
mongo:
  uri: "mongodb://yaml"
  database: "yaml_db"
auth:
  token_secret: "yaml-client-token-secret-0123456789abcdef"
  admin_token_secret: "yaml-admin-token-secret-0123456789abcdef"
`)
	t.Setenv("IM_PORT", "7001")
	t.Setenv("IM_TOKEN_SECRET", "env-client-token-secret-0123456789abcdef")
	t.Setenv("IM_ADMIN_TOKEN_SECRET", "env-admin-token-secret-0123456789abcdef")

	cfg, err := LoadOptional(path)
	if err != nil {
		t.Fatalf("LoadOptional 失败: %v", err)
	}
	if cfg.Server.Port != 7001 {
		t.Errorf("环境变量应覆盖 YAML 端口, 实际 %d", cfg.Server.Port)
	}
	if cfg.Auth.TokenSecret != "env-client-token-secret-0123456789abcdef" {
		t.Errorf("环境变量应覆盖 YAML token_secret, 实际 %q", cfg.Auth.TokenSecret)
	}
	if cfg.Mongo.URI != "mongodb://yaml" || cfg.Mongo.Database != "yaml_db" {
		t.Errorf("YAML 中未被环境变量覆盖的字段应保留: %+v", cfg.Mongo)
	}
}

func TestEnvInvalidValuesIgnored(t *testing.T) {
	clearEnv(t)
	t.Setenv("IM_PORT", "not-a-number")
	t.Setenv("IM_MONGO_URI", "mongodb://env")
	t.Setenv("IM_TOKEN_SECRET", "env-client-token-secret-0123456789abcdef")
	t.Setenv("IM_ADMIN_TOKEN_SECRET", "env-admin-token-secret-0123456789abcdef")

	cfg, err := LoadOptional("")
	if err != nil {
		t.Fatalf("LoadOptional 失败: %v", err)
	}
	if cfg.Server.Port != 8081 {
		t.Errorf("非法 IM_PORT 应被忽略并保留默认 8081, 实际 %d", cfg.Server.Port)
	}
}

func TestSplitList(t *testing.T) {
	got := splitList(" a , b ,, c , ")
	want := []string{"a", "b", "c"}
	if len(got) != len(want) {
		t.Fatalf("splitList = %#v, 期望 %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("splitList[%d] = %q, 期望 %q", i, got[i], want[i])
		}
	}
	if got := splitList(""); len(got) != 0 {
		t.Errorf("空字符串应返回空切片, 实际 %#v", got)
	}
	if got := splitList(" , , "); len(got) != 0 {
		t.Errorf("仅分隔符应返回空切片, 实际 %#v", got)
	}
}
