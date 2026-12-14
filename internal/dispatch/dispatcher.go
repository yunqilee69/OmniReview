package dispatch

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/yunqilee69/omnireview/internal/github"
	"github.com/yunqilee69/omnireview/internal/ocr"
	"github.com/yunqilee69/omnireview/internal/secret"
	"github.com/yunqilee69/omnireview/internal/store"
)

// maxInlineComments 是一轮最多发出的行级评论数。
//
// 为什么要有上限：一次审查轻松给出 20+ 条发现，全量行内评论会把 PR
// 变成一个红色警告墙。实测 AI 评论的采纳率只有 0.9%–19.2%，
// 唯一能做的是把「必须看的那几条」放在最前面，其余折进摘要。
const maxInlineComments = 25

const (
	ChannelPRSummary     = "pr_summary"
	ChannelPRLineComment = "pr_line_comment"
	ChannelWebhook       = "webhook"
	ChannelWeCom         = "wecom"
)

type Dispatcher struct {
	Store         *store.Store
	Box           *secret.Box
	Log           *slog.Logger
	GitHubAPIBase string
	HTTP          *http.Client
}

func (d *Dispatcher) http() *http.Client {
	if d.HTTP != nil {
		return d.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

// Dispatch 按项目配置把一次审查结果分发出去。
//
// 失败只记录、不返回致命错误：分发失败不应该让任务变成 failed，
// 否则重跑整条审查（烧 token）只为补一条评论。
func (d *Dispatcher) Dispatch(ctx context.Context, taskID string) error {
	task, err := d.Store.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	proj, err := d.Store.GetProject(ctx, task.ProjectID)
	if err != nil {
		return err
	}
	findings, err := d.Store.ListFindings(ctx, taskID)
	if err != nil {
		return err
	}
	SortFindings(findings)

	targets := parseTargets(proj.DispatchJSON)
	if len(targets) == 0 {
		// 默认行为：至少回写摘要，否则这个任务等于没跑
		targets = []store.DispatchTarget{{Channel: ChannelPRSummary, Enabled: true}}
	}

	hasPR := task.PRNumber > 0
	var gh *github.Client
	needsGitHub := false
	for _, t := range targets {
		if t.Enabled && (t.Channel == ChannelPRSummary || t.Channel == ChannelPRLineComment) {
			needsGitHub = true
		}
	}
	if needsGitHub && hasPR {
		token, terr := d.Box.Open(proj.AccessTokenEnc)
		// 拿不到令牌就只把 client 留空，原因交给下面的渠道循环逐条记录。
		// 这里不再额外记一条：否则同一个「缺令牌」会在 dispatch 表里出现两行
		// （target=github 与 target=pr），面板上像是发了两次、失败两次。
		if terr == nil && token != "" {
			gh = github.New(d.GitHubAPIBase, token)
		}
	}

	reported := filterSeverity(findings, proj.ReportSeverity)
	notified := filterSeverity(findings, proj.NotifySeverity)

	var inlineCount int
	for _, t := range targets {
		if !t.Enabled {
			continue
		}
		// 非 PR 任务（分支 / 提交审查）根本没有 PR 可回写：连「跳过」记录都不留。
		//
		// 之前每个 code_review 任务都会在这里落一条「该任务不是 PR 审查（没有 PR 号），
		// 跳过 PR 回写」，面板上看着像「跑完了却什么都没发生」，实际是本来无处可写。
		if !hasPR && (t.Channel == ChannelPRSummary || t.Channel == ChannelPRLineComment) {
			continue
		}
		switch t.Channel {
		case ChannelPRLineComment:
			if gh == nil {
				d.record(ctx, taskID, ChannelPRLineComment, "pr", "skipped", 0, d.noGitHubReason(hasPR, proj))
				continue
			}
			inlineCount = d.postInline(ctx, gh, proj, task, reported)
		case ChannelPRSummary:
			if gh == nil {
				d.record(ctx, taskID, ChannelPRSummary, "pr", "skipped", 0, d.noGitHubReason(hasPR, proj))
				continue
			}
			d.upsertSummary(ctx, gh, proj, task, findings, inlineCount)
		case ChannelWebhook:
			d.postWebhook(ctx, proj, task, notified, t)
		case ChannelWeCom:
			d.postWeCom(ctx, proj, task, notified, t)
		}
	}
	return nil
}

// noGitHubReason 给出「为什么不回写 PR」的可读原因。
// 不写清楚的话，code_review 任务在面板上看起来就像「跑完了但什么都没发生」。
func (d *Dispatcher) noGitHubReason(hasPR bool, proj *store.Project) string {
	if !hasPR {
		return "该任务不是 PR 审查（没有 PR 号），跳过 PR 回写；如需回归 PR 请用 pr_review 类型"
	}
	if proj.AccessTokenEnc == "" {
		return "项目未配置仓库访问令牌，无法回写 PR"
	}
	return "GitHub 客户端不可用"
}

// postInline 发一批行级评论，返回成功发出的条数。
func (d *Dispatcher) postInline(ctx context.Context, gh *github.Client, proj *store.Project,
	task *store.Task, findings []store.Finding) int {

	owner, repo, err := github.ParseOwnerRepo(proj.RepoFullName)
	if err != nil {
		d.Log.Error("仓库全名非法", "project", proj.ID, "err", err)
		return 0
	}
	if d.alreadyDone(ctx, task.ID, ChannelPRLineComment) {
		return 0
	}

	files, err := gh.ListPullFiles(ctx, owner, repo, task.PRNumber)
	if err != nil {
		d.record(ctx, task.ID, ChannelPRLineComment, "pr", "failed", 0,
			"拉取 PR 文件失败: "+err.Error())
		return 0
	}
	commentable := github.CommentableLines(files)

	var comments []github.ReviewComment
	for _, f := range findings {
		if len(comments) >= maxInlineComments {
			break
		}
		lines, ok := commentable[f.Path]
		if !ok {
			continue
		}
		if _, ok := lines[f.EndLine]; !ok {
			// 目标行不在 hunk 内：硬发必然 422。折进摘要，不在这里纠缠。
			continue
		}
		c := github.ReviewComment{
			Path: f.Path,
			Line: f.EndLine,
			Side: "RIGHT",
			Body: RenderInlineBody(task.ID, f),
		}
		// 多行发现：若起始行也在 diff 内，用 start_line 扩展评论范围，
		// 这样 suggestion 块能替换整段，而不是只替换最后一行。
		if f.StartLine > 0 && f.StartLine < f.EndLine {
			if _, ok := lines[f.StartLine]; ok {
				c.StartLine = f.StartLine
				c.StartLineSide = "RIGHT"
			}
		}
		comments = append(comments, c)
	}

	if len(comments) == 0 {
		d.record(ctx, task.ID, ChannelPRLineComment, "pr", "skipped", 0,
			"没有可定位到 diff 的发现")
		return 0
	}

	body := fmt.Sprintf("OmniReview 自动审查：共 %d 条发现定位到具体代码行。", len(comments))
	_, err = gh.CreateReview(ctx, owner, repo, task.PRNumber, task.HeadSHA, body, comments)
	if err != nil {
		var apiErr *github.APIError
		msg := err.Error()
		if errors.As(err, &apiErr) && apiErr.IsValidation() {
			msg = "GitHub 拒绝了这批行级评论（多半是行号不在 diff 内）: " + apiErr.Body
		}
		d.record(ctx, task.ID, ChannelPRLineComment, "pr", "failed", 0, msg)
		return 0
	}
	d.record(ctx, task.ID, ChannelPRLineComment, "pr", "ok", 0, "")
	return len(comments)
}

// upsertSummary 维护「每个 PR 只有一条摘要评论」。
func (d *Dispatcher) upsertSummary(ctx context.Context, gh *github.Client, proj *store.Project,
	task *store.Task, findings []store.Finding, inlineCount int) {

	owner, repo, err := github.ParseOwnerRepo(proj.RepoFullName)
	if err != nil {
		return
	}

	in := RenderInput{
		ProjectID:   proj.ID,
		PRNumber:    task.PRNumber,
		Task:        task,
		Findings:    findings,
		InlineCount: inlineCount,
	}
	if raw, rerr := d.Store.GetTaskResultJSON(ctx, task.ID); rerr == nil && raw != "" {
		if r, perr := ocr.ParseResult([]byte(raw)); perr == nil && r.Manifest != nil {
			in.HasCoverage = true
			in.Coverage = r.Manifest.Coverage.Stats()
			in.Incomplete = r.Manifest.Coverage.Incomplete()
		}
	}
	body := RenderSummary(in)

	// 先尝试更新已有摘要评论
	if st, serr := d.Store.GetPRState(ctx, proj.ID, task.PRNumber); serr == nil && st.SummaryCommentID != 0 {
		if uerr := gh.UpdateIssueComment(ctx, owner, repo, st.SummaryCommentID, body); uerr == nil {
			d.record(ctx, task.ID, ChannelPRSummary, "pr", "ok", 0, "")
			return
		}
		// 更新失败（评论被删/权限变更）→ 退回新建
	}

	id, err := gh.CreateIssueComment(ctx, owner, repo, task.PRNumber, body)
	if err != nil {
		d.record(ctx, task.ID, ChannelPRSummary, "pr", "failed", 0, err.Error())
		return
	}
	d.record(ctx, task.ID, ChannelPRSummary, "pr", "ok", 0, "")

	st, serr := d.Store.GetPRState(ctx, proj.ID, task.PRNumber)
	if serr != nil || st == nil {
		st = &store.PRState{ProjectID: proj.ID, PRNumber: task.PRNumber, LastFingerprints: "[]"}
	}
	st.SummaryCommentID = id
	st.LastTaskID = task.ID
	st.HeadSHA = task.HeadSHA
	if err := d.Store.UpsertPRState(ctx, st); err != nil {
		d.Log.Warn("保存 PR 状态失败", "err", err)
	}
}

// ResultPayload 是投给外部（含开发智能体）的稳定契约。
type ResultPayload struct {
	Schema     string            `json:"schema"`
	TaskID     string            `json:"task_id"`
	Conclusion string            `json:"conclusion"`
	Project    ProjectRef        `json:"project"`
	PR         *PRRef            `json:"pr,omitempty"`
	Counts     map[string]int    `json:"counts"`
	Findings   []FindingPayload  `json:"findings"`
	Meta       map[string]string `json:"meta,omitempty"`
}

type ProjectRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Repo string `json:"repo"`
}

type PRRef struct {
	Number  int    `json:"number"`
	Title   string `json:"title"`
	HeadSHA string `json:"head_sha"`
	BaseRef string `json:"base_ref"`
	HeadRef string `json:"head_ref"`
}

type FindingPayload struct {
	File           string `json:"file"`
	StartLine      int    `json:"start_line"`
	EndLine        int    `json:"end_line"`
	Severity       string `json:"severity"`
	Category       string `json:"category"`
	Content        string `json:"content"`
	ExistingCode   string `json:"existing_code,omitempty"`
	SuggestionCode string `json:"suggestion_code,omitempty"`
	Fingerprint    string `json:"fingerprint"`
}

func buildPayload(proj *store.Project, task *store.Task, findings []store.Finding) ResultPayload {
	p := ResultPayload{
		Schema:   "omnireview.result.v1",
		TaskID:   task.ID,
		Project:  ProjectRef{ID: proj.ID, Name: proj.Name, Repo: proj.RepoFullName},
		Findings: make([]FindingPayload, 0, len(findings)),
	}
	if task.PRNumber > 0 {
		p.PR = &PRRef{Number: task.PRNumber, Title: task.Title,
			HeadSHA: task.HeadSHA, BaseRef: task.BaseRef, HeadRef: task.HeadRef}
	}
	counts := map[string]int{}
	for _, f := range findings {
		counts[f.Severity]++
		p.Findings = append(p.Findings, FindingPayload{
			File: f.Path, StartLine: f.StartLine, EndLine: f.EndLine,
			Severity: f.Severity, Category: f.Category, Content: f.Content,
			ExistingCode: f.ExistingCode, SuggestionCode: f.SuggestionCode,
			Fingerprint: f.Fingerprint,
		})
	}
	p.Counts = counts
	switch {
	case task.Status == store.TaskFailed:
		p.Conclusion = "failed"
	case len(findings) == 0:
		p.Conclusion = "clean"
	default:
		p.Conclusion = "actionable"
	}
	p.Meta = map[string]string{
		"ocr_status": task.OCRStatus,
		"session_id": task.SessionID,
		"tokens":     fmt.Sprint(task.TotalTokens),
		"elapsed_ms": fmt.Sprint(task.ElapsedMS),
	}
	return p
}

func (d *Dispatcher) postWebhook(ctx context.Context, proj *store.Project, task *store.Task,
	findings []store.Finding, t store.DispatchTarget) {
	if t.URL == "" {
		d.record(ctx, task.ID, ChannelWebhook, "", "skipped", 0, "未配置 URL")
		return
	}
	payload := buildPayload(proj, task, findings)
	raw, err := json.Marshal(payload)
	if err != nil {
		d.record(ctx, task.ID, ChannelWebhook, t.URL, "failed", 0, err.Error())
		return
	}
	code, err := d.send(ctx, t.URL, raw, t.Secret)
	if err != nil {
		d.record(ctx, task.ID, ChannelWebhook, t.URL, "failed", code, err.Error())
		return
	}
	d.record(ctx, task.ID, ChannelWebhook, t.URL, "ok", code, "")
}

// postWeCom 发企业微信群机器人消息。
//
// 群机器人有频率限制（20 条/分钟），且**只在有问题时**才发——
// 空结果也推一条，等于训练用户屏蔽这个机器人。
func (d *Dispatcher) postWeCom(ctx context.Context, proj *store.Project, task *store.Task,
	findings []store.Finding, t store.DispatchTarget) {
	if t.URL == "" {
		d.record(ctx, task.ID, ChannelWeCom, "", "skipped", 0, "未配置 URL")
		return
	}
	if len(findings) == 0 && task.Status == store.TaskCompleted {
		d.record(ctx, task.ID, ChannelWeCom, t.URL, "skipped", 0, "无达到阈值的问题，不打扰")
		return
	}
	counts := map[string]int{}
	for _, f := range findings {
		counts[f.Severity]++
	}
	var b strings.Builder
	if task.Status == store.TaskFailed {
		b.WriteString("### ⚠️ OmniReview 审查失败\n")
		fmt.Fprintf(&b, "> 项目：%s\n> PR：#%d\n> 原因：%s\n",
			proj.Name, task.PRNumber, clipStr(task.Error, 200))
	} else {
		b.WriteString("### 🔍 OmniReview 审查完成\n")
		fmt.Fprintf(&b, "> 项目：%s\n> PR：<font color=\"comment\">#%d %s</font>\n",
			proj.Name, task.PRNumber, clipStr(task.Title, 60))
		fmt.Fprintf(&b, "> 结论：<font color=\"warning\">%d 个问题需处理</font>（critical %d / high %d）\n",
			counts["critical"]+counts["high"], counts["critical"], counts["high"])
		if n := len(findings); n > 0 {
			top := findings[0]
			fmt.Fprintf(&b, "> 最严重：<font color=\"comment\">%s:%d</font> %s\n",
				top.Path, top.StartLine, clipStr(top.Content, 80))
		}
	}
	body, _ := json.Marshal(map[string]any{
		"msgtype":  "markdown",
		"markdown": map[string]string{"content": b.String()},
	})
	code, err := d.send(ctx, t.URL, body, t.Secret)
	if err != nil {
		d.record(ctx, task.ID, ChannelWeCom, t.URL, "failed", code, err.Error())
		return
	}
	d.record(ctx, task.ID, ChannelWeCom, t.URL, "ok", code, "")
}

func (d *Dispatcher) send(ctx context.Context, url string, body []byte, secretKey string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if secretKey != "" {
		mac := hmac.New(sha256.New, []byte(secretKey))
		mac.Write(body)
		req.Header.Set("X-Omnireview-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	resp, err := d.http().Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("HTTP %d: %s", resp.StatusCode, clipStr(string(raw), 300))
	}
	return resp.StatusCode, nil
}

// alreadyDone 用 dispatch 表做幂等：同一个任务同一渠道只成功发一次。
func (d *Dispatcher) alreadyDone(ctx context.Context, taskID, channel string) bool {
	ds, err := d.Store.ListDispatches(ctx, taskID)
	if err != nil {
		return false
	}
	for _, x := range ds {
		if x.Channel == channel && x.Status == "ok" {
			return true
		}
	}
	return false
}

func (d *Dispatcher) record(ctx context.Context, taskID, channel, target, status string, code int, lastErr string) {
	dis := &store.Dispatch{
		ID:        fmt.Sprintf("%s-%s-%d", taskID, channel, time.Now().UnixNano()),
		TaskID:    taskID,
		Channel:   channel,
		Target:    clipStr(target, 200),
		Status:    status,
		HTTPCode:  code,
		Attempts:  1,
		LastError: lastErr,
	}
	if err := d.Store.UpsertDispatch(ctx, dis); err != nil {
		d.Log.Warn("记录分发结果失败", "err", err)
	}
	if status == "failed" {
		d.Log.Warn("分发失败", "task", taskID, "channel", channel, "err", lastErr)
	}
}

func parseTargets(raw string) []store.DispatchTarget {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var ts []store.DispatchTarget
	if err := json.Unmarshal([]byte(raw), &ts); err != nil {
		return nil
	}
	return ts
}

func filterSeverity(fs []store.Finding, min string) []store.Finding {
	if min == "" {
		min = string(ocr.SevHigh)
	}
	out := make([]store.Finding, 0, len(fs))
	for _, f := range fs {
		if ocr.AtLeast(ocr.Severity(f.Severity), ocr.Severity(min)) {
			out = append(out, f)
		}
	}
	return out
}

func clipStr(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
