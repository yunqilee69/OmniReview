// Package ocr 封装 Alibaba OpenCodeReview CLI 的调用与结果解析。
//
// 本文件中的 JSON 结构体是**实测**得到的契约，不是文档推测。
// 采集方式见 docs/ocr-contract.md，样本见 testdata/。
package ocr

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// Status 是 ocr 自报的执行结果。
//
// 注意：这是 **ocr 的视角**，不是我们的任务状态。
// 关键陷阱——用户中断时 ocr 报的是 status=failed，只在 message 里出现 "(cancelled)"：
//
//	{"status":"failed","message":"Review failed (cancelled): 0 finding(s); 8 of 8 selected item(s) failed."}
//
// 所以任务状态必须由我们自己持有（internal/review），不能照抄 Status。
type Status string

const (
	StatusComplete Status = "complete"
	StatusFailed   Status = "failed"
	StatusSkipped  Status = "skipped"
)

// Result 对应 `ocr review --format json --output <file>` 的完整输出。
//
// 顶层键（实测）：status, llm, message, summary, tool_calls, comments,
// groups, session_id, manifest, retry_report
type Result struct {
	Status      Status       `json:"status"`
	LLM         *LLMInfo     `json:"llm,omitempty"`
	Message     string       `json:"message"`
	Summary     Summary      `json:"summary"`
	ToolCalls   *ToolCalls   `json:"tool_calls,omitempty"`
	Comments    []Comment    `json:"comments"`
	Groups      []Group      `json:"groups,omitempty"`
	SessionID   string       `json:"session_id"`
	Manifest    *Manifest    `json:"manifest,omitempty"`
	RetryReport *RetryReport `json:"retry_report,omitempty"`
}

type LLMInfo struct {
	Model string `json:"model"`
}

type Summary struct {
	FilesReviewed int    `json:"files_reviewed"`
	Comments      int    `json:"comments"`
	TotalTokens   int    `json:"total_tokens"`
	InputTokens   int    `json:"input_tokens"`
	OutputTokens  int    `json:"output_tokens"`
	Elapsed       string `json:"elapsed"`
}

type ToolCalls struct {
	Total          int            `json:"total"`
	ByTool         map[string]int `json:"by_tool"`
	Failure        int            `json:"failure"`
	FailureByTool  map[string]int `json:"failure_by_tool"`
	FailureDetails []any          `json:"failure_details"`
}

// Comment 是单条审查发现。
//
// 实测字段（比早期文档推测少了 file/rule_id/fingerprint，多了 existing_code/thinking）：
//
//	path, content, suggestion_code, existing_code,
//	start_line, end_line, category, severity, thinking
//
// 两个后果，别踩：
//  1. 没有 finding 级 fingerprint —— 收敛判定要自己算，见 Fingerprint()。
//  2. 没有 rule_id —— 无法按规则维度统计，只能按 category。
type Comment struct {
	Path string `json:"path"`
	// Content 是自然语言描述。措辞会随模型/温度变化，**不能**用作指纹。
	Content string `json:"content"`
	// SuggestionCode 是可落地的修复代码；与 ExistingCode 成对出现时可以直接
	// 渲染成 GitHub 的 ```suggestion 块，让开发者一键应用。
	SuggestionCode string `json:"suggestion_code"`
	// ExistingCode 是被命中的原始代码片段，措辞无关、最稳定，指纹以它为锚。
	ExistingCode string `json:"existing_code"`
	StartLine    int    `json:"start_line"`
	EndLine      int    `json:"end_line"`
	Category     string `json:"category"`
	Severity     string `json:"severity"`
	// Thinking 是模型自述的推理过程，仅用于排障，不投递给下游。
	Thinking string `json:"thinking"`
}

// Group 只在整组失败时出现，标识失败的批次。
type Group struct {
	Label string   `json:"label"`
	Files []string `json:"files"`
}

type Manifest struct {
	SchemaVersion string            `json:"schema_version"`
	RunID         string            `json:"run_id"`
	Operation     string            `json:"operation"`
	TerminalState string            `json:"terminal_state"`
	Input         ManifestInput     `json:"input"`
	Execution     ManifestExecution `json:"execution"`
	Coverage      Coverage          `json:"coverage"`
	ElapsedMS     int64             `json:"elapsed_ms"`
}

type ManifestInput struct {
	// Mode: workspace | commit | range
	Mode                 string `json:"mode"`
	RequestedHead        string `json:"requested_head"`
	ResolvedBase         string `json:"resolved_base"`
	ResolvedHead         string `json:"resolved_head"`
	ExactRange           string `json:"exact_range"`
	SourceArtifactSHA256 string `json:"source_artifact_sha256"`
}

type ManifestExecution struct {
	OCRVersion            string `json:"ocr_version"`
	Model                 string `json:"model"`
	ConfiguredConcurrency int    `json:"configured_concurrency"`
	MaxToolRequestTimes   int    `json:"max_tool_request_times"`
	RuleConfigSHA256      string `json:"rule_config_sha256"`
	RuntimeConfigSHA256   string `json:"runtime_config_sha256"`
}

