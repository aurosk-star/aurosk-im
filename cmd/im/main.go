package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"google.golang.org/grpc"

	"github.com/aurosk-star/aurosk-im/internal/cluster"
	"github.com/aurosk-star/aurosk-im/internal/config"
	"github.com/aurosk-star/aurosk-im/internal/im"
)

func main() {
	// 将 slog 同时输出到 stdout 与内存日志缓冲区，供管理端实时查看。
	slog.SetDefault(slog.New(im.NewLogHandler(
		slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}),
		im.DefaultLogStore,
	)))
	defaultConfig := os.Getenv("IM_CONFIG")
	if defaultConfig == "" {
		defaultConfig = "config/im.yaml"
	}
	configPath := flag.String("config", defaultConfig, "IM 配置文件路径（可为空，使用环境变量）")
	flag.Parse()

	if err := run(*configPath); err != nil {
		slog.Error("aurosk-im exited with error", "error", err)
		os.Exit(1)
	}
}

func run(configPath string) error {
	cfg, err := config.LoadOptional(configPath)
	if err != nil {
		return err
	}
	ttl, err := cfg.TokenTTL()
	if err != nil {
		return err
	}
	connectTimeout, err := cfg.ConnectTimeout()
	if err != nil {
		return err
	}
	loc, err := cfg.Location()
	if err != nil {
		return err
	}
	adminTTL, err := cfg.AdminTokenTTL()
	if err != nil {
		return err
	}
	if os.Getenv("IM_GIN_MODE") != "debug" {
		gin.SetMode(gin.ReleaseMode)
	}

	connectCtx, cancelConnect := context.WithTimeout(context.Background(), connectTimeout)
	store, err := im.Connect(connectCtx, cfg.Mongo.URI, cfg.Mongo.Database)
	cancelConnect()
	if err != nil {
		return fmt.Errorf("connect IM mongo: %w", err)
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = store.Close(closeCtx)
	}()

	initCtx, cancelInit := context.WithTimeout(context.Background(), 15*time.Second)
	if err := store.EnsureIndexes(initCtx); err != nil {
		cancelInit()
		return fmt.Errorf("ensure indexes: %w", err)
	}
	if cfg.Auth.BootstrapAppID != "" && cfg.Auth.BootstrapAppKey != "" {
		if err := store.BootstrapApp(initCtx, cfg.Auth.BootstrapAppID, cfg.Auth.BootstrapAppName, cfg.Auth.BootstrapAppKey); err != nil {
			cancelInit()
			return fmt.Errorf("bootstrap app: %w", err)
		}
		slog.Info("IM bootstrap app ensured", "app_id", cfg.Auth.BootstrapAppID)
	}
	cancelInit()

	var clusterMgr *cluster.Manager
	var clusterIface im.Cluster
	if cfg.Cluster.Enabled {
		initialSeeds := cfg.Cluster.Seeds
		seedCtx, cancelSeedCtx := context.WithTimeout(context.Background(), 5*time.Second)
		initialized, initErr := store.ClusterSeedsInitialized(seedCtx)
		if initErr != nil {
			slog.Warn("check cluster seeds initialization failed", "error", initErr)
		}
		if initErr == nil && !initialized {
			imported := 0
			for _, addr := range cfg.Cluster.Seeds {
				addr = strings.TrimSpace(addr)
				if addr == "" {
					continue
				}
				if _, err := store.AddClusterSeed(seedCtx, addr, "config"); err != nil {
					slog.Warn("migrate cluster seed failed", "address", addr, "error", err)
					continue
				}
				imported++
			}
			// 仅在配置了非空 seeds 且成功导入后标记初始化，避免空配置把初始化标志永久置位，
			// 导致后续在配置文件中补充 seeds 时不再被导入。
			if imported > 0 {
				if err := store.MarkClusterSeedsInitialized(seedCtx); err != nil {
					slog.Warn("mark cluster seeds initialized failed", "error", err)
				}
			} else {
				slog.Info("cluster seeds not initialized: no seeds configured; add seeds in config or admin")
			}
		}
		if dbSeeds, err := store.ListClusterSeeds(seedCtx); err != nil {
			slog.Warn("load cluster seeds failed", "error", err)
		} else if len(dbSeeds) > 0 {
			initialSeeds = make([]string, 0, len(dbSeeds))
			for _, seed := range dbSeeds {
				initialSeeds = append(initialSeeds, seed.Address)
			}
		}
		cancelSeedCtx()

		clusterMgr, err = cluster.New(cluster.Options{
			NodeID:        cfg.Cluster.NodeID,
			BindAddr:      cfg.Cluster.BindAddr,
			BindPort:      cfg.Cluster.BindPort,
			AdvertiseAddr: cfg.Cluster.AdvertiseAddr,
			AdvertisePort: cfg.Cluster.AdvertisePort,
			GRPCAddr:      cfg.Cluster.GRPCAddr,
			InternalURL:   cfg.Cluster.InternalURL,
			PublicBaseURL: cfg.Server.PublicBaseURL,
			PublicWSURL:   cfg.Server.PublicWSURL,
			Version:       "0.1.0",
			Seeds:         initialSeeds,
			SecretKey:     cfg.Cluster.SecretKey,
		})
		if err != nil {
			return fmt.Errorf("start cluster membership: %w", err)
		}
		clusterIface = clusterMgr
		defer func() {
			if leaveErr := clusterMgr.Leave(); leaveErr != nil {
				slog.Warn("cluster leave error", "error", leaveErr)
			}
		}()

		seedSyncCtx, cancelSeedSync := context.WithCancel(context.Background())
		defer cancelSeedSync()
		go func() {
			ticker := time.NewTicker(5 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-seedSyncCtx.Done():
					return
				case <-ticker.C:
					qctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					list, listErr := store.ListClusterSeeds(qctx)
					cancel()
					if listErr != nil {
						slog.Warn("sync cluster seeds failed", "error", listErr)
						continue
					}
					addresses := make([]string, 0, len(list))
					for _, seed := range list {
						addresses = append(addresses, seed.Address)
					}
					clusterMgr.SyncSeeds(addresses)
				}
			}
		}()

		slog.Info("IM cluster membership started",
			"node_id", cfg.Cluster.NodeID,
			"bind_addr", cfg.Cluster.BindAddr,
			"bind_port", cfg.Cluster.BindPort,
			"grpc_addr", cfg.Cluster.GRPCAddr,
			"seeds", initialSeeds,
		)
	}

	hub := im.NewHub(im.HubOptions{
		Presence:          store,
		Cluster:           clusterIface,
		PublicURL:         cfg.Server.PublicBaseURL,
		PublicWSURL:       cfg.Server.PublicWSURL,
		Version:           "0.1.0",
		GRPCAddr:          cfg.Cluster.GRPCAddr,
		InternalToken:     cfg.Cluster.InternalToken,
		GRPCTLSCertFile:   cfg.Cluster.GRPCTLSCertFile,
		GRPCTLSKeyFile:    cfg.Cluster.GRPCTLSKeyFile,
		GRPCTLSCAFile:     cfg.Cluster.GRPCTLSCAFile,
		GRPCTLSServerName: cfg.Cluster.GRPCTLSServerName,
	})
	auth := im.NewAuth(cfg.Auth.TokenSecret, ttl)
	adminAuth := im.NewAdminAuth(cfg.Auth.AdminTokenSecret, adminTTL, cfg.Admin.Username, cfg.Admin.Password)
	rateStore := im.NewRateLimitStore(store)
	limiter := im.NewRateLimiter(store)
	svc := im.NewService(store, hub, auth, rateStore, limiter)
	svc.SetLocation(loc)
	metrics := im.NewMetrics()
	loginGuard := im.NewLoginGuard(store)

	origin, err := im.NewOriginMatcher(cfg.CORS.OriginWhitelist)
	if err != nil {
		return fmt.Errorf("invalid cors.origin_whitelist: %w", err)
	}
	router := im.NewRouter(im.HTTPDeps{
		Store:         store,
		Service:       svc,
		Auth:          auth,
		Hub:           hub,
		Origin:        origin,
		AdminAuth:     adminAuth,
		LoginGuard:    loginGuard,
		Metrics:       metrics,
		Logs:          im.DefaultLogStore,
		MetricsToken:  cfg.Server.MetricsToken,
		InternalToken: cfg.Cluster.InternalToken,
	})
	hub.Start(context.Background())

	var grpcSrv *grpc.Server
	if cfg.Cluster.Enabled {
		listenAddr := strings.TrimSpace(cfg.Cluster.GRPCListenAddr)
		if listenAddr == "" {
			listenAddr = strings.TrimSpace(cfg.Cluster.GRPCAddr)
		}
		grpcLis, err := net.Listen("tcp", listenAddr)
		if err != nil {
			return fmt.Errorf("listen cluster grpc %s: %w", listenAddr, err)
		}
		grpcSrv, err = im.NewNodeGRPCServerWithOptions(hub, im.NodeGRPCOptions{
			InternalToken: cfg.Cluster.InternalToken,
			TLSCertFile:   cfg.Cluster.GRPCTLSCertFile,
			TLSKeyFile:    cfg.Cluster.GRPCTLSKeyFile,
			TLSCAFile:     cfg.Cluster.GRPCTLSCAFile,
		})
		if err != nil {
			_ = grpcLis.Close()
			return fmt.Errorf("create cluster grpc server: %w", err)
		}
		go func() {
			slog.Info("IM cluster grpc listening",
				"listen", grpcLis.Addr().String(),
				"advertise", cfg.Cluster.GRPCAddr,
				"tls", strings.TrimSpace(cfg.Cluster.GRPCTLSCertFile) != "",
			)
			if err := grpcSrv.Serve(grpcLis); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
				slog.Error("cluster grpc serve error", "error", err)
			}
		}()
	}

	srv := &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.Server.Port),
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	errCh := make(chan error, 1)
	go func() {
		slog.Info("aurosk-im listening",
			"addr", srv.Addr,
			"public_base_url", cfg.Server.PublicBaseURL,
			"public_ws_url", cfg.Server.PublicWSURL,
			"cluster_enabled", cfg.Cluster.Enabled,
			"instance_id", hub.InstanceID(),
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	sigCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	select {
	case <-sigCtx.Done():
		slog.Info("aurosk-im shutting down")
	case err := <-errCh:
		hub.Close()
		return fmt.Errorf("listen: %w", err)
	}

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelShutdown()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Warn("http server shutdown error", "error", err)
	}
	if grpcSrv != nil {
		grpcSrv.GracefulStop()
	}
	hub.Close()
	slog.Info("aurosk-im stopped")
	return nil
}
