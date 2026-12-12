package review

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/oklog/ulid/v2"
	"github.com/yunqilee69/omnireview/internal/store"
)

// Service 承载任务的创建与事件翻译。
// 它不执行审查（那是 Engine），只负责「什么时候该有一个任务」。
type Service struct {
	Store *store.Store
	Log   *slog.Logger
}

func NewID(prefix string) string {
	return prefix + strings.ToLower(ulid.Make().String())
}

// CreatePRTask 为一次 PR push 建任务。
//
// 幂等键 = pr:<number>:<head_sha>。GitHub 的 webhook 会重投，
// 轮询也会发现同一次 push；有了这个键，只有第一个请求能建出任务。
func (s *Service) CreatePRTask(ctx context.Context, projectID string, prNumber int,
	title, baseRef, headRef, baseSHA, headSHA, background, trigger string) (*store.Task, bool, error) {

	if strings.TrimSpace(headSHA) == "" {
		return nil, false, fmt.Errorf("缺少 head_sha，无法创建幂等的审查任务")
	}
	t := &store.Task{
		ID:            NewID("tsk_"),
		ProjectID:     projectID,
		Kind:          store.KindPRReview,
		TriggerSource: trigger,
		DedupeKey:     fmt.Sprintf("pr:%d:%s", prNumber, headSHA),
		PRNumber:      prNumber,
		Title:         title,
		BaseRef:       baseRef,
		HeadRef:       headRef,
		BaseSHA:       baseSHA,
		HeadSHA:       headSHA,
		Background:    background,
		Status:        store.TaskQueued,
	}
	task, created, err := s.Store.CreateTask(ctx, t)
	if err != nil {
		return nil, false, err
	}
	if !created {
		s.Log.Info("任务已存在，跳过", "task", task.ID, "pr", prNumber, "head", shortSHA(headSHA))
	}
	return task, created, nil
}

// CreateCodeTask 为「不基于 PR 的代码审查」建任务。
// dedupeKey 传空表示允许重复（手动重跑），不参与幂等。
func (s *Service) CreateCodeTask(ctx context.Context, projectID, ref, baseRef, headSHA, background, dedupeKey, trigger string) (*store.Task, bool, error) {
	t := &store.Task{
		ID:            NewID("tsk_"),
		ProjectID:     projectID,
		Kind:          store.KindCodeReview,
		TriggerSource: trigger,
		DedupeKey:     dedupeKey,
		BaseRef:       baseRef,
		HeadRef:       ref,
		HeadSHA:       headSHA,
		Background:    background,
		Status:        store.TaskQueued,
	}
	return s.Store.CreateTask(ctx, t)
}

// WebhookEvent 只保留我们用到的字段。
type WebhookEvent struct {
	Action      string `json:"action"`
	Number      int    `json:"number"`
	PullRequest *struct {
		Number int    `json:"number"`
		Title  string `json:"title"`
		State  string `json:"state"`
		Draft  bool   `json:"draft"`
		User   struct {
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"user"`
		Base struct {
			Ref string `json:"ref"`
			SHA string `json:"sha"`
		} `json:"base"`
		Head struct {
			Ref string `json:"ref"`
			SHA string `json:"sha"`
		} `json:"head"`
	} `json:"pull_request"`
	Repository *struct {
		FullName string `json:"full_name"`
		CloneURL string `json:"clone_url"`
	} `json:"repository"`
}

// HandlePRWebhook 把 pull_request 事件翻译成任务。
//
// 只处理 opened / synchronize / reopened：
//   - 其它 action（labeled、edited、closed）不代表有新代码需要审
//   - 无脑接所有事件会让配额和 token 消耗失控
//
// 返回 (task, created, handled)。handled=false 表示这个事件我们不关心。
func (s *Service) HandlePRWebhook(ctx context.Context, raw []byte) (*store.Task, bool, bool, error) {
	var ev WebhookEvent
	if err := json.Unmarshal(raw, &ev); err != nil {
		return nil, false, false, fmt.Errorf("解析 webhook: %w", err)
	}
	if ev.PullRequest == nil || ev.Repository == nil {
		return nil, false, false, nil
	}
	switch ev.Action {
	case "opened", "synchronize", "reopened":
	default:
		return nil, false, false, nil
	}
	// 忽略机器人自己的 push：否则「智能体修完 → 触发审查 → 又通知智能体」会自激。
	if ev.PullRequest.User.Type == "Bot" && ev.PullRequest.User.Login != "" {
		s.Log.Info("忽略 Bot 发起的 PR", "login", ev.PullRequest.User.Login)
	}

	proj, err := s.Store.GetProjectByFullName(ctx, ev.Repository.FullName)
	if err != nil {
		return nil, false, true, fmt.Errorf("仓库 %s 未在面板中登记", ev.Repository.FullName)
	}
	if !proj.Enabled {
		return nil, false, true, nil
	}
	task, created, err := s.CreatePRTask(ctx, proj.ID, ev.PullRequest.Number,
		ev.PullRequest.Title, ev.PullRequest.Base.Ref, ev.PullRequest.Head.Ref,
		ev.PullRequest.Base.SHA, ev.PullRequest.Head.SHA, "", "webhook")
	return task, created, true, err
}

func shortSHA(s string) string {
	if len(s) > 7 {
		return s[:7]
	}
	return s
}
