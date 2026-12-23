package config

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config 是 IM 服务的完整配置。
type Config struct {
	Server  ServerConfig  `yaml:"server"`
	Mongo   MongoConfig   `yaml:"mongo"`
	Cluster ClusterConfig `yaml:"cluster"`
	Auth    AuthConfig    `yaml:"auth"`
	Admin   AdminConfig   `yaml:"admin"`
	CORS    CORSConfig    `yaml:"cors"`
}

// ClusterConfig 配置去中心化 IM 节点发现与节点间 gRPC 通讯。
// 启用后使用 memberlist（SWIM）发现彼此，节点间通过 gRPC 内部服务投递，
// MongoDB 仍以副本集一主多从方式保存数据。
type ClusterConfig struct {
	Enabled       bool   `yaml:"enabled"`
	NodeID        string `yaml:"node_id"`
	BindAddr      string `yaml:"bind_addr"`
	BindPort      int    `yaml:"bind_port"`
	AdvertiseAddr string `yaml:"advertise_addr"`
	AdvertisePort int    `yaml:"advertise_port"`
	// GRPCAddr 是节点间 gRPC 服务对外宣告的地址（host:port）。
	// 未配置 GRPCListenAddr 时，服务端直接监听该地址（含主机部分）。
	GRPCAddr string `yaml:"grpc_addr"`
	// GRPCListenAddr 可选：显式指定 gRPC 监听地址（host:port），用于监听地址与对外宣告地址分离。
	GRPCListenAddr string `yaml:"grpc_listen_addr"`
	// 可选 TLS/mTLS：同时配置 cert/key 启用 TLS，再配置 ca 启用双向认证。
	GRPCTLSCertFile   string `yaml:"grpc_tls_cert_file"`
	GRPCTLSKeyFile    string `yaml:"grpc_tls_key_file"`
	GRPCTLSCAFile     string `yaml:"grpc_tls_ca_file"`
	GRPCTLSServerName string `yaml:"grpc_tls_server_name"`
	// InternalURL 仅用于 /internal/v1/cluster/nodes 返回的兼容字段，可留空。
	InternalURL   string   `yaml:"internal_url"`
	Seeds         []string `yaml:"seeds"`
	SecretKey     string   `yaml:"secret_key"`
	InternalToken string   `yaml:"internal_token"`
}

type ServerConfig struct {
	Port          int    `yaml:"port"`
	PublicBaseURL string `yaml:"public_base_url"`
	PublicWSURL   string `yaml:"public_ws_url"`
	// Timezone 用于监控统计的“今日”与趋势分组，默认 Asia/Shanghai。
	Timezone string `yaml:"timezone"`
	// MetricsToken 非空时 /metrics 需要 Bearer Token 或 X-Metrics-Token 请求头；留空保持公开（建议由网络策略限制）。
	MetricsToken string `yaml:"metrics_token"`
}

type MongoConfig struct {
	URI            string `yaml:"uri"`
	Database       string `yaml:"database"`
	ConnectTimeout string `yaml:"connect_timeout"`
}

type AuthConfig struct {
	TokenSecret      string `yaml:"token_secret"`
	AdminTokenSecret string `yaml:"admin_token_secret"`
	TokenTTL         string `yaml:"token_ttl"`
	BootstrapAppID   string `yaml:"bootstrap_app_id"`
	BootstrapAppKey  string `yaml:"bootstrap_app_key"`
	BootstrapAppName string `yaml:"bootstrap_app_name"`
}

// AdminConfig 配置内置监控面板的管理员登录。
// Password 为空时禁用用户名密码登录，仍可使用应用凭证（app_id + app_key）登录监控面板。
type AdminConfig struct {
	Username string `yaml:"username"`
	Password string `yaml:"password"`
	TokenTTL string `yaml:"token_ttl"`
}

type CORSConfig struct {
	OriginWhitelist []string `yaml:"origin_whitelist"`
}

// Default 返回带默认值的配置。
func Default() *Config {
	return &Config{
		Server: ServerConfig{
			Port:     8081,
			Timezone: "Asia/Shanghai",
		},
		Mongo: MongoConfig{
			Database:       "heart_im",
			ConnectTimeout: "10s",
		},
		Cluster: ClusterConfig{
			BindAddr: "0.0.0.0",
			BindPort: 7946,
		},
		Auth: AuthConfig{
			TokenTTL: "24h",
		},
		Admin: AdminConfig{
			Username: "admin",
			TokenTTL: "12h",
		},
		CORS: CORSConfig{
			OriginWhitelist: []string{},
		},
	}
}

