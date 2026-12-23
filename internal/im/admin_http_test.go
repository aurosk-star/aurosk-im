package im

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func newAdminRouterForTest() *gin.Engine {
	gin.SetMode(gin.TestMode)
	auth := NewAuth("shared-secret", time.Hour)
	adminAuth := NewAdminAuth("shared-secret", time.Hour, "admin", "admin-pass")
	return NewRouter(HTTPDeps{Auth: auth, AdminAuth: adminAuth})
}

func TestAdminUIRoutesAndStaticAssets(t *testing.T) {
	router := newAdminRouterForTest()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/admin/" {
		t.Fatalf("GET / = %d location=%q, want 302 /admin/", rec.Code, rec.Header().Get("Location"))
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/admin", nil)
	router.ServeHTTP(rec, req)
	if (rec.Code != http.StatusFound && rec.Code != http.StatusMovedPermanently) || rec.Header().Get("Location") != "/admin/" {
		t.Fatalf("GET /admin = %d location=%q, want redirect to /admin/", rec.Code, rec.Header().Get("Location"))
	}

	for _, path := range []string{"/admin/", "/admin/index.html", "/admin/overview", "/admin/login"} {
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, path, nil)
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", path, rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "Aurosk") || !strings.Contains(strings.ToLower(body), "<html") {
			t.Errorf("GET %s body is not admin index: %q", path, body)
		}
	}

	// 从导出的 index.html 中解析 Vite 静态资源路径并验证可访问。
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/admin/", nil)
	router.ServeHTTP(rec, req)
	assetRe := regexp.MustCompile(`/admin/(assets/[^"']+\.(?:js|css))`)
	matches := assetRe.FindAllStringSubmatch(rec.Body.String(), -1)
	if len(matches) == 0 {
		t.Fatal("admin index should reference /admin/assets assets")
	}
	seen := map[string]bool{}
	for _, m := range matches {
		path := "/admin/" + m[1]
		if seen[path] {
			continue
		}
		seen[path] = true
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, path, nil)
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", path, rec.Code)
		}
		ct := strings.ToLower(rec.Header().Get("Content-Type"))
		if strings.HasSuffix(path, ".js") && !strings.Contains(ct, "javascript") {
			t.Fatalf("GET %s ct=%q, want javascript", path, ct)
		}
		if strings.HasSuffix(path, ".css") && !strings.Contains(ct, "css") {
			t.Fatalf("GET %s ct=%q, want css", path, ct)
		}
	}
}

func TestAdminHTTPLoginValidation(t *testing.T) {
	router := newAdminRouterForTest()

	rec, _ := doReq(t, router, http.MethodPost, "/api/admin/v1/login", nil, "{bad")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad json login = %d, want 400", rec.Code)
	}
	rec, _ = doReq(t, router, http.MethodPost, "/api/admin/v1/login", nil, map[string]string{})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty login = %d, want 400", rec.Code)
	}
	rec, _ = doReq(t, router, http.MethodPost, "/api/admin/v1/login", nil, map[string]string{
		"username": "admin", "password": "wrong",
	})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password = %d, want 401", rec.Code)
	}

	rec, envResp := doReq(t, router, http.MethodPost, "/api/admin/v1/login", nil, map[string]string{
		"username": "admin", "password": "admin-pass",
	})
	if rec.Code != http.StatusOK || envResp.Code != 0 {
		t.Fatalf("admin login = %d %s", rec.Code, rec.Body.String())
	}
	data := decodeData[map[string]any](t, envResp)
	if data["role"] != AdminRoleSuper || data["token"] == "" || data["app_id"] != "" {
		t.Fatalf("unexpected login data: %+v", data)
	}

	// 未带 token。
	rec, _ = doReq(t, router, http.MethodGet, "/api/admin/v1/apps", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token = %d, want 401", rec.Code)
	}
	// 非法 scheme / 空 token。
	rec, _ = doReq(t, router, http.MethodGet, "/api/admin/v1/apps", map[string]string{"Authorization": "Basic abc"}, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("basic auth = %d, want 401", rec.Code)
	}
	rec, _ = doReq(t, router, http.MethodGet, "/api/admin/v1/apps", map[string]string{"Authorization": "Bearer "}, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("empty bearer = %d, want 401", rec.Code)
	}
	// 客户端 token 不能访问管理 API。
	clientAuth := NewAuth("shared-secret", time.Hour)
	clientToken, _, _ := clientAuth.IssueToken("app1", "u1")
	rec, _ = doReq(t, router, http.MethodGet, "/api/admin/v1/apps", authHeader(clientToken), nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("client token on admin api = %d, want 401", rec.Code)
	}
	// 管理员 token 解析通过（store 为空，不访问数据接口）。
	rec, envResp = doReq(t, router, http.MethodGet, "/api/admin/v1/nodes", authHeader(data["token"].(string)), nil)
	if rec.Code != http.StatusOK || envResp.Code != 0 {
		t.Fatalf("admin nodes = %d %s", rec.Code, rec.Body.String())
	}
	nodes := decodeData[map[string]any](t, envResp)
	if nodes["total"].(float64) != 0 {
		t.Errorf("expected 0 nodes with nil hub, got %+v", nodes)
	}
}

func TestAdminHTTPWithoutCredentialsConfigured(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := NewRouter(HTTPDeps{
		AdminAuth: NewAdminAuth("secret", time.Hour, "admin", ""),
	})
	rec, _ := doReq(t, router, http.MethodPost, "/api/admin/v1/login", nil, map[string]string{
		"username": "admin", "password": "",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("credentials disabled = %d, want 400", rec.Code)
	}
	// 未提供任何凭证。
	rec, _ = doReq(t, router, http.MethodPost, "/api/admin/v1/login", nil, map[string]string{"app_id": "a"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing app key = %d, want 400", rec.Code)
	}
}

func TestAdminStaticFileHeadersAndFallback(t *testing.T) {
	router := newAdminRouterForTest()
	// Vite SPA：无扩展名的未知前端路由回退到 index.html。
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/admin/anything/else", nil)
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("spa fallback = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Aurosk") {
		t.Errorf("spa fallback body should be index.html")
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("missing security header X-Content-Type-Options")
	}

	// 缺失的静态资源应返回 404，且不暴露目录列表。
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/admin/assets/missing.js", nil)
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing asset = %d, want 404", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "Index of") {
		t.Errorf("missing asset should not expose directory listing")
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("missing security header X-Content-Type-Options")
	}
}
