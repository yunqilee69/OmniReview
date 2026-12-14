package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/oklog/ulid/v2"
	"github.com/yunqilee69/omnireview/internal/ocr"
)

// ProjectRule 是某个项目自己的一条规则：一个 glob + 一段 Markdown。
// 归项目所有，不活引用全局库。跨项目复用走导出包的快照。
type ProjectRule struct {
	ID              string `json:"id"`
	ProjectID       string `json:"project_id"`
	Name            string `json:"name"`
	PathGlob        string `json:"path_glob"`
	Content         string `json:"content"`
	MergeSystemRule bool   `json:"merge_system_rule"`
	Enabled         bool   `json:"enabled"`
	Note            string `json:"note"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
}

// RulePack 是导入导出用的快照。不带 id：导入必须生成新 id，
// 否则会和源项目的行撞主键，复用又变回活引用。
type RulePack struct {
	Rules []RulePackEntry `json:"rules"`
}

type RulePackEntry struct {
	Name            string `json:"name"`
	PathGlob        string `json:"path_glob"`
	Content         string `json:"content"`
	MergeSystemRule bool   `json:"merge_system_rule"`
	Enabled         bool   `json:"enabled"`
	Note            string `json:"note"`
}

const projectRuleCols = `id,project_id,name,path_glob,content,merge_system_rule,enabled,note,created_at,updated_at`

func scanProjectRule(sc interface{ Scan(...any) error }) (*ProjectRule, error) {
	var r ProjectRule
	var merge, enabled int
	if err := sc.Scan(&r.ID, &r.ProjectID, &r.Name, &r.PathGlob, &r.Content, &merge,
		&enabled, &r.Note, &r.CreatedAt, &r.UpdatedAt); err != nil {
		return nil, err
	}
	r.MergeSystemRule = merge != 0
	r.Enabled = enabled != 0
	return &r, nil
}

func newRuleID() string {
	return "rule_" + strings.ToLower(ulid.Make().String())
}

// UpsertProjectRule 写入一条项目规则。id 为空则新建。
// 更新时必须同时命中 project_id：不能靠猜 id 改到别的项目。
func (s *Store) UpsertProjectRule(ctx context.Context, r *ProjectRule) (*ProjectRule, error) {
	now := Now()
	if r.CreatedAt == "" {
		r.CreatedAt = now
	}
	r.UpdatedAt = now
	if strings.TrimSpace(r.PathGlob) == "" {
		r.PathGlob = "**/*"
	}
	if r.ID == "" {
		r.ID = newRuleID()
		_, err := s.db.ExecContext(ctx, `
			INSERT INTO project_rule(`+projectRuleCols+`) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			r.ID, r.ProjectID, r.Name, r.PathGlob, r.Content, b2i(r.MergeSystemRule),
			b2i(r.Enabled), r.Note, r.CreatedAt, r.UpdatedAt)
		if err != nil {
			return nil, err
		}
		return s.GetProjectRule(ctx, r.ProjectID, r.ID)
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE project_rule SET
			name=?, path_glob=?, content=?, merge_system_rule=?, enabled=?, note=?, updated_at=?
		WHERE id=? AND project_id=?`,
		r.Name, r.PathGlob, r.Content, b2i(r.MergeSystemRule), b2i(r.Enabled), r.Note, r.UpdatedAt,
		r.ID, r.ProjectID)
	if err != nil {
		return nil, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return nil, ErrNotFound
	}
	return s.GetProjectRule(ctx, r.ProjectID, r.ID)
}

func (s *Store) GetProjectRule(ctx context.Context, projectID, id string) (*ProjectRule, error) {
	r, err := scanProjectRule(s.db.QueryRowContext(ctx,
		`SELECT `+projectRuleCols+` FROM project_rule WHERE id=? AND project_id=?`, id, projectID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return r, err
}

func (s *Store) ListProjectRules(ctx context.Context, projectID string) ([]ProjectRule, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+projectRuleCols+` FROM project_rule WHERE project_id=? ORDER BY name, id`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProjectRule
	for rows.Next() {
		r, err := scanProjectRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	if out == nil {
		out = []ProjectRule{}
	}
	return out, rows.Err()
}

func (s *Store) DeleteProjectRule(ctx context.Context, projectID, id string) error {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM project_rule WHERE id=? AND project_id=?`, id, projectID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ExportProjectRules 只导出 ids 里、且属于该项目的条目。
// ids 为空就是空包：不勾选不能变成「全部导出」。
// 不存在的 id 跳过，不让一次勾选失误把导出弄失败。
func (s *Store) ExportProjectRules(ctx context.Context, projectID string, ids []string) (RulePack, error) {
	pack := RulePack{Rules: []RulePackEntry{}}
	if len(ids) == 0 {
		return pack, nil
	}
	all, err := s.ListProjectRules(ctx, projectID)
	if err != nil {
		return pack, err
	}
	byID := map[string]ProjectRule{}
	for _, r := range all {
		byID[r.ID] = r
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		r, ok := byID[id]
		if !ok {
			continue
		}
		pack.Rules = append(pack.Rules, RulePackEntry{
			Name: r.Name, PathGlob: r.PathGlob, Content: r.Content,
			MergeSystemRule: r.MergeSystemRule, Enabled: r.Enabled, Note: r.Note,
		})
	}
	return pack, nil
}

