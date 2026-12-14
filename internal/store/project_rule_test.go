package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func TestProjectRulesAreOwnedByProject(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	seedProject(t, s)
	other := &Project{ID: "prj_2", Name: "p2", RepoFullName: "o/r2", RepoURL: "u2",
		DefaultBranch: "main", Enabled: true, Effort: "medium", Concurrency: 2,
		TimeoutMin: 15, ReportSeverity: "high", NotifySeverity: "high",
		DispatchJSON: "[]", MaxFixRounds: 2}
	if err := s.UpsertProject(ctx, other); err != nil {
		t.Fatal(err)
	}

	saved, err := s.UpsertProjectRule(ctx, &ProjectRule{
		ProjectID: "prj_1", Name: "Java 团队", PathGlob: "**/*.java",
		Content: "- 禁止拼 SQL", MergeSystemRule: true, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if saved.ID == "" {
		t.Fatal("保存后应分配 id")
	}

	got, err := s.ListProjectRules(ctx, "prj_1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Content != "- 禁止拼 SQL" || got[0].ProjectID != "prj_1" {
		t.Fatalf("项目应只看到自己的规则: %+v", got)
	}
	otherRules, err := s.ListProjectRules(ctx, "prj_2")
	if err != nil || len(otherRules) != 0 {
		t.Fatalf("另一项目不应看到这条规则: %+v err=%v", otherRules, err)
	}

	if err := s.DeleteProjectRule(ctx, "prj_2", saved.ID); err != ErrNotFound {
		t.Fatalf("不能删别的项目的规则，got %v", err)
	}
	if err := s.DeleteProject(ctx, "prj_1"); err != nil {
		t.Fatal(err)
	}
	left, err := s.ListProjectRules(ctx, "prj_1")
	if err != nil || len(left) != 0 {
		t.Fatalf("删项目应连带删规则: %+v err=%v", left, err)
	}
}

func TestExportProjectRulesOnlySelected(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	seedProject(t, s)
	a, err := s.UpsertProjectRule(ctx, &ProjectRule{
		ProjectID: "prj_1", Name: "A", PathGlob: "**/*.java", Content: "- a", Enabled: true, MergeSystemRule: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpsertProjectRule(ctx, &ProjectRule{
		ProjectID: "prj_1", Name: "B", PathGlob: "**/*.go", Content: "- b", Enabled: false, MergeSystemRule: true,
	}); err != nil {
		t.Fatal(err)
	}

	pack, err := s.ExportProjectRules(ctx, "prj_1", []string{a.ID, "missing"})
	if err != nil {
		t.Fatal(err)
	}
	if len(pack.Rules) != 1 || pack.Rules[0].Name != "A" || pack.Rules[0].Content != "- a" {
		t.Fatalf("只应导出勾选且存在的条目: %+v", pack.Rules)
	}
	b, _ := json.Marshal(pack)
	if strings.Contains(string(b), a.ID) {
		t.Fatalf("导出包不应带源项目的 id，否则导入会变成活引用: %s", b)
	}

	empty, err := s.ExportProjectRules(ctx, "prj_1", nil)
	if err != nil || len(empty.Rules) != 0 {
		t.Fatalf("没勾选应导出空包，而不是全量: %+v err=%v", empty.Rules, err)
	}
}

func TestImportProjectRulesIsSnapshot(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	seedProject(t, s)
	n, err := s.ImportProjectRules(ctx, "prj_1", RulePack{Rules: []RulePackEntry{
		{Name: "Java", PathGlob: "**/*.java", Content: "- 禁止拼 SQL", MergeSystemRule: true, Enabled: true},
		{Name: "停用", PathGlob: "**/*.go", Content: "- 先别用", MergeSystemRule: false, Enabled: false},
	}})
	if err != nil || n != 2 {
		t.Fatalf("应导入 2 条，got n=%d err=%v", n, err)
	}
	got, err := s.ListProjectRules(ctx, "prj_1")
	if err != nil || len(got) != 2 {
		t.Fatalf("导入后应是项目自己的副本: %+v err=%v", got, err)
	}
	got[0].Content = "- 改过了"
	if _, err := s.UpsertProjectRule(ctx, &got[0]); err != nil {
		t.Fatal(err)
	}
	again, _ := s.ListProjectRules(ctx, "prj_1")
	changed := 0
	for _, r := range again {
		if r.Content == "- 改过了" {
			changed++
		}
	}
	if changed != 1 {
		t.Fatalf("改一条不应连带到另一条: %+v", again)
	}
}

func TestMigrateGlobalRuleLibraryCopiesSelection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	seedProject(t, s)
	if err := s.UpsertRuleSet(ctx, &RuleSet{
		ID: "r1", Name: "Java", PathGlob: "**/*.java", Content: "- 禁止拼 SQL",
		MergeSystemRule: true, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertRuleSet(ctx, &RuleSet{
		ID: "r2", Name: "未选用", PathGlob: "**/*.go", Content: "- 不该进来",
		MergeSystemRule: true, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	p, err := s.GetProject(ctx, "prj_1")
	if err != nil {
		t.Fatal(err)
	}
	p.RuleSetIDs = `["r1","missing"]`
	if err := s.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	s.Close()

	// 清掉迁移标记，模拟「已有库还没迁过」
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`DELETE FROM setting WHERE key=?`, SetRulesMigrated); err != nil {
		raw.Close()
		t.Fatal(err)
	}
	raw.Close()

	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.ListProjectRules(ctx, "prj_1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "Java" || got[0].Content != "- 禁止拼 SQL" {
		t.Fatalf("应把当时选用的规则抄进项目，未选用的不要: %+v", got)
	}
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	again, err := s.ListProjectRules(ctx, "prj_1")
	if err != nil || len(again) != 1 {
		t.Fatalf("迁移必须幂等，不能再复制一份: %+v err=%v", again, err)
	}
}


// reopenAfterClearing 关库、清掉迁移标记、再开库，模拟「老库第一次升上来」。
// 迁移只在 Open 里跑，所以必须重开一次才走得到。
func reopenAfterClearing(t *testing.T, path, marker string) *Store {
	t.Helper()
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`DELETE FROM setting WHERE key=?`, marker); err != nil {
		raw.Close()
		t.Fatal(err)
	}
	raw.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// 旧字段 rules_json 里其实是「一条条规则」，只是存在一个大 JSON 里。
// 不迁进 project_rule 的话，面板显示「还没有项目规则」，而审查时
// composeRules 照样把它塞进 --rule —— 用户看到的和跑起来的不是一回事。
func TestMigrateLegacyRulesJSONIntoCards(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	seedProject(t, s)
	p, err := s.GetProject(ctx, "prj_1")
	if err != nil {
		t.Fatal(err)
	}
	p.RulesJSON = `{"rules":[
		{"path":"**/*.java","rule":"#### 团队强制\n- Service 层禁止拼 SQL","merge_system_rule":true},
		{"path":"**/*.go","rule":"- 不要用 panic","merge_system_rule":false}
	]}`
	if err := s.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s = reopenAfterClearing(t, path, SetRulesJSONMigrated)
	defer s.Close()

	got, err := s.ListProjectRules(ctx, "prj_1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("rules_json 里的每条规则都该变成项目规则，got %d 条: %+v", len(got), got)
	}
	byGlob := map[string]ProjectRule{}
	for _, r := range got {
		byGlob[r.PathGlob] = r
	}
	if r, ok := byGlob["**/*.java"]; !ok || !strings.Contains(r.Content, "禁止拼 SQL") || !r.MergeSystemRule || !r.Enabled {
		t.Fatalf("Java 那条应原样搬过来（叠加、启用）: %+v", r)
	}
	if r, ok := byGlob["**/*.go"]; !ok || r.MergeSystemRule {
		t.Fatalf("merge_system_rule=false 必须保留，不能被归一成 true: %+v", r)
	}

	after, err := s.GetProject(ctx, "prj_1")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(after.RulesJSON) != "" {
		t.Fatalf("迁完要清空旧字段，否则 composeRules 会把它再叠一次: %q", after.RulesJSON)
	}

	// 幂等：再开一次不能又复制一遍
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	again, err := s.ListProjectRules(ctx, "prj_1")
	if err != nil || len(again) != 2 {
		t.Fatalf("迁移必须幂等，got %d 条: %+v err=%v", len(again), again, err)
	}
}

// 坏掉的 rules_json 不能静默丢掉：留着让审查直接报错，
// 也别清空——清空等于把用户唯一的一份数据删了。
func TestMigrateLegacyRulesJSONKeepsBrokenPayload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	seedProject(t, s)
	p, err := s.GetProject(ctx, "prj_1")
	if err != nil {
		t.Fatal(err)
	}
	p.RulesJSON = `{"rules":[{"pth":"**/*.java","rule":"- 字段名写错"}]}`
	if err := s.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s = reopenAfterClearing(t, path, SetRulesJSONMigrated)
	defer s.Close()

	got, _ := s.ListProjectRules(ctx, "prj_1")
	if len(got) != 0 {
		t.Fatalf("结构不合法的不该变成规则: %+v", got)
	}
	after, err := s.GetProject(ctx, "prj_1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(after.RulesJSON, "字段名写错") {
		t.Fatalf("坏数据要原样留着，不能清空: %q", after.RulesJSON)
	}
}
