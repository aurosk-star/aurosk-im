package im

import (
	"context"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/aurosk-star/aurosk-im/internal/imapi"
)

const (
	testAppID  = "heart"
	testAppKey = "test-app-key"
)

var testDBSeq atomic.Int64

type integrationEnv struct {
	store     *Store
	svc       *Service
	auth      *Auth
	hub       *Hub
	rateCfg   *RateLimitStore
	limiter   *RateLimiter
	adminAuth *AdminAuth
	logs      *LogStore
	router    *gin.Engine
	client    *mongo.Client
	dbName    string
}

func requireMongoURI(t *testing.T) string {
	t.Helper()
	uri := os.Getenv("IM_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("IM_TEST_MONGO_URI not set; skipping MongoDB integration test")
	}
	return uri
}

func newIntegrationEnv(t *testing.T, mutate func(*HubOptions)) *integrationEnv {
	t.Helper()
	uri := requireMongoURI(t)
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatalf("connect mongo: %v", err)
	}
	if err := client.Ping(ctx, nil); err != nil {
		_ = client.Disconnect(ctx)
		t.Fatalf("ping mongo: %v", err)
	}
	dbName := fmt.Sprintf("im_test_%d_%d", time.Now().UnixNano(), testDBSeq.Add(1))
	store := newStore(client, dbName)
	if err := store.EnsureIndexes(ctx); err != nil {
		_ = client.Disconnect(ctx)
		t.Fatalf("ensure indexes: %v", err)
	}
	if err := store.BootstrapApp(ctx, testAppID, "Heart", testAppKey); err != nil {
		_ = client.Disconnect(ctx)
		t.Fatalf("bootstrap app: %v", err)
	}
	hubOpts := HubOptions{}
	if mutate != nil {
		mutate(&hubOpts)
	}
	hub := NewHub(hubOpts)
	hub.Start(context.Background())
	auth := NewAuth("integration-token-secret", time.Hour)
	rateCfg := NewRateLimitStore(store)
	limiter := NewRateLimiter(store)
	svc := NewService(store, hub, auth, rateCfg, limiter)
	adminAuth := NewAdminAuth("integration-token-secret", time.Hour, "admin", "admin-pass")
	origin, _ := NewOriginMatcher([]string{"http://localhost:*"})
	logs := NewLogStore(200)
	router := NewRouter(HTTPDeps{
		Store:     store,
		Service:   svc,
		Auth:      auth,
		Hub:       hub,
		Origin:    origin,
		AdminAuth: adminAuth,
		Logs:      logs,
	})

	t.Cleanup(func() {
		hub.Close()
		dropCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = client.Database(dbName).Drop(dropCtx)
		_ = client.Disconnect(dropCtx)
	})
	return &integrationEnv{
		store:     store,
		svc:       svc,
		auth:      auth,
		hub:       hub,
		rateCfg:   rateCfg,
		limiter:   limiter,
		adminAuth: adminAuth,
		logs:      logs,
		router:    router,
		client:    client,
		dbName:    dbName,
	}
}

func seedUser(t *testing.T, env *integrationEnv, uid, nickname string) {
	t.Helper()
	_, err := env.svc.UpsertUser(context.Background(), testAppID, uid, imapi.UserProfile{Nickname: nickname})
	if err != nil {
		t.Fatalf("seed user %s: %v", uid, err)
	}
}

func seedToken(t *testing.T, env *integrationEnv, uid string) string {
	t.Helper()
	resp, err := env.svc.IssueToken(context.Background(), testAppID, uid)
	if err != nil {
		t.Fatalf("issue token %s: %v", uid, err)
	}
	return resp.Token
}

func seedConversation(t *testing.T, env *integrationEnv, uidA, uidB string) *Conversation {
	t.Helper()
	conv, err := env.store.GetOrCreateConversation(context.Background(), testAppID, uidA, uidB)
	if err != nil {
		t.Fatalf("create conversation: %v", err)
	}
	return conv
}
