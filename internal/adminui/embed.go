package adminui

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var distFS embed.FS

// FileServer 返回内置管理后台（admin-web Vite SPA 构建产物）的静态文件服务。
// dist 目录由 admin-web 执行 `npm run build` 后复制而来；
// 请求 /admin/* 时由上层 StripPrefix("/admin") 后进入这里。
// 静态资源直接返回；无扩展名的前端路由回退到 index.html，由 React Router 处理。
func FileServer() http.Handler {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic(err)
	}
	fileServer := http.FileServer(http.FS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clean := path.Clean("/" + r.URL.Path)
		if clean == "/" || clean == "/index.html" {
			serveFile(w, r, sub, "index.html")
			return
		}
		name := strings.TrimPrefix(clean, "/")
		info, err := fs.Stat(sub, name)
		if err == nil && !info.IsDir() {
			fileServer.ServeHTTP(w, r)
			return
		}
		// 目录路径或缺失的静态资源直接 404，避免目录列表与错误 MIME。
		if (err == nil && info.IsDir()) || path.Ext(clean) != "" {
			http.NotFound(w, r)
			return
		}
		// SPA 路由回退到 index.html。
		serveFile(w, r, sub, "index.html")
	})
}

func serveFile(w http.ResponseWriter, r *http.Request, sub fs.FS, name string) {
	data, err := fs.ReadFile(sub, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}
