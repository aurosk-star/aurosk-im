package im

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aurosk-star/aurosk-im/internal/cluster"
	"github.com/aurosk-star/aurosk-im/internal/nodegrpc/nodev1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

func writeTestTLSFiles(t *testing.T) (caFile, serverCert, serverKey, clientCert, clientKey string) {
	t.Helper()
	dir := t.TempDir()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate ca key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "aurosk-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create ca cert: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse ca cert: %v", err)
	}
	caFile = filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0o600); err != nil {
		t.Fatalf("write ca: %v", err)
	}

	writeLeaf := func(name string, serial int64, usage x509.ExtKeyUsage, dns []string, ips []net.IP) (string, string) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatalf("generate %s key: %v", name, err)
		}
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(serial),
			Subject:      pkix.Name{CommonName: name},
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature,
			ExtKeyUsage:  []x509.ExtKeyUsage{usage},
			DNSNames:     dns,
			IPAddresses:  ips,
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
		if err != nil {
			t.Fatalf("create %s cert: %v", name, err)
		}
		keyDER, err := x509.MarshalECPrivateKey(key)
		if err != nil {
			t.Fatalf("marshal %s key: %v", name, err)
		}
		certPath := filepath.Join(dir, name+".pem")
		keyPath := filepath.Join(dir, name+"-key.pem")
		if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
			t.Fatalf("write %s cert: %v", name, err)
		}
		if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
			t.Fatalf("write %s key: %v", name, err)
		}
		return certPath, keyPath
	}
	serverCert, serverKey = writeLeaf("server", 2, x509.ExtKeyUsageServerAuth, []string{"localhost"}, []net.IP{net.ParseIP("127.0.0.1")})
	clientCert, clientKey = writeLeaf("client", 3, x509.ExtKeyUsageClientAuth, nil, nil)
	return caFile, serverCert, serverKey, clientCert, clientKey
}

func TestNodeGRPCServerMTLSAndHealth(t *testing.T) {
	hub := NewHub(HubOptions{PublicURL: "http://node-a:8081", GRPCAddr: "127.0.0.1:19001", InternalToken: testInternalToken})
	defer hub.Close()
	ca, serverCert, serverKey, clientCert, clientKey := writeTestTLSFiles(t)

	srv, err := NewNodeGRPCServerWithOptions(hub, NodeGRPCOptions{
		InternalToken: testInternalToken,
		TLSCertFile:   serverCert,
		TLSKeyFile:    serverKey,
		TLSCAFile:     ca,
	})
	if err != nil {
		t.Fatalf("create mtls server: %v", err)
	}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = srv.Serve(lis) }()
	defer srv.Stop()

	rpc := newNodeRPCClient(GRPCClientOptions{
		TLSCertFile:   clientCert,
		TLSKeyFile:    clientKey,
		TLSCAFile:     ca,
		TLSServerName: "localhost",
	})
	defer rpc.close()
	conn, err := rpc.conn(lis.Addr().String())
	if err != nil {
		t.Fatalf("dial mtls: %v", err)
	}
	res, err := nodev1.NewNodeServiceClient(conn).GetNodeInfo(internalTokenCtx(testInternalToken), &nodev1.GetNodeInfoRequest{})
	if err != nil || res.GetNode().GetInstanceId() != hub.InstanceID() {
		t.Fatalf("mtls get node info res=%v err=%v", res, err)
	}
	// 健康检查不携带内部令牌也应返回 SERVING。
	healthRes, err := healthpb.NewHealthClient(conn).Check(context.Background(), &healthpb.HealthCheckRequest{})
	if err != nil || healthRes.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("health check res=%v err=%v", healthRes, err)
	}

	// 未携带客户端证书时 mTLS 握手应失败。
	noClientCreds, err := buildClientTransportCredentials(GRPCClientOptions{TLSCAFile: ca, TLSServerName: "localhost"})
	if err != nil {
		t.Fatalf("build no-client creds: %v", err)
	}
	noClientConn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(noClientCreds))
	if err != nil {
		t.Fatalf("dial no-client: %v", err)
	}
	defer noClientConn.Close()
	if _, err := nodev1.NewNodeServiceClient(noClientConn).GetNodeInfo(internalTokenCtx(testInternalToken), &nodev1.GetNodeInfoRequest{}); err == nil {
		t.Fatal("expected mTLS handshake failure without client certificate")
	}
}

func TestNodeGRPCInvalidTLSAndPrune(t *testing.T) {
	hub := NewHub(HubOptions{PublicURL: "http://node-a:8081"})
	defer hub.Close()
	if _, err := NewNodeGRPCServerWithOptions(hub, NodeGRPCOptions{InternalToken: testInternalToken, TLSCertFile: "only-cert.pem"}); err == nil {
		t.Fatal("expected cert/key mismatch error")
	}
	if _, err := NewNodeGRPCServerWithOptions(hub, NodeGRPCOptions{InternalToken: testInternalToken, TLSCertFile: "/nonexistent/cert.pem", TLSKeyFile: "/nonexistent/key.pem"}); err == nil {
		t.Fatal("expected invalid cert file error")
	}
	if _, err := buildClientTransportCredentials(GRPCClientOptions{TLSCertFile: "only-cert.pem"}); err == nil {
		t.Fatal("expected client cert/key mismatch error")
	}
	if _, err := buildClientTransportCredentials(GRPCClientOptions{TLSCAFile: "/nonexistent/ca.pem"}); err == nil {
		t.Fatal("expected missing ca error")
	}

	bad := newNodeRPCClient(GRPCClientOptions{TLSCAFile: "/nonexistent/ca.pem"})
	if _, err := bad.client("127.0.0.1:1"); err == nil {
		t.Fatal("expected cached init error")
	}
	bad.close()

	ok := newNodeRPCClient()
	defer ok.close()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer lis.Close()
	if _, err := ok.conn(lis.Addr().String()); err != nil {
		t.Fatalf("dial: %v", err)
	}
	ok.mu.Lock()
	count := len(ok.conns)
	ok.mu.Unlock()
	if count != 1 {
		t.Fatalf("pool size = %d, want 1", count)
	}
	ok.prune(map[string]struct{}{})
	ok.mu.Lock()
	count = len(ok.conns)
	ok.mu.Unlock()
	if count != 0 {
		t.Fatalf("pool size after prune = %d, want 0", count)
	}
}

func TestNodeGRPCPlainServerAndPruneHub(t *testing.T) {
	fc := &fakeCluster{self: "node-a", nodes: []cluster.Node{
		{NodeID: "node-a", GRPCAddr: "127.0.0.1:19001", Status: "alive", Local: true},
		{NodeID: "node-b", GRPCAddr: "127.0.0.1:19002", Status: "alive"},
	}}
	hub := NewHub(HubOptions{Cluster: fc, InternalToken: testInternalToken})
	defer hub.Close()
	hub.pruneRPCConns()

	srv := NewNodeGRPCServer(hub, testInternalToken)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = srv.Serve(lis) }()
	defer srv.Stop()
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	if _, err := healthpb.NewHealthClient(conn).Check(context.Background(), &healthpb.HealthCheckRequest{}); err != nil {
		t.Fatalf("plain health check: %v", err)
	}
}
