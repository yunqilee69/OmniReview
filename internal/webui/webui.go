// Package webui 内嵌管理面板。
//
// 前端源码在仓库的 web/ 目录（React 18 + antd 5 + TypeScript + Vite），
// `npm run build` 产物直接落到本包的 dist/，再由 go:embed 打进二进制。
//
// 两条构建路径，都不需要在运行期装 Node：
//   - 常规：`make web && make build`（dist 已提交进仓库，Go 侧无需 Node 也能编译）
//   - 镜像：根目录 Dockerfile 用 node 阶段重建 dist，保证镜像与源码一致
//   - 离线/内网：docker/Dockerfile.prebuilt 直接用提交好的 dist，连 node 基础镜像都不需要
package webui

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed dist
var distFS embed.FS

// Handler 返回面板的静态资源处理器（SPA 语义：未知路径回落到 index.html）。
func Handler() http.Handler {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		return http.NotFoundHandler()
	}
	fileServer := http.FileServer(http.FS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p == "" {
			serveIndex(w, sub)
			return
		}
		if _, err := fs.Stat(sub, p); err != nil {
			// 未知路径交给前端路由
			serveIndex(w, sub)
			return
		}
		// 静态资源允许缓存，index.html 不允许（否则升级后拿到旧页面）
		if strings.HasPrefix(p, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=3600")
		}
		fileServer.ServeHTTP(w, r)
	})
}

func serveIndex(w http.ResponseWriter, sub fs.FS) {
	b, err := fs.ReadFile(sub, "index.html")
	if err != nil {
		http.Error(w, "面板资源缺失", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(b)
}
