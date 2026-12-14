package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/yunqilee69/omnireview/internal/ocr"
	"github.com/yunqilee69/omnireview/internal/store"
)

func (s *Server) handleListProjectRules(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, err := s.Store.GetProject(r.Context(), id); err != nil {
		notFoundOr(w, err)
		return
	}
	rules, err := s.Store.ListProjectRules(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rules)
}

type projectRuleReq struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	PathGlob        string `json:"path_glob"`
	Content         string `json:"content"`
	MergeSystemRule *bool  `json:"merge_system_rule"`
	Enabled         *bool  `json:"enabled"`
	Note            string `json:"note"`
}

func (s *Server) handleUpsertProjectRule(w http.ResponseWriter, r *http.Request) {
	pid := chi.URLParam(r, "id")
	if _, err := s.Store.GetProject(r.Context(), pid); err != nil {
		notFoundOr(w, err)
		return
	}
	var req projectRuleReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	rule, err := normalizeProjectRule(pid, req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	got, err := s.Store.UpsertProjectRule(r.Context(), rule)
	if err != nil {
		notFoundOr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, got)
}

func (s *Server) handleDeleteProjectRule(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.DeleteProjectRule(r.Context(), chi.URLParam(r, "id"), chi.URLParam(r, "ruleID")); err != nil {
		notFoundOr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

type exportRulesReq struct {
	IDs []string `json:"ids"`
}

// handleExportProjectRules 只导出请求里点名的条目。
// ids 为空直接拒绝：不勾选不能变成「把这个项目的规则一次性全倒出去」。
func (s *Server) handleExportProjectRules(w http.ResponseWriter, r *http.Request) {
	pid := chi.URLParam(r, "id")
	if _, err := s.Store.GetProject(r.Context(), pid); err != nil {
		notFoundOr(w, err)
		return
	}
	var req exportRulesReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var ids []string
	for _, id := range req.IDs {
		id = strings.TrimSpace(id)
		if id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		writeErr(w, http.StatusBadRequest, "请先勾选要导出的规则")
		return
	}
	pack, err := s.Store.ExportProjectRules(r.Context(), pid, ids)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(pack.Rules) == 0 {
		writeErr(w, http.StatusBadRequest, "勾选的规则不存在或不属于这个项目")
		return
	}
	writeJSON(w, http.StatusOK, pack)
}

// handleImportProjectRules 把快照追加进这个项目。整包先校验，
// 有一条结构不对就整包拒绝，避免导入一半才发现 ocr 会静默忽略。
func (s *Server) handleImportProjectRules(w http.ResponseWriter, r *http.Request) {
	pid := chi.URLParam(r, "id")
	if _, err := s.Store.GetProject(r.Context(), pid); err != nil {
		notFoundOr(w, err)
		return
	}
	var pack store.RulePack
	if err := json.NewDecoder(r.Body).Decode(&pack); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(pack.Rules) == 0 {
		writeErr(w, http.StatusBadRequest, "规则包是空的")
		return
	}
	for i := range pack.Rules {
		e := &pack.Rules[i]
		req := projectRuleReq{
			Name: e.Name, PathGlob: e.PathGlob, Content: e.Content, Note: e.Note,
			MergeSystemRule: &e.MergeSystemRule, Enabled: &e.Enabled,
		}
		rule, err := normalizeProjectRule(pid, req)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		e.Name = rule.Name
		e.PathGlob = rule.PathGlob
		e.Content = rule.Content
		e.MergeSystemRule = rule.MergeSystemRule
		e.Enabled = rule.Enabled
	}
	n, err := s.Store.ImportProjectRules(r.Context(), pid, pack)
	if err != nil {
		notFoundOr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"imported": n})
}

// handlePreviewRules 预览这个项目最终会传给 ocr 的规则。
//
// 这里必须和 composeRules 的说辞一致：面板上「我的规则生效了吗」全靠它。
// 只列启用的项目规则——停用的不会进 --rule；旧字段 rules_json 还有残留时
// 也要算进去，否则会显示「不传 --rule」，而 worker 照样把它塞进去。
func (s *Server) handlePreviewRules(w http.ResponseWriter, r *http.Request) {
	pid := chi.URLParam(r, "id")
	proj, err := s.Store.GetProject(r.Context(), pid)
	if err != nil {
		notFoundOr(w, err)
		return
	}
	rules, err := s.Store.ListProjectRules(r.Context(), pid)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	entries := []map[string]any{}
	for _, rs := range rules {
		if !rs.Enabled {
			continue
		}
		entries = append(entries, map[string]any{
			"id": rs.ID, "name": rs.Name, "path": rs.PathGlob,
			"merge_system_rule": rs.MergeSystemRule,
			"content_bytes":     len(rs.Content),
			"source":            "project_rule",
		})
	}

	// 旧字段还在：要么没迁完，要么结构坏到迁不动。
	// 两种情况 composeRules 都会读到它，预览不能装作没有。
	var legacyErr string
	if raw := strings.TrimSpace(proj.RulesJSON); raw != "" {
		norm, nerr := ocr.NormalizeRuleJSON(raw)
		if nerr != nil {
			legacyErr = "项目旧字段 rules_json 结构不合法，审查会直接失败：" + nerr.Error()
		} else {
			var rf ocr.RuleFile
			if jerr := json.Unmarshal([]byte(norm), &rf); jerr == nil {
				for _, en := range rf.Rules {
					glob := strings.TrimSpace(en.Path)
					if glob == "" {
						glob = "**/*"
					}
					entries = append(entries, map[string]any{
						"id": "", "name": "旧规则 · " + glob, "path": glob,
						"merge_system_rule": en.MergesSystem(),
						"content_bytes":     len(en.Rule),
						"source":            "legacy_rules_json",
					})
				}
			}
		}
	}

	applied := len(entries) > 0
	note := "不传 --rule，改用仓库里的 .opencodereview/rule.json" +
		"（内置语言规则始终按文件类型自动生效，不需要在这里配）"
	if applied {
		note = "会传 --rule，以这些条目为准；仓库里的 .opencodereview/rule.json 随之失效"
	} else if strings.TrimSpace(proj.RulePath) != "" {
		note = "会传 --rule 指向项目配置的规则文件：" + proj.RulePath
	}
	out := map[string]any{
		"applied": applied, "entries": entries,
		"rule_path": proj.RulePath, "note": note,
	}
	if legacyErr != "" {
		out["error"] = legacyErr
	}
	writeJSON(w, http.StatusOK, out)
}

// normalizeProjectRule 把一条规则收成 ocr 能接受的形状。
// 单条也走 NormalizeRuleJSON：字段名写错时 ocr 是静默忽略的，
// 不在这里拦住，用户会以为这条已经生效。
func normalizeProjectRule(projectID string, req projectRuleReq) (*store.ProjectRule, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, errStr("name 必填")
	}
	glob := strings.TrimSpace(req.PathGlob)
	if glob == "" {
		glob = "**/*"
	}
	merged := true
	if req.MergeSystemRule != nil {
		merged = *req.MergeSystemRule
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	raw, err := json.Marshal(ocr.RuleFile{Rules: []ocr.RuleEntry{{
		Path: glob, Rule: req.Content, MergeSystemRule: &merged,
	}}})
	if err != nil {
		return nil, err
	}
	if _, err := ocr.NormalizeRuleJSON(string(raw)); err != nil {
		return nil, err
	}
	return &store.ProjectRule{
		ID: req.ID, ProjectID: projectID, Name: name, PathGlob: glob,
		Content: req.Content, MergeSystemRule: merged, Enabled: enabled, Note: req.Note,
	}, nil
}

type errStr string

func (e errStr) Error() string { return string(e) }
