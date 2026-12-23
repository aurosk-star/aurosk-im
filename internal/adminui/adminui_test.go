package adminui

import (
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func doGet(t *testing.T, target string) *http.Response {
	t.Helper()
	srv := FileServer()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	res := rec.Result()
	t.Cleanup(func() { _ = res.Body.Close() })
	return res
}

func readBody(t *testing.T, res *http.Response) string {
	t.Helper()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return string(body)
}

func TestFileServerIndex(t *testing.T) {
	for _, target := range []string{"/", "/index.html"} {
		res := doGet(t, target)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", target, res.StatusCode)
		}
		text := readBody(t, res)
		if !strings.Contains(text, "Aurosk") {
			t.Errorf("GET %s body should contain Aurosk", target)
		}
		if !strings.Contains(strings.ToLower(text), "<html") {
			t.Errorf("GET %s body should contain HTML", target)
		}
		if ct := res.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
			t.Errorf("GET %s Content-Type = %q, want text/html", target, ct)
		}
	}
}

func TestFileServerSPARoutes(t *testing.T) {
	for _, target := range []string{"/login", "/login/", "/overview", "/overview/", "/groups", "/logs", "/does-not-exist"} {
		res := doGet(t, target)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", target, res.StatusCode)
		}
		text := readBody(t, res)
		if !strings.Contains(text, "Aurosk") || !strings.Contains(text, `id="root"`) {
			t.Errorf("GET %s should return SPA index HTML", target)
		}
		if ct := res.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
			t.Errorf("GET %s Content-Type = %q, want text/html", target, ct)
		}
	}
}

func TestFileServerViteAssets(t *testing.T) {
	index := readBody(t, doGet(t, "/"))
	assetRe := regexp.MustCompile(`/admin/(assets/[^"']+\.(?:js|css))`)
	matches := assetRe.FindAllStringSubmatch(index, -1)
	if len(matches) == 0 {
		t.Fatal("index.html should reference /admin/assets assets")
	}
	seen := map[string]bool{}
	for _, m := range matches {
		asset := "/" + m[1]
		if seen[asset] {
			continue
		}
		seen[asset] = true
		res := doGet(t, asset)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", asset, res.StatusCode)
		}
		if len(readBody(t, res)) == 0 {
			t.Fatalf("GET %s body is empty", asset)
		}
		ct := strings.ToLower(res.Header.Get("Content-Type"))
		if strings.HasSuffix(asset, ".js") && !strings.Contains(ct, "javascript") {
			t.Errorf("GET %s Content-Type = %q, want javascript", asset, ct)
		}
		if strings.HasSuffix(asset, ".css") && !strings.Contains(ct, "css") {
			t.Errorf("GET %s Content-Type = %q, want css", asset, ct)
		}
	}
}

func TestFileServerNotFoundAndNoDirectoryListing(t *testing.T) {
	paths := []string{"/assets/", "/assets/missing.js", "/missing.css"}
	for _, p := range paths {
		res := doGet(t, p)
		text := readBody(t, res)
		if strings.Contains(text, "Index of") {
			t.Errorf("GET %s returned directory listing", p)
		}
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s status = %d, want 404", p, res.StatusCode)
		}
	}
}
