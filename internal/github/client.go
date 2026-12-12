// Package github 是只覆盖审查闭环所需接口的最小 GitHub 客户端。
//
// 不引入 go-github：我们只需要 5 个端点，而它会把 token 处理、
// 重试语义、分页策略都藏起来——这些恰恰是本项目需要精确控制的部分。
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Client struct {
	BaseURL string // 默认 https://api.github.com，GHE 时改这里
	Token   string
	HTTP    *http.Client
}

func New(baseURL, token string) *Client {
	if baseURL == "" {
		baseURL = "https://api.github.com"
	}
	return &Client{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Token:   token,
		HTTP:    &http.Client{Timeout: 30 * time.Second},
	}
}

// APIError 保留状态码与响应体，因为 GitHub 的 422 会说清是哪一行不合法。
type APIError struct {
	StatusCode int
	Method     string
	Path       string
	Body       string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("github %s %s → %d: %s", e.Method, e.Path, e.StatusCode, clip(e.Body, 800))
}

// IsValidation 判断是否是「请求内容不合法」，这类错误重试没有意义。
func (e *APIError) IsValidation() bool {
	return e.StatusCode == 400 || e.StatusCode == 422
}

func (c *Client) do(ctx context.Context, method, path string, body any, out any) error {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, rdr)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &APIError{StatusCode: resp.StatusCode, Method: method, Path: path,
			Body: strings.TrimSpace(string(raw))}
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("解析响应 %s %s: %w", method, path, err)
		}
	}
	return nil
}