// Coverage 是「有没有漏文件」的唯一可信来源。
// selected - (completed ∪ reused) 就是没跑到的部分，面板必须暴露这个差值。
type Coverage struct {
	Selected  []CoverageItem `json:"selected"`
	Completed []CoverageItem `json:"completed"`
	Reused    []CoverageItem `json:"reused"`
	Failed    []CoverageItem `json:"failed"`
	Waived    []CoverageItem `json:"waived"`
	Excluded  []CoverageItem `json:"excluded"`
}

// CoverageStats 把 Coverage 折成可展示的计数。
func (c Coverage) Stats() CoverageStats {
	return CoverageStats{
		Selected:  len(c.Selected),
		Completed: len(c.Completed),
		Reused:    len(c.Reused),
		Failed:    len(c.Failed),
		Waived:    len(c.Waived),
		Excluded:  len(c.Excluded),
	}
}

// Incomplete 返回选了但没跑完的文件数，0 表示这次审查覆盖是完整的。
func (c Coverage) Incomplete() int {
	done := make(map[string]struct{}, len(c.Completed)+len(c.Reused))
	for _, it := range c.Completed {
		done[it.ItemID] = struct{}{}
	}
	for _, it := range c.Reused {
		done[it.ItemID] = struct{}{}
	}
	n := 0
	for _, it := range c.Selected {
		if _, ok := done[it.ItemID]; !ok {
			n++
		}
	}
	return n
}

type CoverageStats struct {
	Selected  int `json:"selected"`
	Completed int `json:"completed"`
	Reused    int `json:"reused"`
	Failed    int `json:"failed"`
	Waived    int `json:"waived"`
	Excluded  int `json:"excluded"`
}

type CoverageItem struct {
	ItemID      string `json:"item_id"`
	Path        string `json:"path"`
	Fingerprint string `json:"fingerprint"`
	// Classification 是失败归类（如 "provider"），决定重试有没有意义。
	Classification string `json:"classification"`
	Reason         string `json:"reason"`
}

// UnmarshalJSON 兼容两种形态：对象 {path,reason,...} 与裸字符串 "a.go"。
func (c *CoverageItem) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		c.Path = s
		return nil
	}
	type alias CoverageItem
	return json.Unmarshal(b, (*alias)(c))
}

// RetryReport 是失败时最有价值的排障材料：它会告诉你
// 「哪个文件、第几次尝试、在 http 阶段、返回了多少」。
type RetryReport struct {
	SchemaVersion     string         `json:"schema_version"`
	TotalRequests     int            `json:"total_requests"`
	RetriedRequests   int            `json:"retried_requests"`
	TotalRetries      int            `json:"total_retries"`
	RecoveredRequests int            `json:"recovered_requests"`
	FailedRequests    int            `json:"failed_requests"`
	CancelledRequests int            `json:"cancelled_requests"`
	Requests          []RetryRequest `json:"requests"`
}

type RetryRequest struct {
	LogicalRequestID string         `json:"logical_request_id"`
	Provider         string         `json:"provider"`
	Model            string         `json:"model"`
	FilePath         string         `json:"file_path"`
	TaskType         string         `json:"task_type"`
	RequestNo        int            `json:"request_no"`
	Outcome          string         `json:"outcome"`
	Attempts         []RetryAttempt `json:"attempts"`
}

type RetryAttempt struct {
	Attempt             int    `json:"attempt"`
	Outcome             string `json:"outcome"`
	ErrorClass          string `json:"error_class"`
	FailurePhase        string `json:"failure_phase"`
	StatusCode          int    `json:"status_code"`
	DurationToHeadersMS int    `json:"duration_to_headers_ms"`
}

// IsCancelled 判断这次失败是不是「被人为中断」造成的。
//
// 实测：中断时 retry_report 里会留下 error_class="cancelled"、
// failure_phase="context"、status_code=0，而 provider 故障是
// error_class="provider"、failure_phase="http"、status_code=4xx。
// 这比去正则匹配 message 里的 "(cancelled)" 可靠得多。
func (r *Result) IsCancelled() bool {
	if r == nil {
		return false
	}
	if r.RetryReport != nil {
		for _, req := range r.RetryReport.Requests {
			for _, a := range req.Attempts {
				if a.ErrorClass == "cancelled" || a.FailurePhase == "context" {
					return true
				}
			}
		}
		if r.RetryReport.CancelledRequests > 0 {
			return true
		}
	}
	// 兜底：message 里带 (cancelled)
	return strings.Contains(r.Message, "(cancelled)")
}

// FirstProviderError 返回第一个 provider 级失败的简述，供面板与日志使用。
func (r *RetryReport) FirstProviderError() string {
	if r == nil {
		return ""
	}
	for _, req := range r.Requests {
		for _, a := range req.Attempts {
			if a.Outcome == "error" {
				return req.FilePath + ": " + a.ErrorClass +
					" @" + a.FailurePhase + " status=" + strconv.Itoa(a.StatusCode)
			}
		}
	}
	return ""
}

// ParseResult 解析 ocr 输出文件。
func ParseResult(b []byte) (*Result, error) {
	var r Result
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// ElapsedDuration 把 "1m26s" 这类字符串转成 Duration，失败返回 0。
func (s Summary) ElapsedDuration() time.Duration {
	d, err := time.ParseDuration(s.Elapsed)
	if err != nil {
		return time.Duration(0)
	}
	return d
}
