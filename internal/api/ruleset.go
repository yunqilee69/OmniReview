package api

import (
	"net/http"
	"time"

	"github.com/yunqilee69/omnireview/internal/ocr"
)

// handleListBuiltinRules 列出 ocr 内置的语言规则，供面板展示与「复制为我的规则」。
func (s *Server) handleListBuiltinRules(w http.ResponseWriter, r *http.Request) {
	force := r.URL.Query().Get("refresh") == "1"
	rules, err := ocr.ListBuiltin(r.Context(), s.Cfg.OCR.Bin, s.Cfg.OCR.Home, 10*time.Minute, force)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "枚举内置规则失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"count": len(rules),
		"rules": rules,
	})
}
