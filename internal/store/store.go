package store

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaSQL string

// ErrNotFound 由各查询在无结果时返回。
var ErrNotFound = errors.New("not found")

// ErrInUse 表示这条记录还被别的东西引用着，删了会连带弄坏别人的配置。
var ErrInUse = errors.New("仍被引用")

// Store 是 SQLite 之上的薄封装。刻意不用 ORM：
// 这里的查询都带并发语义（claim / 唯一约束 / 部分索引），手写 SQL 更不容易出错。
type Store struct {
	db *sql.DB
}

// Open 打开数据库并应用 schema。
//
// 三个 PRAGMA 都是必须的，各自解决一个具体问题：
//   - journal_mode=WAL  读写不互斥，面板查询不会被 worker 的写卡住
//   - busy_timeout      两个进程（serve / worker）同时写时自动等锁，而不是立刻 SQLITE_BUSY
//   - foreign_keys      ON DELETE CASCADE 才会真的生效
func Open(path string) (*Store, error) {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	dsn := path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(10000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// 单机两进程场景，连接数不必大；给 worker 留出写窗口
	db.SetMaxOpenConns(8)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(schemaSQL); err != nil {
		db.Close()
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	st := &Store{db: db}
	if err := st.migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf(" migrate: %w", err)
	}
	if err := st.migrateRuleLibrary(context.Background()); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate rules: %w", err)
	}
	if err := st.migrateLegacyRulesJSON(context.Background()); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate rules_json: %w", err)
	}
	return st, nil
}

// migrate 处理「已有库新增列」的情况。
//
// schema.sql 用的是 CREATE TABLE IF NOT EXISTS，对已存在的表不会补列；
// 而个人部署的库是长期演进的，不能要求用户删库重建（里面是真金白银的审查历史）。
// 增加的列在这里逐条补，每条都要能重复执行。
func (s *Store) migrate() error {
	alters := []struct{ table, column, ddl string }{
		{"review_task", "background", "ALTER TABLE review_task ADD COLUMN background TEXT NOT NULL DEFAULT ''"},
		{"project", "rules_json", "ALTER TABLE project ADD COLUMN rules_json TEXT NOT NULL DEFAULT ''"},
		{"project", "max_attempts", "ALTER TABLE project ADD COLUMN max_attempts INTEGER NOT NULL DEFAULT 3"},
		{"review_task", "attempt", "ALTER TABLE review_task ADD COLUMN attempt INTEGER NOT NULL DEFAULT 0"},
		{"review_task", "next_retry_at", "ALTER TABLE review_task ADD COLUMN next_retry_at TEXT NOT NULL DEFAULT ''"},
		{"project", "rule_set_ids", "ALTER TABLE project ADD COLUMN rule_set_ids TEXT NOT NULL DEFAULT '[]'"},
		{"project", "thinking", "ALTER TABLE project ADD COLUMN thinking TEXT NOT NULL DEFAULT ''"},
		{"llm_profile", "thinking_options", "ALTER TABLE llm_profile ADD COLUMN thinking_options TEXT NOT NULL DEFAULT '[]'"},
		{"llm_profile", "default_thinking", "ALTER TABLE llm_profile ADD COLUMN default_thinking TEXT NOT NULL DEFAULT ''"},
		{"review_task", "ocr_pid", "ALTER TABLE review_task ADD COLUMN ocr_pid INTEGER NOT NULL DEFAULT 0"},
		{"review_task", "ocr_started_at", "ALTER TABLE review_task ADD COLUMN ocr_started_at TEXT NOT NULL DEFAULT ''"},
		{"review_task", "output_path", "ALTER TABLE review_task ADD COLUMN output_path TEXT NOT NULL DEFAULT ''"},
	}
	for _, a := range alters {
		has, err := s.hasColumn(a.table, a.column)
		if err != nil {
			return err
		}
		if has {
			continue
		}
		if _, err := s.db.Exec(a.ddl); err != nil {
			return fmt.Errorf("%s.%s: %w", a.table, a.column, err)
		}
	}
	return nil
}

func (s *Store) hasColumn(table, column string) (bool, error) {
	rows, err := s.db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return false, err
		}
		if strings.EqualFold(n, column) {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) DB() *sql.DB { return s.db }

// ---------- llm_profile ----------