// ImportProjectRules 把快照写成该项目的新行。不覆盖已有规则：
// 导入是「再要一份」，不是「用这份替换整个项目」。
func (s *Store) ImportProjectRules(ctx context.Context, projectID string, pack RulePack) (int, error) {
	if _, err := s.GetProject(ctx, projectID); err != nil {
		return 0, err
	}
	n := 0
	for _, e := range pack.Rules {
		if _, err := s.UpsertProjectRule(ctx, &ProjectRule{
			ProjectID: projectID, Name: e.Name, PathGlob: e.PathGlob, Content: e.Content,
			MergeSystemRule: e.MergeSystemRule, Enabled: e.Enabled, Note: e.Note,
		}); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// migrateRuleLibrary 把旧的「全局规则库 + 项目勾选」抄成项目自己的规则。
//
// 只抄项目当时 rule_set_ids 里、且仍然存在的条目。未选用的不进任何项目——
// 那不是这个项目的规则。停用状态原样保留，不在迁移时偷偷启用。
// 用 setting 标记只跑一次；再跑会把用户改过的副本再复制一份。
func (s *Store) migrateRuleLibrary(ctx context.Context) error {
	done, err := s.GetSetting(ctx, SetRulesMigrated)
	if err != nil {
		return err
	}
	if done == "1" {
		return nil
	}
	projects, err := s.ListProjects(ctx)
	if err != nil {
		return err
	}
	for _, p := range projects {
		var ids []string
		raw := strings.TrimSpace(p.RuleSetIDs)
		if raw == "" || raw == "[]" {
			continue
		}
		if jerr := json.Unmarshal([]byte(raw), &ids); jerr != nil {
			continue
		}
		for _, id := range ids {
			rs, gerr := s.GetRuleSet(ctx, id)
			if gerr != nil {
				continue
			}
			if _, ierr := s.UpsertProjectRule(ctx, &ProjectRule{
				ProjectID: p.ID, Name: rs.Name, PathGlob: rs.PathGlob, Content: rs.Content,
				MergeSystemRule: rs.MergeSystemRule, Enabled: rs.Enabled, Note: rs.Note,
			}); ierr != nil {
				return ierr
			}
		}
	}
	return s.SetSetting(ctx, SetRulesMigrated, "1")
}

// migrateLegacyRulesJSON 把旧的 project.rules_json 拆成一条条 project_rule。
//
// 存在的理由：那份大 JSON 里装的其实也是「glob + Markdown」，composeRules 一直
// 把它当规则用。项目规则改成一行一条之后，如果不同时搬过来，面板会显示
// 「还没有项目规则」，而审查照样传 --rule —— 看到的和跑起来的不是一回事。
//
// 搬完清空旧字段：留着会让 composeRules 把同一条规则叠第二遍，也会让
// 「改哪份生效」重新变成猜谜。
// 结构不合法的那份原样留着，不清空也不搬：清掉等于删了用户唯一一份数据，
// 留着让审查在 composeRules 里明确报错。
func (s *Store) migrateLegacyRulesJSON(ctx context.Context) error {
	done, err := s.GetSetting(ctx, SetRulesJSONMigrated)
	if err != nil {
		return err
	}
	if done == "1" {
		return nil
	}
	projects, err := s.ListProjects(ctx)
	if err != nil {
		return err
	}
	for _, p := range projects {
		if strings.TrimSpace(p.RulesJSON) == "" {
			continue
		}
		norm, nerr := ocr.NormalizeRuleJSON(p.RulesJSON)
		if nerr != nil {
			continue
		}
		var rf ocr.RuleFile
		if jerr := json.Unmarshal([]byte(norm), &rf); jerr != nil {
			continue
		}
		for _, en := range rf.Rules {
			glob := strings.TrimSpace(en.Path)
			if glob == "" {
				glob = "**/*"
			}
			if _, ierr := s.UpsertProjectRule(ctx, &ProjectRule{
				ProjectID: p.ID, Name: "旧规则 · " + glob, PathGlob: glob,
				Content: en.Rule, MergeSystemRule: en.MergesSystem(), Enabled: true,
				Note: "从项目旧字段 rules_json 迁移而来",
			}); ierr != nil {
				return ierr
			}
		}
		p.RulesJSON = ""
		if err := s.UpsertProject(ctx, &p); err != nil {
			return err
		}
	}
	return s.SetSetting(ctx, SetRulesJSONMigrated, "1")
}
