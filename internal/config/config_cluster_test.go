package config

import (
	"strings"
	"testing"
)

func validClusterConfig() *Config {
	cfg := Default()
	cfg.Mongo.URI = "mongodb://localhost:27017"
	cfg.Auth.TokenSecret = "client-token-secret-0123456789abcdef"
	cfg.Auth.AdminTokenSecret = "admin-token-secret-0123456789abcdef"
	cfg.Cluster.Enabled = true
	cfg.Cluster.NodeID = "im-1"
	cfg.Cluster.GRPCAddr = "10.0.0.11:9090"
	cfg.Cluster.InternalToken = "internal-token-0123456789"
	cfg.Cluster.SecretKey = "0123456789abcdef"
	return cfg
}

func TestValidateCluster(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*Config)
		wantErr string
	}{
		{"disabled valid", func(c *Config) { c.Cluster.Enabled = false; c.Cluster.NodeID = "" }, ""},
		{"enabled valid", func(c *Config) {}, ""},
		{"missing node_id", func(c *Config) { c.Cluster.NodeID = " " }, "cluster.node_id"},
		{"missing grpc_addr", func(c *Config) { c.Cluster.GRPCAddr = "" }, "cluster.grpc_addr"},
		{"bad grpc_addr", func(c *Config) { c.Cluster.GRPCAddr = "im-1" }, "cluster.grpc_addr"},
		{"bad grpc_addr port", func(c *Config) { c.Cluster.GRPCAddr = "im-1:70000" }, "cluster.grpc_addr"},
		{"valid grpc_listen_addr", func(c *Config) { c.Cluster.GRPCListenAddr = "0.0.0.0:19090" }, ""},
		{"bad grpc_listen_addr", func(c *Config) { c.Cluster.GRPCListenAddr = "0.0.0.0" }, "cluster.grpc_listen_addr"},
		{"bad grpc_listen_addr host", func(c *Config) { c.Cluster.GRPCListenAddr = ":19090" }, "cluster.grpc_listen_addr"},
		{"bad grpc_listen_addr port", func(c *Config) { c.Cluster.GRPCListenAddr = "0.0.0.0:70000" }, "cluster.grpc_listen_addr"},
		{"tls cert without key", func(c *Config) { c.Cluster.GRPCTLSCertFile = "server.pem" }, "must be set together"},
		{"tls ca without cert", func(c *Config) { c.Cluster.GRPCTLSCAFile = "ca.pem" }, "requires cluster.grpc_tls_cert_file"},
		{"tls missing files", func(c *Config) {
			c.Cluster.GRPCTLSCertFile = "/nonexistent/server.pem"
			c.Cluster.GRPCTLSKeyFile = "/nonexistent/server-key.pem"
		}, "invalid cluster.grpc_tls_cert_file"},
		{"missing internal_token", func(c *Config) { c.Cluster.InternalToken = "" }, "cluster.internal_token"},
		{"short internal_token", func(c *Config) { c.Cluster.InternalToken = "short" }, "cluster.internal_token"},
		{"bad bind port", func(c *Config) { c.Cluster.BindPort = 0 }, "cluster.bind_port"},
		{"bad bind port high", func(c *Config) { c.Cluster.BindPort = 70000 }, "cluster.bind_port"},
		{"bad advertise port", func(c *Config) { c.Cluster.AdvertisePort = -1 }, "cluster.advertise_port"},
		{"missing secret", func(c *Config) { c.Cluster.SecretKey = "" }, "cluster.secret_key"},
		{"valid secret 16", func(c *Config) { c.Cluster.SecretKey = "0123456789abcdef" }, ""},
		{"valid secret 24", func(c *Config) { c.Cluster.SecretKey = "0123456789abcdef01234567" }, ""},
		{"valid secret 32", func(c *Config) { c.Cluster.SecretKey = "0123456789abcdef0123456789abcdef" }, ""},
		{"bad secret", func(c *Config) { c.Cluster.SecretKey = "bad" }, "cluster.secret_key"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validClusterConfig()
			tc.mutate(cfg)
			err := cfg.Validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("expected valid, got %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestClusterEnvOverrides(t *testing.T) {
	clearEnv(t)
	t.Setenv("IM_MONGO_URI", "mongodb://localhost:27017")
	t.Setenv("IM_TOKEN_SECRET", "client-token-secret-0123456789abcdef")
	t.Setenv("IM_ADMIN_TOKEN_SECRET", "admin-token-secret-0123456789abcdef")
	t.Setenv("IM_CLUSTER_ENABLED", "true")
	t.Setenv("IM_CLUSTER_NODE_ID", "im-env-1")
	t.Setenv("IM_CLUSTER_BIND_ADDR", "127.0.0.1")
	t.Setenv("IM_CLUSTER_BIND_PORT", "17946")
	t.Setenv("IM_CLUSTER_ADVERTISE_ADDR", "10.0.0.11")
	t.Setenv("IM_CLUSTER_ADVERTISE_PORT", "17947")
	t.Setenv("IM_CLUSTER_GRPC_ADDR", "10.0.0.11:9090")
	t.Setenv("IM_CLUSTER_GRPC_LISTEN_ADDR", "0.0.0.0:19090")
	t.Setenv("IM_CLUSTER_INTERNAL_URL", "http://10.0.0.11:8081")
	t.Setenv("IM_CLUSTER_SEEDS", "10.0.0.12:7946, 10.0.0.13:7946")
	t.Setenv("IM_CLUSTER_SECRET_KEY", "0123456789abcdef")
	t.Setenv("IM_INTERNAL_TOKEN", "internal-token-0123456789")

	cfg, err := LoadOptional("")
	if err != nil {
		t.Fatalf("load optional: %v", err)
	}
	c := cfg.Cluster
	if !c.Enabled || c.NodeID != "im-env-1" || c.BindAddr != "127.0.0.1" || c.BindPort != 17946 {
		t.Fatalf("unexpected cluster env config: %+v", c)
	}
	if c.AdvertiseAddr != "10.0.0.11" || c.AdvertisePort != 17947 || c.InternalURL != "http://10.0.0.11:8081" {
		t.Fatalf("unexpected advertise config: %+v", c)
	}
	if c.GRPCAddr != "10.0.0.11:9090" || c.GRPCListenAddr != "0.0.0.0:19090" {
		t.Fatalf("unexpected grpc addr: %q listen=%q", c.GRPCAddr, c.GRPCListenAddr)
	}
	if len(c.Seeds) != 2 || c.Seeds[0] != "10.0.0.12:7946" || c.Seeds[1] != "10.0.0.13:7946" {
		t.Fatalf("unexpected seeds: %#v", c.Seeds)
	}
	if c.SecretKey != "0123456789abcdef" || c.InternalToken != "internal-token-0123456789" {
		t.Fatalf("unexpected secrets: %+v", c)
	}
}

func TestClusterGRPCTLSEnvOverrides(t *testing.T) {
	cfg := Default()
	t.Setenv("IM_CLUSTER_GRPC_TLS_CERT_FILE", "/etc/im/server.pem")
	t.Setenv("IM_CLUSTER_GRPC_TLS_KEY_FILE", "/etc/im/server-key.pem")
	t.Setenv("IM_CLUSTER_GRPC_TLS_CA_FILE", "/etc/im/ca.pem")
	t.Setenv("IM_CLUSTER_GRPC_TLS_SERVER_NAME", "im.internal")
	applyEnv(cfg)
	if cfg.Cluster.GRPCTLSCertFile != "/etc/im/server.pem" ||
		cfg.Cluster.GRPCTLSKeyFile != "/etc/im/server-key.pem" ||
		cfg.Cluster.GRPCTLSCAFile != "/etc/im/ca.pem" ||
		cfg.Cluster.GRPCTLSServerName != "im.internal" {
		t.Fatalf("unexpected grpc tls env: %+v", cfg.Cluster)
	}
}
