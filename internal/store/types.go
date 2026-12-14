package store

import "time"

// Task status，由我们持有，不照抄 ocr 的 status。
type TaskStatus string

const (
	TaskQueued    TaskStatus = "queued"
	TaskRunning   TaskStatus = "running"
	TaskCompleted TaskStatus = "completed"
	TaskFailed    TaskStatus = "failed"
	// TaskCanceled 表示被人为中断。ocr 自己会把它报成 failed，
	// 只有我们记录了 "是我们发的信号" 才知道真相。
	TaskCanceled TaskStatus = "canceled"
)

// Task kind
type TaskKind string

const (
	// KindPRReview 审一个 PR 的范围（merge-base(base,head)..head）
	KindPRReview TaskKind = "pr_review"
	// KindCodeReview 审一个 ref 或整个仓库（手动 / 定时）
	KindCodeReview TaskKind = "code_review"
)

func Now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func FormatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func ParseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

type Project struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Provider       string `json:"provider"`
	RepoFullName   string `json:"repo_full_name"`
	RepoURL        string `json:"repo_url"`
	DefaultBranch  string `json:"default_branch"`
	Enabled        bool   `json:"enabled"`
	AccessTokenEnc string `json:"-"`

	LLMProfileID    string `json:"llm_profile_id"`
	Effort          string `json:"effort"`
	Concurrency     int    `json:"concurrency"`
	TimeoutMin      int    `json:"timeout_min"`
	MaxTokensBudget int    `json:"max_tokens_budget"`
	RulesJSON       string `json:"rules_json"`
	RuleSetIDs      string `json:"rule_set_ids"`
	Thinking        string `json:"thinking"`
	RulePath        string `json:"rule_path"`
	Exclude         string `json:"exclude"`

	ReportSeverity string `json:"report_severity"`
	NotifySeverity string `json:"notify_severity"`

	DispatchJSON string `json:"dispatch_json"`
	AutoFix      bool   `json:"auto_fix"`
	MaxFixRounds int    `json:"max_fix_rounds"`
	MaxAttempts  int    `json:"max_attempts"`

	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`

	// 运行时填充，不落库
	HasToken bool `json:"has_token"`
}

// DispatchTarget 是 project.dispatch_json 的元素。
type DispatchTarget struct {
	Channel string `json:"channel"` // pr_summary | pr_line_comment | webhook | wecom
	URL     string `json:"url,omitempty"`
	Secret  string `json:"secret,omitempty"`
	Enabled bool   `json:"enabled"`
}

type LLMProfile struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	BaseURL         string `json:"base_url"`
	Model           string `json:"model"`
	Protocol        string `json:"protocol"`
	TokenEnc        string `json:"-"`
	ThinkingOptions string `json:"thinking_options"`
	DefaultThinking string `json:"default_thinking"`
	HasToken        bool   `json:"has_token"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
}

type Task struct {
	ID            string   `json:"id"`
	ProjectID     string   `json:"project_id"`
	Kind          TaskKind `json:"kind"`
	TriggerSource string   `json:"trigger"`
	DedupeKey     string   `json:"dedupe_key"`

	PRNumber     int    `json:"pr_number"`
	Title        string `json:"title"`
	BaseRef      string `json:"base_ref"`
	HeadRef      string `json:"head_ref"`
	BaseSHA      string `json:"base_sha"`
	HeadSHA      string `json:"head_sha"`
	MergeBaseSHA string `json:"merge_base_sha"`
	// Background 是本次审查的补充信息（需求背景、关注点），透传给 ocr --background
	Background string `json:"background"`

	Status          TaskStatus `json:"status"`
	CancelRequested bool       `json:"cancel_requested"`
	Attempt         int        `json:"attempt"`
	NextRetryAt     string     `json:"next_retry_at"`

	SessionID string `json:"session_id"`
	OCRStatus string `json:"ocr_status"`
	ExitCode  int    `json:"exit_code"`
	Error     string `json:"error"`
	Message   string `json:"message"`

	// ocr 子进程的现场。合进 serve 之后，一次审查期间面板重启是唯一会
	// 「没人 wait 子进程」的时刻，全靠这三列把任务认回来。
	//
	// OCRPID 复用风险由 OCRStartedAt 兜：pid 会被复用，光看 pid 活着
	// 会把无关进程当成「还在跑」。
	OCRPID       int    `json:"ocr_pid"`
	OCRStartedAt string `json:"ocr_started_at"`
	// OutputPath 是 ocr --output 的落点，必须确定且可重现：
	// 否则重启之后连结果文件叫什么都不知道。
	OutputPath string `json:"output_path"`

	FilesReviewed int   `json:"files_reviewed"`
	CommentsCount int   `json:"comments_count"`
	TotalTokens   int   `json:"total_tokens"`
	ElapsedMS     int64 `json:"elapsed_ms"`

	CreatedAt  string `json:"created_at"`
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at"`
}

type Finding struct {
	ID             string `json:"id"`
	TaskID         string `json:"task_id"`
	Path           string `json:"path"`
	StartLine      int    `json:"start_line"`
	EndLine        int    `json:"end_line"`
	Severity       string `json:"severity"`
	Category       string `json:"category"`
	Content        string `json:"content"`
	ExistingCode   string `json:"existing_code"`
	SuggestionCode string `json:"suggestion_code"`
	Fingerprint    string `json:"fingerprint"`
	IsNew          bool   `json:"is_new"`
}

type Dispatch struct {
	ID             string `json:"id"`
	TaskID         string `json:"task_id"`
	Channel        string `json:"channel"`
	Target         string `json:"target"`
	IdempotencyKey string `json:"idempotency_key"`
	Status         string `json:"status"`
	HTTPCode       int    `json:"http_code"`
	Attempts       int    `json:"attempts"`
	LastError      string `json:"last_error"`
	ExternalID     string `json:"external_id"`
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
}

type PRState struct {
	ProjectID        string `json:"project_id"`
	PRNumber         int    `json:"pr_number"`
	HeadSHA          string `json:"head_sha"`
	LastTaskID       string `json:"last_task_id"`
	SummaryCommentID int64  `json:"summary_comment_id"`
	FixRounds        int    `json:"fix_rounds"`
	Converged        bool   `json:"converged"`
	LastFingerprints string `json:"last_fingerprints"`
	UpdatedAt        string `json:"updated_at"`
}