// Load 从 YAML 文件与环境变量加载配置。
// path 为空或文件不存在时只使用默认值与环境变量；显式指定的文件不存在时返回错误。
func Load(path string) (*Config, error) {
	cfg := Default()

	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			if !os.IsNotExist(err) {
				return nil, fmt.Errorf("read config %s: %w", path, err)
			}
		} else if err := yaml.Unmarshal(data, cfg); err != nil {
			return nil, fmt.Errorf("parse config %s: %w", path, err)
		}
	}

	applyEnv(cfg)

	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// LoadOptional 允许配置文件缺失（用于纯环境变量部署）。
func LoadOptional(path string) (*Config, error) {
	if path != "" {
		if _, err := os.Stat(path); err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("stat config %s: %w", path, err)
		}
	}
	cfg := Default()
	if path != "" {
		data, err := os.ReadFile(path)
		if err == nil {
			if err := yaml.Unmarshal(data, cfg); err != nil {
				return nil, fmt.Errorf("parse config %s: %w", path, err)
			}
		}
	}
	applyEnv(cfg)
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func applyEnv(cfg *Config) {
	if v := os.Getenv("IM_PORT"); v != "" {
		if p, err := strconv.Atoi(v); err == nil {
			cfg.Server.Port = p
		}
	}
	if v := os.Getenv("IM_PUBLIC_BASE_URL"); v != "" {
		cfg.Server.PublicBaseURL = v
	}
	if v := os.Getenv("IM_PUBLIC_WS_URL"); v != "" {
		cfg.Server.PublicWSURL = v
	}
	if v := os.Getenv("IM_TIMEZONE"); v != "" {
		cfg.Server.Timezone = v
	}
	if v := os.Getenv("IM_METRICS_TOKEN"); v != "" {
		cfg.Server.MetricsToken = v
	}
	if v := os.Getenv("IM_MONGO_URI"); v != "" {
		cfg.Mongo.URI = v
	}
	if v := os.Getenv("IM_MONGO_DATABASE"); v != "" {
		cfg.Mongo.Database = v
	}
	if v := os.Getenv("IM_MONGO_CONNECT_TIMEOUT"); v != "" {
		cfg.Mongo.ConnectTimeout = v
	}
	if v := os.Getenv("IM_CLUSTER_ENABLED"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			cfg.Cluster.Enabled = b
		}
	}
	if v := os.Getenv("IM_CLUSTER_NODE_ID"); v != "" {
		cfg.Cluster.NodeID = v
	}
	if v := os.Getenv("IM_CLUSTER_BIND_ADDR"); v != "" {
		cfg.Cluster.BindAddr = v
	}
	if v := os.Getenv("IM_CLUSTER_BIND_PORT"); v != "" {
		if p, err := strconv.Atoi(v); err == nil {
			cfg.Cluster.BindPort = p
		}
	}
	if v := os.Getenv("IM_CLUSTER_ADVERTISE_ADDR"); v != "" {
		cfg.Cluster.AdvertiseAddr = v
	}
	if v := os.Getenv("IM_CLUSTER_ADVERTISE_PORT"); v != "" {
		if p, err := strconv.Atoi(v); err == nil {
			cfg.Cluster.AdvertisePort = p
		}
	}
	if v := os.Getenv("IM_CLUSTER_INTERNAL_URL"); v != "" {
		cfg.Cluster.InternalURL = v
	}
	if v := os.Getenv("IM_CLUSTER_GRPC_ADDR"); v != "" {
		cfg.Cluster.GRPCAddr = v
	}
	if v := os.Getenv("IM_CLUSTER_GRPC_LISTEN_ADDR"); v != "" {
		cfg.Cluster.GRPCListenAddr = v
	}
	if v := os.Getenv("IM_CLUSTER_GRPC_TLS_CERT_FILE"); v != "" {
		cfg.Cluster.GRPCTLSCertFile = v
	}
	if v := os.Getenv("IM_CLUSTER_GRPC_TLS_KEY_FILE"); v != "" {
		cfg.Cluster.GRPCTLSKeyFile = v
	}
	if v := os.Getenv("IM_CLUSTER_GRPC_TLS_CA_FILE"); v != "" {
		cfg.Cluster.GRPCTLSCAFile = v
	}
	if v := os.Getenv("IM_CLUSTER_GRPC_TLS_SERVER_NAME"); v != "" {
		cfg.Cluster.GRPCTLSServerName = v
	}
	if v, ok := os.LookupEnv("IM_CLUSTER_SEEDS"); ok {
		cfg.Cluster.Seeds = splitList(v)
	}
	if v := os.Getenv("IM_CLUSTER_SECRET_KEY"); v != "" {
		cfg.Cluster.SecretKey = v
	}
	if v := os.Getenv("IM_INTERNAL_TOKEN"); v != "" {
		cfg.Cluster.InternalToken = v
	}
	if v := os.Getenv("IM_TOKEN_SECRET"); v != "" {
		cfg.Auth.TokenSecret = v
	}
	if v := os.Getenv("IM_ADMIN_TOKEN_SECRET"); v != "" {
		cfg.Auth.AdminTokenSecret = v
	}
	if v := os.Getenv("IM_TOKEN_TTL"); v != "" {
		cfg.Auth.TokenTTL = v
	}
	if v := os.Getenv("IM_BOOTSTRAP_APP_ID"); v != "" {
		cfg.Auth.BootstrapAppID = v
	}
	if v := os.Getenv("IM_BOOTSTRAP_APP_KEY"); v != "" {
		cfg.Auth.BootstrapAppKey = v
	}
	if v := os.Getenv("IM_BOOTSTRAP_APP_NAME"); v != "" {
		cfg.Auth.BootstrapAppName = v
	}
	if v := os.Getenv("IM_ADMIN_USERNAME"); v != "" {
		cfg.Admin.Username = v
	}
	if v, ok := os.LookupEnv("IM_ADMIN_PASSWORD"); ok {
		cfg.Admin.Password = v
	}
	if v := os.Getenv("IM_ADMIN_TOKEN_TTL"); v != "" {
		cfg.Admin.TokenTTL = v
	}
	if v, ok := os.LookupEnv("IM_ORIGIN_WHITELIST"); ok {
		cfg.CORS.OriginWhitelist = splitList(v)
	}
}

