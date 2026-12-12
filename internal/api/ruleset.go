package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/yunqilee69/omnireview/internal/ocr"
	"github.com/yunqilee69/omnireview/internal/review"
	"github.com/yunqilee69/omnireview/internal/store"
)

// ---------- 规则库（全局，配置页维护） ----------

func (s *Server) handleListRuleSets(w http.ResponseWriter, r *http.Request) {
	rs, err := s.Store.ListRuleSets(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if rs == nil {
		rs = []store.RuleSet{}
	}
	writeJSON(w, http.StatusOK, rs)
}

type ruleSetReq struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	PathGlob        string `json:"path_glob"`
	Content         string `json:"content"`
	MergeSystemRule *bool  `json:"merge_system_rule"`
	Enabled         *bool  `json:"enabled"`
	Note            string `json:"note"`
}

func (s *Server) handleUpsertRuleSet(w http.ResponseWriter, r *http.Request) {
	var req ruleSetReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		writeErr(w, http.StatusBadRequest, "name 必填")
		return
	}
	if strings.TrimSpace(req.Content) == "" {
		writeErr(w, http.StatusBadRequest, "规则内容不能为空")
		return
	}
	glob := strings.TrimSpace(req.PathGlob)
	if glob == "" {
		glob = "**/*"
	}
	rs := &store.RuleSet{
		ID: req.ID, Name: strings.TrimSpace(req.Name), PathGlob: glob,
		Content: req.Content, Note: req.Note,
		MergeSystemRule: true, Enabled: true,
	}
	if req.MergeSystemRule != nil {
		rs.MergeSystemRule = *req.MergeSystemRule
	}
	if req.Enabled != nil {
		rs.Enabled = *req.Enabled
	}
	if rs.ID == "" {
		rs.ID = review.NewID("rule_")
	}
	if err := s.Store.UpsertRuleSet(r.Context(), rs); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	got, _ := s.Store.GetRuleSet(r.Context(), rs.ID)
	writeJSON(w, http.StatusOK, got)
}

func (s *Server) handleDeleteRuleSet(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.DeleteRuleSet(r.Context(), chi.URLParam(r, "id")); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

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

// handlePreviewRules 预览「项目最终会传给 ocr 的 rule.json」，
// 让用户在选择规则库之后能确认合成结果，而不是等到审查跑完才发现没生效。
func (s *Server) handlePreviewRules(w http.ResponseWriter, r *http.Request) {
	proj, err := s.Store.GetProject(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		notFoundOr(w, err)
		return
	}
	var ids []string
	raw := strings.TrimSpace(proj.RuleSetIDs)
	if raw != "" && raw != "[]" {
		if jerr := json.Unmarshal([]byte(raw), &ids); jerr != nil {
			writeErr(w, http.StatusBadRequest, "项目的规则库选择格式错误")
			return
		}
	}
	var entries []map[string]any
	for _, id := range ids {
		rs, gerr := s.Store.GetRuleSet(r.Context(), id)
		if gerr != nil || !rs.Enabled {
			continue
		}
		entries = append(entries, map[string]any{
			"id": rs.ID, "name": rs.Name, "path": rs.PathGlob,
			"merge_system_rule": rs.MergeSystemRule,
			"content_bytes":     len(rs.Content),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"applied": len(entries) > 0,
		"entries": entries,
		"note": "applied=false 表示不传 --rule，改用仓库里的 .opencodereview/rule.json" +
			"（内置语言规则始终按文件类型自动生效，不需要在这里配）",
	})
}

var _ = strconv.Itoa
