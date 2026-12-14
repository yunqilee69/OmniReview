package store

import (
	"context"
	"database/sql"
	"errors"
)

// 运行期设置的键名。集中在这里，避免面板和校验逻辑各写一份字符串。
const (
	SetWebhookSecret  = "webhook_secret"
	SetPublicBaseURL  = "public_base_url"
	SetGitHubAPIBase  = "github_api_base"
	SetDefaultEffort  = "default_effort"
	SetDefaultTimeout = "default_timeout_min"
	SetDefaultConcurr = "default_concurrency"
	// SetRulesMigrated 标记「全局规则库已按当时的选用抄进各项目」。
	// 只迁一次：再迁会把用户后来改过的项目规则再复制一份。
	SetRulesMigrated = "rules_migrated_v1"
	// SetRulesJSONMigrated 标记「旧的 project.rules_json 已拆成 project_rule 行」。
	// 和上面那个标记分开：老库可能已经迁过全局库，但还没迁这份大 JSON。
	SetRulesJSONMigrated = "rules_json_migrated_v1"
)

// GetSetting 读一个设置；不存在返回空串而不是错误——
// 设置的本质就是「有就用，没有就用启动层默认值」。
func (s *Store) GetSetting(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx,
		`SELECT value FROM setting WHERE key=?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// SetSetting 写入设置；value 为空等价于删除（回落到默认值）。
func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	if value == "" {
		_, err := s.db.ExecContext(ctx, `DELETE FROM setting WHERE key=?`, key)
		return err
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO setting(key,value,updated_at) VALUES(?,?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
		key, value, Now())
	return err
}

// AllSettings 返回全部设置（不含值敏感项的处理由调用方决定）。
func (s *Store) AllSettings(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key,value FROM setting`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}