func splitList(v string) []string {
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (c *Config) Validate() error {
	if c.Server.Port <= 0 || c.Server.Port > 65535 {
		return fmt.Errorf("server.port must be between 1 and 65535")
	}
	if strings.TrimSpace(c.Mongo.URI) == "" {
		return fmt.Errorf("mongo.uri is required")
	}
	if strings.TrimSpace(c.Mongo.Database) == "" {
		return fmt.Errorf("mongo.database is required")
	}
	if err := validateSecret("auth.token_secret", c.Auth.TokenSecret, 32); err != nil {
		return err
	}
	if err := validateSecret("auth.admin_token_secret", c.Auth.AdminTokenSecret, 32); err != nil {
		return err
	}
	if strings.TrimSpace(c.Auth.TokenSecret) == strings.TrimSpace(c.Auth.AdminTokenSecret) {
		return fmt.Errorf("auth.admin_token_secret must differ from auth.token_secret")
	}
	if strings.TrimSpace(c.Auth.BootstrapAppKey) != "" {
		if err := validateSecret("auth.bootstrap_app_key", c.Auth.BootstrapAppKey, 16); err != nil {
			return err
		}
	}
	if c.Admin.Password != "" {
		if err := validateSecret("admin.password", c.Admin.Password, 8); err != nil {
			return err
		}
	}
	if err := c.validateCluster(); err != nil {
		return err
	}
	if _, err := c.TokenTTL(); err != nil {
		return err
	}
	if _, err := c.ConnectTimeout(); err != nil {
		return err
	}
	if _, err := c.Location(); err != nil {
		return err
	}
	if _, err := c.AdminTokenTTL(); err != nil {
		return err
	}
	return nil
}

func (c *Config) validateCluster() error {
	if !c.Cluster.Enabled {
		return nil
	}
	if strings.TrimSpace(c.Cluster.NodeID) == "" {
		return fmt.Errorf("cluster.node_id is required when cluster enabled")
	}
	grpcAddr := strings.TrimSpace(c.Cluster.GRPCAddr)
	if grpcAddr == "" {
		return fmt.Errorf("cluster.grpc_addr is required when cluster enabled")
	}
	grpcHost, grpcPortStr, err := net.SplitHostPort(grpcAddr)
	if err != nil || strings.TrimSpace(grpcHost) == "" {
		return fmt.Errorf("cluster.grpc_addr must be host:port")
	}
	grpcPort, err := strconv.Atoi(grpcPortStr)
	if err != nil || grpcPort <= 0 || grpcPort > 65535 {
		return fmt.Errorf("cluster.grpc_addr port must be between 1 and 65535")
	}
	if listenAddr := strings.TrimSpace(c.Cluster.GRPCListenAddr); listenAddr != "" {
		listenHost, listenPortStr, err := net.SplitHostPort(listenAddr)
		if err != nil || strings.TrimSpace(listenHost) == "" {
			return fmt.Errorf("cluster.grpc_listen_addr must be host:port")
		}
		listenPort, err := strconv.Atoi(listenPortStr)
		if err != nil || listenPort <= 0 || listenPort > 65535 {
			return fmt.Errorf("cluster.grpc_listen_addr port must be between 1 and 65535")
		}
	}
	if err := validateClusterGRPCTLS(c.Cluster); err != nil {
		return err
	}
	if strings.TrimSpace(c.Cluster.InternalToken) == "" {
		return fmt.Errorf("cluster.internal_token is required when cluster enabled")
	}
	if len(strings.TrimSpace(c.Cluster.InternalToken)) < 16 {
		return fmt.Errorf("cluster.internal_token must be at least 16 characters")
	}
	if c.Cluster.BindPort <= 0 || c.Cluster.BindPort > 65535 {
		return fmt.Errorf("cluster.bind_port must be between 1 and 65535")
	}
	if c.Cluster.AdvertisePort < 0 || c.Cluster.AdvertisePort > 65535 {
		return fmt.Errorf("cluster.advertise_port must be between 0 and 65535")
	}
	key := strings.TrimSpace(c.Cluster.SecretKey)
	if key == "" {
		return fmt.Errorf("cluster.secret_key is required when cluster enabled")
	}
	switch len(key) {
	case 16, 24, 32:
	default:
		return fmt.Errorf("cluster.secret_key must be 16, 24 or 32 bytes")
	}
	return nil
}

func validateClusterGRPCTLS(c ClusterConfig) error {
	certFile := strings.TrimSpace(c.GRPCTLSCertFile)
	keyFile := strings.TrimSpace(c.GRPCTLSKeyFile)
	caFile := strings.TrimSpace(c.GRPCTLSCAFile)
	if (certFile == "") != (keyFile == "") {
		return fmt.Errorf("cluster.grpc_tls_cert_file and cluster.grpc_tls_key_file must be set together")
	}
	if caFile != "" && certFile == "" {
		return fmt.Errorf("cluster.grpc_tls_ca_file requires cluster.grpc_tls_cert_file and cluster.grpc_tls_key_file")
	}
	if certFile != "" {
		if _, err := tls.LoadX509KeyPair(certFile, keyFile); err != nil {
			return fmt.Errorf("invalid cluster.grpc_tls_cert_file/key_file: %w", err)
		}
	}
	if caFile != "" {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return fmt.Errorf("read cluster.grpc_tls_ca_file: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return fmt.Errorf("cluster.grpc_tls_ca_file contains no valid certificate")
		}
	}
	return nil
}

// validateSecret 校验密钥/口令强度：最小长度且拒绝示例默认值与常见弱值。
func validateSecret(name, value string, minLen int) error {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return fmt.Errorf("%s is required", name)
	}
	lower := strings.ToLower(trimmed)
	weak := map[string]bool{
		"change-me":        true,
		"change-me-admin":  true,
		"change-me-secret": true,
		"admin-secret":     true,
		"secret":           true,
		"password":         true,
		"123456":           true,
		"12345678":         true,
	}
	if weak[lower] || strings.Contains(lower, "change-me") || strings.Contains(lower, "changeme") {
		return fmt.Errorf("%s must not use default/weak value", name)
	}
	if len(trimmed) < minLen {
		return fmt.Errorf("%s must be at least %d characters", name, minLen)
	}
	return nil
}

