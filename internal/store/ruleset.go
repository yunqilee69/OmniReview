package store

import (
	"context"
	"database/sql"
	"errors"
)

// RuleSet 是规则库里的一条规则：一个 glob + 一段 Markdown 规范。
// 全局维护、项目选用，所以同一套「Java 团队规范」能被多个项目复用。
type RuleSet struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	PathGlob string `json:"path_glob"`
	Content  string `json:"content"`
	// MergeSystemRule=true 与内置规则叠加；false 替换内置规则
	MergeSystemRule bool   `json:"merge_system_rule"`
	Enabled         bool   `json:"enabled"`
	Note            string `json:"note"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
}

const ruleSetCols = `id,name,path_glob,content,merge_system_rule,enabled,note,created_at,updated_at`

func scanRuleSet(sc interface{ Scan(...any) error }) (*RuleSet, error) {
	var r RuleSet
	var merge, enabled int
	if err := sc.Scan(&r.ID, &r.Name, &r.PathGlob, &r.Content, &merge,
		&enabled, &r.Note, &r.CreatedAt, &r.UpdatedAt); err != nil {
		return nil, err
	}
	r.MergeSystemRule = merge != 0
	r.Enabled = enabled != 0
	return &r, nil
}

func (s *Store) UpsertRuleSet(ctx context.Context, r *RuleSet) error {
	now := Now()
	if r.CreatedAt == "" {
		r.CreatedAt = now
	}
	r.UpdatedAt = now
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO rule_set(`+ruleSetCols+`) VALUES(?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, path_glob=excluded.path_glob, content=excluded.content,
			merge_system_rule=excluded.merge_system_rule, enabled=excluded.enabled,
			note=excluded.note, updated_at=excluded.updated_at`,
		r.ID, r.Name, r.PathGlob, r.Content, b2i(r.MergeSystemRule),
		b2i(r.Enabled), r.Note, r.CreatedAt, r.UpdatedAt)
	return err
}

func (s *Store) GetRuleSet(ctx context.Context, id string) (*RuleSet, error) {
	r, err := scanRuleSet(s.db.QueryRowContext(ctx,
		`SELECT `+ruleSetCols+` FROM rule_set WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return r, err
}

func (s *Store) ListRuleSets(ctx context.Context) ([]RuleSet, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+ruleSetCols+` FROM rule_set ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RuleSet
	for rows.Next() {
		r, err := scanRuleSet(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

func (s *Store) DeleteRuleSet(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM rule_set WHERE id=?`, id)
	return err
}
