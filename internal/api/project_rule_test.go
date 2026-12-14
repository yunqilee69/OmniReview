package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/yunqilee69/omnireview/internal/store"
)

func TestProjectRuleExportOnlySelected(t *testing.T) {
	s, st := newServer(t)
	seedProject(t, st)
	h := s.Router()

	rr := do(t, h, "POST", "/api/projects/prj_1/rules", map[string]any{
		"name": "Java", "path_glob": "**/*.java", "content": "- 禁止拼 SQL",
	}, nil)
	if rr.Code != 200 {
		t.Fatalf("保存规则 code=%d body=%s", rr.Code, rr.Body.String())
	}
	var saved store.ProjectRule
	if err := json.Unmarshal(rr.Body.Bytes(), &saved); err != nil || saved.ID == "" {
		t.Fatalf("应返回带 id 的规则: %s err=%v", rr.Body.String(), err)
	}
	rr = do(t, h, "POST", "/api/projects/prj_1/rules", map[string]any{
		"name": "Go", "path_glob": "**/*.go", "content": "- 不要用 panic",
	}, nil)
	if rr.Code != 200 {
		t.Fatalf("第二条 code=%d body=%s", rr.Code, rr.Body.String())
	}

	rr = do(t, h, "POST", "/api/projects/prj_1/rules/export", map[string]any{
		"ids": []string{saved.ID},
	}, nil)
	if rr.Code != 200 {
		t.Fatalf("导出 code=%d body=%s", rr.Code, rr.Body.String())
	}
	var pack store.RulePack
	if err := json.Unmarshal(rr.Body.Bytes(), &pack); err != nil {
		t.Fatal(err)
	}
	if len(pack.Rules) != 1 || pack.Rules[0].Name != "Java" {
		t.Fatalf("只应导出勾选的那条: %+v", pack.Rules)
	}
	if json.Valid(rr.Body.Bytes()) && contains(rr.Body.String(), saved.ID) {
		t.Fatalf("导出包不能带源 id: %s", rr.Body.String())
	}

	rr = do(t, h, "POST", "/api/projects/prj_1/rules/export", map[string]any{
		"ids": []string{},
	}, nil)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("没勾选应拒绝，不能静默导出全部: code=%d body=%s", rr.Code, rr.Body.String())
	}
}

func TestProjectRuleImportRejectsBadShape(t *testing.T) {
	s, st := newServer(t)
	seedProject(t, st)
	h := s.Router()

	rr := do(t, h, "POST", "/api/projects/prj_1/rules/import", map[string]any{
		"rules": []map[string]any{{"name": "坏的", "path_glob": "", "content": ""}},
	}, nil)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("空内容应在导入时被拦住: code=%d body=%s", rr.Code, rr.Body.String())
	}
	got, err := st.ListProjectRules(t.Context(), "prj_1")
	if err != nil || len(got) != 0 {
		t.Fatalf("校验失败不应写入: %+v err=%v", got, err)
	}
}

func contains(s, sub string) bool {
	return len(sub) > 0 && len(s) >= len(sub) && (s == sub || len(s) > len(sub) && indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

type previewResp struct {
	Applied  bool             `json:"applied"`
	Entries  []map[string]any `json:"entries"`
	Error    string           `json:"error"`
	RulePath string           `json:"rule_path"`
}

func previewOf(t *testing.T, h http.Handler, pid string) previewResp {
	t.Helper()
	rr := do(t, h, "GET", "/api/projects/"+pid+"/rules/preview", nil, nil)
	if rr.Code != 200 {
		t.Fatalf("preview code=%d body=%s", rr.Code, rr.Body.String())
	}
	var out previewResp
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("preview 不是合法 JSON: %s err=%v", rr.Body.String(), err)
	}
	return out
}

// 预览是用户在面板上判断「我的规则到底生效没有」的唯一依据，
// 说的必须和 worker 真正传给 ocr 的一致。旧字段 rules_json 里还有东西时
// composeRules 会照用，预览就不能说「不传 --rule」。
func TestRulesPreviewMatchesWhatWorkerPasses(t *testing.T) {
	s, st := newServer(t)
	seedProject(t, st)
	h := s.Router()

	if got := previewOf(t, h, "prj_1"); got.Applied || len(got.Entries) != 0 {
		t.Fatalf("没有规则时应 applied=false: %+v", got)
	}

	// 模拟迁移前残留：旧字段里还有一条有效规则
	p, err := st.GetProject(t.Context(), "prj_1")
	if err != nil {
		t.Fatal(err)
	}
	p.RulesJSON = `{"rules":[{"path":"**/*.java","rule":"- 禁止拼 SQL","merge_system_rule":true}]}`
	if err := st.UpsertProject(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	got := previewOf(t, h, "prj_1")
	if !got.Applied || len(got.Entries) != 1 {
		t.Fatalf("旧字段的规则也会传给 ocr，预览必须算进去: %+v", got)
	}
	if src, _ := got.Entries[0]["source"].(string); src != "legacy_rules_json" {
		t.Fatalf("要标明来源，否则用户不知道去哪改: %+v", got.Entries[0])
	}
	if got.Entries[0]["path"] != "**/*.java" {
		t.Fatalf("应带出旧字段的 glob: %+v", got.Entries[0])
	}
}

// 旧字段结构坏掉时 composeRules 会直接报错让任务失败，
// 预览必须当场说清，而不是显示「一切正常」。
func TestRulesPreviewSurfacesBrokenLegacyJSON(t *testing.T) {
	s, st := newServer(t)
	seedProject(t, st)
	h := s.Router()

	p, err := st.GetProject(t.Context(), "prj_1")
	if err != nil {
		t.Fatal(err)
	}
	p.RulesJSON = `{"rules":[{"pth":"**/*.java","rule":"- 字段名写错"}]}`
	if err := st.UpsertProject(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	got := previewOf(t, h, "prj_1")
	if got.Error == "" {
		t.Fatalf("坏掉的 rules_json 会让审查失败，预览必须报出来: %+v", got)
	}
}
