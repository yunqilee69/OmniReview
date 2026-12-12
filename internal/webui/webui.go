// Package webui 内嵌管理面板。
//
// 刻意不引入前端构建链：面板只有三页（项目配置 / 审查历史 / 任务详情），
// 内嵌原生 JS 足够，换来的是镜像里不需要 Node，也没有「今天 npm 装不上」的风险。
// 后端 API 是稳定契约，将来要换成 React SPA 只需替换 dist/ 目录。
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
