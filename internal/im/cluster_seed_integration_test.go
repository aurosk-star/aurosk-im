package im

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAdminClusterSeedsHTTP(t *testing.T) {
	env := newIntegrationEnv(t, nil)

	loginBody, _ := json.Marshal(map[string]string{"username": "admin", "password": "admin-pass"})
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/admin/v1/login", bytes.NewReader(loginBody))
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("admin login = %d body=%s", w.Code, w.Body.String())
	}
	var loginResp struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &loginResp); err != nil || loginResp.Data.Token == "" {
		t.Fatalf("parse login token: %v body=%s", err, w.Body.String())
	}
	authHeader := "Bearer " + loginResp.Data.Token

	// 初始为空。
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/admin/v1/cluster/seeds", nil)
	req.Header.Set("Authorization", authHeader)
	env.router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list seeds = %d body=%s", w.Code, w.Body.String())
	}

	// 非法地址返回 400。
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/admin/v1/cluster/seeds", bytes.NewBufferString(`{"address":"bad"}`))
	req.Header.Set("Authorization", authHeader)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("add invalid seed = %d body=%s", w.Code, w.Body.String())
	}

	// 新增成功。
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/admin/v1/cluster/seeds", bytes.NewBufferString(`{"address":"192.168.1.21:17946"}`))
	req.Header.Set("Authorization", authHeader)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("add seed = %d body=%s", w.Code, w.Body.String())
	}

	// 删除成功，再次删除返回 404。
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodDelete, "/api/admin/v1/cluster/seeds?address=192.168.1.21:17946", nil)
	req.Header.Set("Authorization", authHeader)
	env.router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("delete seed = %d body=%s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodDelete, "/api/admin/v1/cluster/seeds?address=192.168.1.21:17946", nil)
	req.Header.Set("Authorization", authHeader)
	env.router.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("delete missing seed = %d body=%s", w.Code, w.Body.String())
	}
}