func (s *Store) UpsertLLMProfile(ctx context.Context, p *LLMProfile) error {
	now := Now()
	if p.CreatedAt == "" {
		p.CreatedAt = now
	}
	p.UpdatedAt = now
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO llm_profile(id,name,base_url,model,protocol,token_enc,thinking_options,default_thinking,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, base_url=excluded.base_url, model=excluded.model,
			protocol=excluded.protocol,
			token_enc=CASE WHEN excluded.token_enc='' THEN llm_profile.token_enc ELSE excluded.token_enc END,
			thinking_options=excluded.thinking_options,
			default_thinking=excluded.default_thinking,
			updated_at=excluded.updated_at`,
		p.ID, p.Name, p.BaseURL, p.Model, p.Protocol, p.TokenEnc,
		orEmpty(p.ThinkingOptions, "[]"), p.DefaultThinking, p.CreatedAt, p.UpdatedAt)
	return err
}

// DeleteLLMProfile 删除一份模型配置。
//
// 仍被项目引用时**拒绝删除**：删掉之后那些项目会在下次审查时「加载模型配置失败」，
// 而用户点删除的那一刻完全看不出这个后果。宁可让他先去项目里换掉。
func (s *Store) DeleteLLMProfile(ctx context.Context, id string) error {
	var used int
	if err := s.db.QueryRowContext(ctx,
		`SELECT count(*) FROM project WHERE llm_profile_id=?`, id).Scan(&used); err != nil {
		return err
	}
	if used > 0 {
		return fmt.Errorf("%w：还有 %d 个项目在用这份配置，请先在项目里换掉", ErrInUse, used)
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM llm_profile WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) GetLLMProfile(ctx context.Context, id string) (*LLMProfile, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id,name,base_url,model,protocol,token_enc,thinking_options,default_thinking,created_at,updated_at
		FROM llm_profile WHERE id=?`, id)
	var p LLMProfile
	if err := row.Scan(&p.ID, &p.Name, &p.BaseURL, &p.Model, &p.Protocol, &p.TokenEnc,
		&p.ThinkingOptions, &p.DefaultThinking, &p.CreatedAt, &p.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	p.HasToken = p.TokenEnc != ""
	return &p, nil
}

func (s *Store) ListLLMProfiles(ctx context.Context) ([]LLMProfile, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id,name,base_url,model,protocol,token_enc,thinking_options,default_thinking,created_at,updated_at
		FROM llm_profile ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LLMProfile
	for rows.Next() {
		var p LLMProfile
		if err := rows.Scan(&p.ID, &p.Name, &p.BaseURL, &p.Model, &p.Protocol, &p.TokenEnc,
			&p.ThinkingOptions, &p.DefaultThinking, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, err
		}
		p.HasToken = p.TokenEnc != ""
		out = append(out, p)
	}
	return out, rows.Err()
}

// ---------- project ----------

const projectCols = `id,name,provider,repo_full_name,repo_url,default_branch,enabled,
	access_token_enc,llm_profile_id,effort,concurrency,timeout_min,max_tokens_budget,
	rules_json,rule_set_ids,thinking,rule_path,exclude,report_severity,notify_severity,dispatch_json,auto_fix,
	max_fix_rounds,max_attempts,created_at,updated_at`

func scanProject(sc interface{ Scan(...any) error }) (*Project, error) {
	var p Project
	var enabled, autoFix int
	if err := sc.Scan(&p.ID, &p.Name, &p.Provider, &p.RepoFullName, &p.RepoURL,
		&p.DefaultBranch, &enabled, &p.AccessTokenEnc, &p.LLMProfileID, &p.Effort,
		&p.Concurrency, &p.TimeoutMin, &p.MaxTokensBudget, &p.RulesJSON,
		&p.RuleSetIDs, &p.Thinking, &p.RulePath, &p.Exclude,
		&p.ReportSeverity, &p.NotifySeverity, &p.DispatchJSON, &autoFix,
		&p.MaxFixRounds, &p.MaxAttempts, &p.CreatedAt, &p.UpdatedAt); err != nil {
		return nil, err
	}
	p.Enabled = enabled != 0
	p.AutoFix = autoFix != 0
	p.HasToken = p.AccessTokenEnc != ""
	return &p, nil
}

func (s *Store) UpsertProject(ctx context.Context, p *Project) error {
	now := Now()
	if p.CreatedAt == "" {
		p.CreatedAt = now
	}
	p.UpdatedAt = now
	if p.DispatchJSON == "" {
		p.DispatchJSON = "[]"
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO project(`+projectCols+`)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, provider=excluded.provider,
			repo_full_name=excluded.repo_full_name, repo_url=excluded.repo_url,
			default_branch=excluded.default_branch, enabled=excluded.enabled,
			access_token_enc=CASE WHEN excluded.access_token_enc='' THEN project.access_token_enc ELSE excluded.access_token_enc END,
			llm_profile_id=excluded.llm_profile_id, effort=excluded.effort,
			concurrency=excluded.concurrency, timeout_min=excluded.timeout_min,
			max_tokens_budget=excluded.max_tokens_budget, rule_path=excluded.rule_path,
			rules_json=excluded.rules_json,
			rule_set_ids=excluded.rule_set_ids, thinking=excluded.thinking,
			exclude=excluded.exclude, report_severity=excluded.report_severity,
			notify_severity=excluded.notify_severity, dispatch_json=excluded.dispatch_json,
			auto_fix=excluded.auto_fix, max_fix_rounds=excluded.max_fix_rounds,
			max_attempts=excluded.max_attempts,
			updated_at=excluded.updated_at`,
		p.ID, p.Name, p.Provider, p.RepoFullName, p.RepoURL, p.DefaultBranch,
		b2i(p.Enabled), p.AccessTokenEnc, p.LLMProfileID, p.Effort, p.Concurrency,
		p.TimeoutMin, p.MaxTokensBudget, p.RulesJSON, p.RuleSetIDs, p.Thinking,
		p.RulePath, p.Exclude, p.ReportSeverity,
		p.NotifySeverity, p.DispatchJSON, b2i(p.AutoFix), p.MaxFixRounds,
		p.MaxAttempts, p.CreatedAt, p.UpdatedAt)
	return err
}

func (s *Store) GetProject(ctx context.Context, id string) (*Project, error) {
	p, err := scanProject(s.db.QueryRowContext(ctx,
		`SELECT `+projectCols+` FROM project WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return p, err
}

func (s *Store) GetProjectByFullName(ctx context.Context, fullName string) (*Project, error) {
	p, err := scanProject(s.db.QueryRowContext(ctx,
		`SELECT `+projectCols+` FROM project WHERE repo_full_name=?`, fullName))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return p, err
}

func (s *Store) ListProjects(ctx context.Context) ([]Project, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+projectCols+` FROM project ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

func (s *Store) DeleteProject(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM project WHERE id=?`, id)
	return err
}

// ---------- review_task ----------

const taskCols = `id,project_id,kind,trigger_source,dedupe_key,pr_number,title,
	base_ref,head_ref,base_sha,head_sha,merge_base_sha,background,status,cancel_requested,attempt,next_retry_at,
	session_id,ocr_status,exit_code,error,message,files_reviewed,comments_count,
	total_tokens,elapsed_ms,created_at,started_at,finished_at,
	ocr_pid,ocr_started_at,output_path`

func scanTask(sc interface{ Scan(...any) error }) (*Task, error) {
	var t Task
	var cancelReq int
	var kind, status string
	if err := sc.Scan(&t.ID, &t.ProjectID, &kind, &t.TriggerSource, &t.DedupeKey,
		&t.PRNumber, &t.Title, &t.BaseRef, &t.HeadRef, &t.BaseSHA, &t.HeadSHA,
		&t.MergeBaseSHA, &t.Background, &status, &cancelReq, &t.Attempt, &t.NextRetryAt, &t.SessionID, &t.OCRStatus,
		&t.ExitCode, &t.Error, &t.Message, &t.FilesReviewed, &t.CommentsCount,
		&t.TotalTokens, &t.ElapsedMS, &t.CreatedAt, &t.StartedAt, &t.FinishedAt,
		&t.OCRPID, &t.OCRStartedAt, &t.OutputPath); err != nil {
		return nil, err
	}
	t.Kind = TaskKind(kind)
	t.Status = TaskStatus(status)
	t.CancelRequested = cancelReq != 0
	return &t, nil
}

// CreateTask 插入任务；若 dedupe_key 冲突则返回已存在的任务（幂等）。
// 返回 (task, created, err)，created=false 表示命中了已有任务。
func (s *Store) CreateTask(ctx context.Context, t *Task) (*Task, bool, error) {
	if t.CreatedAt == "" {
		t.CreatedAt = Now()
	}
	if t.Status == "" {
		t.Status = TaskQueued
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO review_task(`+taskCols+`)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		t.ID, t.ProjectID, string(t.Kind), t.TriggerSource, t.DedupeKey,
		t.PRNumber, t.Title, t.BaseRef, t.HeadRef, t.BaseSHA, t.HeadSHA,
		t.MergeBaseSHA, t.Background, string(t.Status), b2i(t.CancelRequested),
		t.Attempt, t.NextRetryAt, t.SessionID,
		t.OCRStatus, t.ExitCode, t.Error, t.Message, t.FilesReviewed,
		t.CommentsCount, t.TotalTokens, t.ElapsedMS, t.CreatedAt, t.StartedAt,
		t.FinishedAt, t.OCRPID, t.OCRStartedAt, t.OutputPath)
	if err != nil {
		if isUniqueViolation(err) && t.DedupeKey != "" {
			existing, gerr := s.FindTaskByDedupe(ctx, t.ProjectID, t.DedupeKey)
			if gerr != nil {
				return nil, false, gerr
			}
			return existing, false, nil
		}
		return nil, false, err
	}
	return t, true, nil
}

func (s *Store) FindTaskByDedupe(ctx context.Context, projectID, dedupeKey string) (*Task, error) {
	t, err := scanTask(s.db.QueryRowContext(ctx,
		`SELECT `+taskCols+` FROM review_task WHERE project_id=? AND dedupe_key=?`,
		projectID, dedupeKey))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return t, err
}

func (s *Store) GetTask(ctx context.Context, id string) (*Task, error) {
	t, err := scanTask(s.db.QueryRowContext(ctx,
		`SELECT `+taskCols+` FROM review_task WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return t, err
}

func (s *Store) GetTaskResultJSON(ctx context.Context, id string) (string, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT result_json FROM review_task WHERE id=?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return raw, err
}

type TaskFilter struct {
	ProjectID string
	// Status 支持逗号分隔的多值，例如 "queued,running"
	Status string
	// Kind 只支持精确匹配：pr_review | code_review
	Kind string
	// Since / Until 是 RFC3339 时间边界（含），用于日志页的日期过滤
	Since  string
	Until  string
	Limit  int
	Offset int
}

func (s *Store) ListTasks(ctx context.Context, f TaskFilter) ([]Task, int, error) {
	where := []string{"1=1"}
	args := []any{}
	if f.ProjectID != "" {
		where = append(where, "project_id=?")
		args = append(args, f.ProjectID)
	}
	if f.Status != "" {
		parts := strings.Split(f.Status, ",")
		phs := make([]string, 0, len(parts))
		for _, p := range parts {
			if v := strings.TrimSpace(p); v != "" {
				phs = append(phs, "?")
				args = append(args, v)
			}
		}
		if len(phs) > 0 {
			where = append(where, "status IN ("+strings.Join(phs, ",")+")")
		}
	}
	if f.Kind != "" {
		where = append(where, "kind=?")
		args = append(args, f.Kind)
	}
	if f.Since != "" {
		where = append(where, "created_at>=?")
		args = append(args, f.Since)
	}
	if f.Until != "" {
		where = append(where, "created_at<=?")
		args = append(args, f.Until)
	}
	cond := strings.Join(where, " AND ")
	var total int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM review_task WHERE `+cond, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	q := `SELECT ` + taskCols + ` FROM review_task WHERE ` + cond +
		` ORDER BY created_at DESC LIMIT ? OFFSET ?`
	rows, err := s.db.QueryContext(ctx, q, append(args, limit, f.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *t)
	}
	return out, total, rows.Err()
}

// ClaimNext 原子地取走一条排队任务。
//
// BEGIN IMMEDIATE 立刻拿写锁，让 serve 与 worker（两个进程）之间不会同时
// claim 到同一条任务。这是本项目唯一的并发热点，别改成先 SELECT 再 UPDATE。
func (s *Store) ClaimNext(ctx context.Context) (*Task, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// 到点了才取：任务级重试靠 next_retry_at 做退避，
	// 没到点的任务必须留在队列里，否则会立刻重跑、把限流打成雪崩。
	now := Now()
	row := tx.QueryRowContext(ctx, `
		SELECT `+taskCols+` FROM review_task
		WHERE status=? AND (next_retry_at='' OR next_retry_at<=?)
		ORDER BY created_at LIMIT 1`, string(TaskQueued), now)
	t, err := scanTask(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	// 开跑时把「上一轮的结论」清掉。
	//
	// 不清的后果是面板前后矛盾：任务已经回到 running，页面上却还挂着上一轮的
	// error（含「将于 23:28:24 自动重试」这种时刻）、ocr_status=failed、
	// exit_code=1。用户看到的就是「数据不同步」。
	// session_id 必须留着——重试要靠它 --resume 续跑，见 ScheduleRetry。
	//
	// 统计字段与 result_json 同理必须一起清：上一轮 29 个文件全失败时
	// files_reviewed=29，重跑期间面板会继续显示「文件已审 29」，看起来像已经
	// 审完了；result_json 里的旧 coverage 也会被当成这一轮的进度。
	//
	// output_path 也必须清：路径按任务 ID 固定，不清的话重启时 reconcile 会看到
	// 上一轮那份结果文件还在，把它当成本轮结论收掉——任务刚开跑就被判失败并
	// 重新排队，attempt 一路涨到上限。清空后由 ocr.Runner 起跑时重新落库。
	if _, err := tx.ExecContext(ctx, `
		UPDATE review_task SET status=?, started_at=?, next_retry_at='',
			error='', message='', ocr_status='', exit_code=0, finished_at='',
			files_reviewed=0, comments_count=0, total_tokens=0, elapsed_ms=0, result_json='',
			ocr_pid=0, ocr_started_at='', output_path=''
		WHERE id=? AND status=?`,
		string(TaskRunning), now, t.ID, string(TaskQueued)); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	// 返回的必须是 claim **之后**的样子：拿着上一轮残留的 error/ocr_status
	// 去跑新的一轮，既会误导日志，也会让调用方以为上一轮的结论还成立。
	t.Status = TaskRunning
	t.StartedAt = now
	t.NextRetryAt = ""
	t.Error = ""
	t.Message = ""
	t.OCRStatus = ""
	t.ExitCode = 0
	t.FinishedAt = ""
	t.FilesReviewed = 0
	t.CommentsCount = 0
	t.TotalTokens = 0
	t.ElapsedMS = 0
	t.OCRPID = 0
	t.OCRStartedAt = ""
	t.OutputPath = ""
	return t, nil
}

type TaskFinish struct {
	Status        TaskStatus
	SessionID     string
	OCRStatus     string
	ExitCode      int
	Error         string
	Message       string
	FilesReviewed int
	CommentsCount int
	TotalTokens   int
	ElapsedMS     int64
	MergeBaseSHA  string
	ResultJSON    string
}

// FinishTask 写终态。
//
// session_id 用「非空才覆盖」：这一轮连结果文件都没产出时（ocr 找不到、
// 进程被 OOM 杀掉），f.SessionID 是空的，直接覆盖会把上一轮可用的 session
// 抹掉——面板上的「续跑」就此变成灰的，只能从零再烧一遍 token。
func (s *Store) FinishTask(ctx context.Context, id string, f TaskFinish) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE review_task SET status=?, finished_at=?,
			session_id=CASE WHEN ?<>'' THEN ? ELSE session_id END,
			ocr_status=?, exit_code=?, error=?, message=?, files_reviewed=?, comments_count=?,
			total_tokens=?, elapsed_ms=?, merge_base_sha=?, result_json=?
		WHERE id=?`,
		string(f.Status), Now(), f.SessionID, f.SessionID, f.OCRStatus, f.ExitCode, f.Error,
		f.Message, f.FilesReviewed, f.CommentsCount, f.TotalTokens, f.ElapsedMS,
		f.MergeBaseSHA, f.ResultJSON, id)
	return err
}

// RequestCancel 置位取消标记。worker 侧轮询该标记并终止子进程。
func (s *Store) RequestCancel(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE review_task SET cancel_requested=1
		WHERE id=? AND status IN (?,?)`,
		id, string(TaskQueued), string(TaskRunning))
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		// 已经在终态了：把它直接标成 canceled 也无意义，交给调用方判断
		return ErrNotFound
	}
	return nil
}

// CancelQueued 把还没被 worker 取走的任务直接置为 canceled。
func (s *Store) CancelQueued(ctx context.Context, id string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE review_task SET status=?, cancel_requested=1, finished_at=?
		WHERE id=? AND status=?`,
		string(TaskCanceled), Now(), id, string(TaskQueued))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *Store) IsCancelRequested(ctx context.Context, id string) (bool, error) {
	var v int
	err := s.db.QueryRowContext(ctx,
		`SELECT cancel_requested FROM review_task WHERE id=?`, id).Scan(&v)
	return v != 0, err
}

// RequeueStale 用于执行器崩溃后的恢复：把长时间停在 running 的任务放回队列。
// 不支持续跑（session 可能不完整），但比永远卡住好。
func (s *Store) RequeueStale(ctx context.Context, olderThan string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE review_task SET status=?, error=?, started_at='',
			ocr_pid=0, ocr_started_at=''
		WHERE status=? AND started_at<?`,
		string(TaskQueued), "执行器重启，任务重新排队", string(TaskRunning), olderThan)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// MarkResume 把 canceled 的任务重新排队，保留 session_id 供 --resume 使用。
func (s *Store) MarkResume(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE review_task SET status=?, cancel_requested=0, started_at='',
			finished_at='', error=''
		WHERE id=? AND status IN (?,?)`,
		string(TaskQueued), id, string(TaskCanceled), string(TaskFailed))
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---------- finding ----------

func (s *Store) ReplaceFindings(ctx context.Context, taskID string, fs []Finding) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM finding WHERE task_id=?`, taskID); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO finding(id,task_id,path,start_line,end_line,severity,category,
			content,existing_code,suggestion_code,fingerprint,is_new)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, f := range fs {
		if _, err := stmt.ExecContext(ctx, f.ID, taskID, f.Path, f.StartLine,
			f.EndLine, f.Severity, f.Category, f.Content, f.ExistingCode,
			f.SuggestionCode, f.Fingerprint, b2i(f.IsNew)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListFindings(ctx context.Context, taskID string) ([]Finding, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id,task_id,path,start_line,end_line,severity,category,content,
			existing_code,suggestion_code,fingerprint,is_new
		FROM finding WHERE task_id=?
		ORDER BY CASE severity WHEN 'critical' THEN 0 WHEN 'high' THEN 1
			WHEN 'medium' THEN 2 ELSE 3 END, path, start_line`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Finding
	for rows.Next() {
		var f Finding
		var isNew int
		if err := rows.Scan(&f.ID, &f.TaskID, &f.Path, &f.StartLine, &f.EndLine,
			&f.Severity, &f.Category, &f.Content, &f.ExistingCode,
			&f.SuggestionCode, &f.Fingerprint, &isNew); err != nil {
			return nil, err
		}
		f.IsNew = isNew != 0
		out = append(out, f)
	}
	return out, rows.Err()
}

// LastFingerprints 取同一 PR 上一个已完成任务的指纹集合，用于收敛判定。
func (s *Store) LastFingerprints(ctx context.Context, projectID string, prNumber int, excludeTaskID string) ([]string, error) {
	var taskID string
	err := s.db.QueryRowContext(ctx, `
		SELECT id FROM review_task
		WHERE project_id=? AND pr_number=? AND id<>? AND status=?
		ORDER BY created_at DESC LIMIT 1`,
		projectID, prNumber, excludeTaskID, string(TaskCompleted)).Scan(&taskID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT fingerprint FROM finding WHERE task_id=?`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var fp string
		if err := rows.Scan(&fp); err != nil {
			return nil, err
		}
		out = append(out, fp)
	}
	return out, rows.Err()
}

// ---------- dispatch ----------

func (s *Store) UpsertDispatch(ctx context.Context, d *Dispatch) error {
	now := Now()
	if d.CreatedAt == "" {
		d.CreatedAt = now
	}
	d.UpdatedAt = now
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO dispatch(id,task_id,channel,target,idempotency_key,status,
			http_code,attempts,last_error,external_id,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(task_id,channel,target) DO UPDATE SET
			status=excluded.status, http_code=excluded.http_code,
			attempts=dispatch.attempts+1, last_error=excluded.last_error,
			external_id=CASE WHEN excluded.external_id='' THEN dispatch.external_id ELSE excluded.external_id END,
			updated_at=excluded.updated_at`,
		d.ID, d.TaskID, d.Channel, d.Target, d.IdempotencyKey, d.Status,
		d.HTTPCode, d.Attempts, d.LastError, d.ExternalID, d.CreatedAt, d.UpdatedAt)
	return err
}

func (s *Store) ListDispatches(ctx context.Context, taskID string) ([]Dispatch, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id,task_id,channel,target,idempotency_key,status,http_code,attempts,
			last_error,external_id,created_at,updated_at
		FROM dispatch WHERE task_id=? ORDER BY created_at`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Dispatch
	for rows.Next() {
		var d Dispatch
		if err := rows.Scan(&d.ID, &d.TaskID, &d.Channel, &d.Target,
			&d.IdempotencyKey, &d.Status, &d.HTTPCode, &d.Attempts,
			&d.LastError, &d.ExternalID, &d.CreatedAt, &d.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ---------- pr_state ----------

func (s *Store) GetPRState(ctx context.Context, projectID string, prNumber int) (*PRState, error) {
	var st PRState
	err := s.db.QueryRowContext(ctx, `
		SELECT project_id,pr_number,head_sha,last_task_id,summary_comment_id,
			fix_rounds,converged,last_fingerprints,updated_at
		FROM pr_state WHERE project_id=? AND pr_number=?`,
		projectID, prNumber).Scan(&st.ProjectID, &st.PRNumber, &st.HeadSHA,
		&st.LastTaskID, &st.SummaryCommentID, &st.FixRounds, &st.Converged,
		&st.LastFingerprints, &st.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &st, nil
}

func (s *Store) UpsertPRState(ctx context.Context, st *PRState) error {
	st.UpdatedAt = Now()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO pr_state(project_id,pr_number,head_sha,last_task_id,
			summary_comment_id,fix_rounds,converged,last_fingerprints,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?)
		ON CONFLICT(project_id,pr_number) DO UPDATE SET
			head_sha=excluded.head_sha, last_task_id=excluded.last_task_id,
			summary_comment_id=excluded.summary_comment_id,
			fix_rounds=excluded.fix_rounds, converged=excluded.converged,
			last_fingerprints=excluded.last_fingerprints,
			updated_at=excluded.updated_at`,
		st.ProjectID, st.PRNumber, st.HeadSHA, st.LastTaskID,
		st.SummaryCommentID, st.FixRounds, b2i(st.Converged),
		st.LastFingerprints, st.UpdatedAt)
	return err
}

// ---------- helpers ----------

func orEmpty(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") ||
		strings.Contains(msg, "constraint failed: UNIQUE")
}

// ScheduleRetry 把失败任务放回队列，并设定下次重试时间。
//
// sessionID 必须一起写进来：ocr 的 --resume 会复用已完成的文件，
// 所以重试是接着上次的进度跑，不重新烧一遍 token。之前这里漏了它，
// 结果每次自动重试都开了新 session（日志里 resume=false），
// 与「重试要保留 session_id」的约定正好相反。
//
// 注意 errMsg 只放**失败原因**，不要拼「将于几点重试」：那是 next_retry_at
// 的职责，拼进文本就会在任务重新开跑后变成一句过期的假话。
func (s *Store) ScheduleRetry(ctx context.Context, id string, attempt int, nextAt time.Time, errMsg, sessionID string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE review_task SET status=?, attempt=?, next_retry_at=?, error=?,
			session_id=CASE WHEN ?<>'' THEN ? ELSE session_id END,
			started_at='', finished_at='', cancel_requested=0,
			ocr_pid=0, ocr_started_at=''
		WHERE id=?`,
		string(TaskQueued), attempt, FormatTime(nextAt), errMsg, sessionID, sessionID, id)
	return err
}

// ResetForManualRetry 手动重试：清零重试计数、立刻可跑。
func (s *Store) ResetForManualRetry(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE review_task SET status=?, attempt=0, next_retry_at='', error='',
			started_at='', finished_at='', cancel_requested=0,
			ocr_pid=0, ocr_started_at=''
		WHERE id=? AND status IN (?,?,?)`,
		string(TaskQueued), id, string(TaskFailed), string(TaskCanceled), string(TaskCompleted))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