type PullRequest struct {
	Number  int    `json:"number"`
	Title   string `json:"title"`
	State   string `json:"state"`
	Draft   bool   `json:"draft"`
	HTMLURL string `json:"html_url"`
	User    struct {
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
}

func (c *Client) GetPull(ctx context.Context, owner, repo string, number int) (*PullRequest, error) {
	var pr PullRequest
	p := fmt.Sprintf("/repos/%s/%s/pulls/%d", owner, repo, number)
	if err := c.do(ctx, http.MethodGet, p, nil, &pr); err != nil {
		return nil, err
	}
	return &pr, nil
}

type PRFile struct {
	Filename  string `json:"filename"`
	Status    string `json:"status"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Patch     string `json:"patch"`
}

// ListPullFiles 拉取 PR 改动文件（含 patch）。
//
// 分页上限 3000 文件，个人仓库足够；超过时我们只能拿到前几页，
// 那种情况下行级评论会稳健地降级到摘要里，不会报错。
func (c *Client) ListPullFiles(ctx context.Context, owner, repo string, number int) ([]PRFile, error) {
	var all []PRFile
	for page := 1; page <= 10; page++ {
		var batch []PRFile
		p := fmt.Sprintf("/repos/%s/%s/pulls/%d/files?per_page=100&page=%d", owner, repo, number, page)
		if err := c.do(ctx, http.MethodGet, p, nil, &batch); err != nil {
			return nil, err
		}
		all = append(all, batch...)
		if len(batch) < 100 {
			break
		}
	}
	return all, nil
}

// ReviewComment 是行级评论的入参。
type ReviewComment struct {
	Path string `json:"path"`
	// Line 是**新文件里的行号**（右侧）
	Line int `json:"line"`
	// Side 固定 RIGHT：我们只评论改动后的代码
	Side string `json:"side"`
	// StartLine/StartLineSide 用于多行评论（suggestion 块替换整段）。
	// 二者必须同时给出，且起始行也必须落在同一个 diff hunk 内。
	StartLine     int    `json:"start_line,omitempty"`
	StartLineSide string `json:"start_line_side,omitempty"`
	Body          string `json:"body"`
}

// CreateReview 一次性提交带多条评论的 review。
//
// 为什么用 review 而不是逐条 createComment：一个 PR push 一次会带 10+ 条发现，
// 逐条发等于给开发者 10 次通知。一次 review 只打扰一次。
func (c *Client) CreateReview(ctx context.Context, owner, repo string, number int, commitID, body string, comments []ReviewComment) (int64, error) {
	type req struct {
		CommitID string          `json:"commit_id,omitempty"`
		Body     string          `json:"body"`
		Event    string          `json:"event"`
		Comments []ReviewComment `json:"comments,omitempty"`
	}
	var out struct {
		ID int64 `json:"id"`
	}
	p := fmt.Sprintf("/repos/%s/%s/pulls/%d/reviews", owner, repo, number)
	if err := c.do(ctx, http.MethodPost, p, req{
		CommitID: commitID, Body: body, Event: "COMMENT", Comments: comments,
	}, &out); err != nil {
		return 0, err
	}
	return out.ID, nil
}

func (c *Client) CreateIssueComment(ctx context.Context, owner, repo string, number int, body string) (int64, error) {
	var out struct {
		ID int64 `json:"id"`
	}
	p := fmt.Sprintf("/repos/%s/%s/issues/%d/comments", owner, repo, number)
	if err := c.do(ctx, http.MethodPost, p, map[string]string{"body": body}, &out); err != nil {
		return 0, err
	}
	return out.ID, nil
}

func (c *Client) UpdateIssueComment(ctx context.Context, owner, repo string, commentID int64, body string) error {
	p := fmt.Sprintf("/repos/%s/%s/issues/comments/%d", owner, repo, commentID)
	return c.do(ctx, http.MethodPatch, p, map[string]string{"body": body}, nil)
}

// ParseOwnerRepo 拆分 "owner/repo"。
func ParseOwnerRepo(fullName string) (string, string, error) {
	parts := strings.SplitN(strings.TrimSpace(fullName), "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("仓库全名格式应为 owner/repo，实际 %q", fullName)
	}
	return parts[0], parts[1], nil
}

// ParsePRURL 从 PR 链接里取 owner/repo/number，供 webhook 与手工输入复用。
func ParsePRURL(raw string) (owner, repo string, number int, err error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", 0, err
	}
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(segs) < 4 || segs[2] != "pull" {
		return "", "", 0, fmt.Errorf("无法从 %q 解析 PR", raw)
	}
	fmt.Sscanf(segs[3], "%d", &number)
	if number == 0 {
		return "", "", 0, fmt.Errorf("无法从 %q 解析 PR 号", raw)
	}
	return segs[0], segs[1], number, nil
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// PullSummary 是 MR 选择列表用的精简结构。
type PullSummary struct {
	Number  int    `json:"number"`
	Title   string `json:"title"`
	State   string `json:"state"`
	Draft   bool   `json:"draft"`
	HTMLURL string `json:"html_url"`
	User    string `json:"user"`
	BaseRef string `json:"base_ref"`
	HeadRef string `json:"head_ref"`
}

// ListOpenPulls 列出开放中的 MR，供面板选择。
func (c *Client) ListOpenPulls(ctx context.Context, owner, repo string) ([]PullSummary, error) {
	var raw []struct {
		Number  int    `json:"number"`
		Title   string `json:"title"`
		State   string `json:"state"`
		Draft   bool   `json:"draft"`
		HTMLURL string `json:"html_url"`
		User    struct {
			Login string `json:"login"`
		} `json:"user"`
		Base struct {
			Ref string `json:"ref"`
		} `json:"base"`
		Head struct {
			Ref string `json:"ref"`
		} `json:"head"`
	}
	p := fmt.Sprintf("/repos/%s/%s/pulls?state=open&per_page=50&sort=updated", owner, repo)
	if err := c.do(ctx, http.MethodGet, p, nil, &raw); err != nil {
		return nil, err
	}
	out := make([]PullSummary, 0, len(raw))
	for _, r := range raw {
		out = append(out, PullSummary{
			Number: r.Number, Title: r.Title, State: r.State, Draft: r.Draft,
			HTMLURL: r.HTMLURL, User: r.User.Login,
			BaseRef: r.Base.Ref, HeadRef: r.Head.Ref,
		})
	}
	return out, nil
}