// Location 解析监控统计时区。
func (c *Config) Location() (*time.Location, error) {
	raw := strings.TrimSpace(c.Server.Timezone)
	if raw == "" {
		raw = "Asia/Shanghai"
	}
	loc, err := time.LoadLocation(raw)
	if err != nil {
		return nil, fmt.Errorf("server.timezone invalid: %q: %w", c.Server.Timezone, err)
	}
	return loc, nil
}

// AdminTokenTTL 解析监控面板 token 有效期。
func (c *Config) AdminTokenTTL() (time.Duration, error) {
	raw := strings.TrimSpace(c.Admin.TokenTTL)
	if raw == "" {
		return 12 * time.Hour, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("admin.token_ttl invalid: %q", c.Admin.TokenTTL)
	}
	return d, nil
}

// TokenTTL 解析客户端 token 有效期。
func (c *Config) TokenTTL() (time.Duration, error) {
	raw := strings.TrimSpace(c.Auth.TokenTTL)
	if raw == "" {
		return 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("auth.token_ttl invalid: %q", c.Auth.TokenTTL)
	}
	return d, nil
}

// ConnectTimeout 解析 MongoDB 连接超时。
func (c *Config) ConnectTimeout() (time.Duration, error) {
	raw := strings.TrimSpace(c.Mongo.ConnectTimeout)
	if raw == "" {
		return 10 * time.Second, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("mongo.connect_timeout invalid: %q", c.Mongo.ConnectTimeout)
	}
	return d, nil
}
