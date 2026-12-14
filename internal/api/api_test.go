package api

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yunqilee69/omnireview/internal/config"
	"github.com/yunqilee69/omnireview/internal/review"
	"github.com/yunqilee69/omnireview/internal/secret"
	"github.com/yunqilee69/omnireview/internal/store"
)

func newServer(t *testing.T) (*Server, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	box, _ := secret.New(make([]byte, 32))
	lg := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	s := &Server{
		Cfg:   config.Default(),
		Store: st,
		Box:   box,
		Log:   lg,
		Svc:   &review.Service{Store: st, Log: lg},
	}
	return s, st
}

func do(t *testing.T, h http.Handler, method, path string, body any, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if b, ok := body.([]byte); ok {
			buf.Write(b)
		} else {
			json.NewEncoder(&buf).Encode(body)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func seedProject(t *testing.T, st *store.Store) {
	t.Helper()
	if err := st.UpsertProject(t.Context(), &store.Project{
		ID: "prj_1", Name: "p", RepoFullName: "o/r", RepoURL: "u",
		DefaultBranch: "main", Enabled: true, Effort: "medium", Concurrency: 2,
		TimeoutMin: 15, ReportSeverity: "high", NotifySeverity: "high",
		DispatchJSON: "[]", MaxFixRounds: 2,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestHealth(t *testing.T) {
	s, _ := newServer(t)
	rr := do(t, s.Router(), "GET", "/api/health", nil, nil)
	if rr.Code != 200 {
		t.Fatalf("code = %d", rr.Code)
	}
}

// 幂等：GitHub 会重投 webhook，同一个 head_sha 只能建出一个任务。
func TestWebhookCreatesTaskAndIsIdempotent(t *testing.T) {
	s, st := newServer(t)
	s.Cfg.WebhookSecret = "s3cret"
	seedProject(t, st)

	payload := map[string]any{
		"action": "opened",
		"number": 7,
		"pull_request": map[string]any{
			"number": 7, "title": "feat: x", "state": "open",
			"user": map[string]any{"login": "me", "type": "User"},
			"base": map[string]any{"ref": "main", "sha": "base111"},
			"head": map[string]any{"ref": "feat/x", "sha": "head222"},
		},
		"repository": map[string]any{"full_name": "o/r"},
	}
	raw, _ := json.Marshal(payload)

	mac := hmac.New(sha256.New, []byte("s3cret"))
	mac.Write(raw)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	hdr := map[string]string{"X-GitHub-Event": "pull_request", "X-Hub-Signature-256": sig}

	rr := do(t, s.Router(), "POST", "/webhook/github", raw, hdr)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("code = %d body=%s", rr.Code, rr.Body.String())
	}
	first := struct {
		TaskID  string `json:"task_id"`
		Created bool   `json:"created"`
	}{}
	json.Unmarshal(rr.Body.Bytes(), &first)
	if !first.Created {
		t.Fatal("首次投递应创建任务")
	}

	// 重投
	rr2 := do(t, s.Router(), "POST", "/webhook/github", raw, hdr)
	second := struct {
		TaskID  string `json:"task_id"`
		Created bool   `json:"created"`
	}{}
	json.Unmarshal(rr2.Body.Bytes(), &second)
	if second.Created {
		t.Fatal("重投不应创建新任务")
	}
	if second.TaskID != first.TaskID {
		t.Fatalf("应复用任务 %s，实际 %s", first.TaskID, second.TaskID)
	}
}

func TestWebhookRejectsBadSignature(t *testing.T) {
	s, st := newServer(t)
	s.Cfg.WebhookSecret = "s3cret"
	seedProject(t, st)
	rr := do(t, s.Router(), "POST", "/webhook/github", []byte(`{}`),
		map[string]string{"X-GitHub-Event": "pull_request", "X-Hub-Signature-256": "sha256=deadbeef"})
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("签名错误应 401，实际 %d", rr.Code)
	}
}

func TestWebhookIgnoresIrrelevantActions(t *testing.T) {
	s, st := newServer(t)
	seedProject(t, st)
	raw, _ := json.Marshal(map[string]any{
		"action":       "labeled",
		"number":       7,
		"pull_request": map[string]any{"number": 7, "base": map[string]any{"ref": "main", "sha": "a"}, "head": map[string]any{"ref": "b", "sha": "c"}},
		"repository":   map[string]any{"full_name": "o/r"},
	})
	rr := do(t, s.Router(), "POST", "/webhook/github", raw,
		map[string]string{"X-GitHub-Event": "pull_request"})
	if rr.Code != http.StatusOK {
		t.Fatalf("无关 action 应 200 丢弃（非 2xx 会被 GitHub 重投），实际 %d", rr.Code)
	}
	tasks, _, _ := st.ListTasks(t.Context(), store.TaskFilter{})
	if len(tasks) != 0 {
		t.Fatalf("不应创建任务，实际 %d", len(tasks))
	}
}

func TestCreatePRTaskRequiresHeadSHA(t *testing.T) {
	s, st := newServer(t)
	seedProject(t, st)
	rr := do(t, s.Router(), "POST", "/api/tasks", map[string]any{
		"project_id": "prj_1", "kind": "pr_review", "pr_number": 1,
	}, nil)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("缺 head_sha 应 400（幂等键依赖它），实际 %d", rr.Code)
	}
}

func TestCreateCodeTaskRequiresBranchRange(t *testing.T) {
	s, st := newServer(t)
	seedProject(t, st)

	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{name: "workspace", body: map[string]any{"project_id": "prj_1", "kind": "code_review"}},
		{name: "single commit", body: map[string]any{"project_id": "prj_1", "kind": "code_review", "head_sha": "abc"}},
		{name: "missing base", body: map[string]any{"project_id": "prj_1", "kind": "code_review", "ref": "feature"}},
		{name: "missing head", body: map[string]any{"project_id": "prj_1", "kind": "code_review", "base_ref": "main"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rr := do(t, s.Router(), "POST", "/api/tasks", tc.body, nil)
			if rr.Code != http.StatusBadRequest {
				t.Fatalf("应拒绝非分支范围任务，实际 %d body=%s", rr.Code, rr.Body.String())
			}
		})
	}

	rr := do(t, s.Router(), "POST", "/api/tasks", map[string]any{
		"project_id": "prj_1", "kind": "code_review", "ref": "feature", "base_ref": "main",
	}, nil)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("有效分支范围应接受，实际 %d body=%s", rr.Code, rr.Body.String())
	}
}

// 中断语义：排队中立即取消；执行中置标记，交给 worker 收尾。
func TestCancelQueuedIsImmediate(t *testing.T) {
	s, st := newServer(t)
	seedProject(t, st)
	rr := do(t, s.Router(), "POST", "/api/tasks", map[string]any{
		"project_id": "prj_1", "kind": "code_review", "ref": "feature", "base_ref": "main",
	}, nil)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("code = %d body=%s", rr.Code, rr.Body.String())
	}
	var created struct {
		Task store.Task `json:"task"`
	}
	json.Unmarshal(rr.Body.Bytes(), &created)

	cr := do(t, s.Router(), "POST", "/api/tasks/"+created.Task.ID+"/cancel", nil, nil)
	if cr.Code != http.StatusOK {
		t.Fatalf("排队任务应可立即中断，实际 %d body=%s", cr.Code, cr.Body.String())
	}
	tk, _ := st.GetTask(t.Context(), created.Task.ID)
	if tk.Status != store.TaskCanceled {
		t.Fatalf("status = %s", tk.Status)
	}
}

func TestCancelTerminalTaskConflicts(t *testing.T) {
	s, st := newServer(t)
	seedProject(t, st)
	if _, _, err := st.CreateTask(t.Context(), &store.Task{
		ID: "t1", ProjectID: "prj_1", Kind: store.KindPRReview,
		TriggerSource: "api", Status: store.TaskQueued}); err != nil {
		t.Fatal(err)
	}
	st.FinishTask(t.Context(), "t1", store.TaskFinish{Status: store.TaskCompleted})
	rr := do(t, s.Router(), "POST", "/api/tasks/t1/cancel", nil, nil)
	if rr.Code != http.StatusConflict {
		t.Fatalf("终态任务应 409，实际 %d", rr.Code)
	}
}

func TestResumeWithoutSessionConflicts(t *testing.T) {
	s, st := newServer(t)
	seedProject(t, st)
	st.CreateTask(t.Context(), &store.Task{ID: "t1", ProjectID: "prj_1",
		Kind: store.KindPRReview, TriggerSource: "api", Status: store.TaskQueued})
	st.FinishTask(t.Context(), "t1", store.TaskFinish{Status: store.TaskCanceled})

	rr := do(t, s.Router(), "POST", "/api/tasks/t1/resume", nil, nil)
	if rr.Code != http.StatusConflict {
		t.Fatalf("没有 session 时不应假装能续跑，实际 %d", rr.Code)
	}
}

func TestAdminTokenEnforced(t *testing.T) {
	s, _ := newServer(t)
	s.Cfg.AdminToken = "tk"
	if rr := do(t, s.Router(), "GET", "/api/projects", nil, nil); rr.Code != http.StatusUnauthorized {
		t.Fatalf("缺令牌应 401，实际 %d", rr.Code)
	}
	if rr := do(t, s.Router(), "GET", "/api/projects", nil,
		map[string]string{"Authorization": "Bearer tk"}); rr.Code != http.StatusOK {
		t.Fatalf("带正确令牌应 200，实际 %d", rr.Code)
	}
}

func TestProjectTokenNeverReturned(t *testing.T) {
	s, _ := newServer(t)
	rr := do(t, s.Router(), "POST", "/api/projects", map[string]any{
		"name": "p", "repo_full_name": "o/r", "repo_url": "u", "access_token": "ghp_secret",
	}, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("code = %d body=%s", rr.Code, rr.Body.String())
	}
	if bytes.Contains(rr.Body.Bytes(), []byte("ghp_secret")) {
		t.Fatal("响应里绝不能出现明文令牌")
	}
	if !bytes.Contains(rr.Body.Bytes(), []byte(`"has_token":true`)) {
		t.Fatal("应通过 has_token 告知是否已配置")
	}
}

func TestSplitRepoURL(t *testing.T) {
	cases := []struct{ in, owner, repo string }{
		{"https://github.com/o/r.git", "o", "r"},
		{"git@github.com:o/r.git", "o", "r"},
		{"https://ghe.internal/o/sub/r", "sub", "r"},
		{"/tmp/local/repo", "local", "repo"},
	}
	for _, c := range cases {
		o, r, err := splitRepoURL(c.in)
		if err != nil || o != c.owner || r != c.repo {
			t.Fatalf("%q → (%q,%q,%v), want (%q,%q)", c.in, o, r, err, c.owner, c.repo)
		}
	}
}

// 模型配置被项目引用时不能删：删了那些项目下次审查就「加载模型配置失败」，
// 而用户在点删除的当下看不出这个后果。
func TestDeleteLLMProfileRefusedWhileProjectUsesIt(t *testing.T) {
	s, st := newServer(t)
	ctx := t.Context()
	if err := st.UpsertLLMProfile(ctx, &store.LLMProfile{
		ID: "llm_1", Name: "m1", BaseURL: "http://127.0.0.1:1/v1", Model: "m", Protocol: "openai",
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertProject(ctx, &store.Project{
		ID: "prj_1", Name: "p", RepoFullName: "o/r", RepoURL: "u", DefaultBranch: "main",
		Enabled: true, Effort: "medium", Concurrency: 2, TimeoutMin: 15,
		ReportSeverity: "high", NotifySeverity: "high", DispatchJSON: "[]",
		MaxFixRounds: 2, LLMProfileID: "llm_1",
	}); err != nil {
		t.Fatal(err)
	}

	rr := do(t, s.Router(), "DELETE", "/api/llm-profiles/llm_1", nil, nil)
	if rr.Code != http.StatusConflict {
		t.Fatalf("被引用时应 409，实际 %d: %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "项目") {
		t.Fatalf("错误信息要说清是谁在用: %s", rr.Body.String())
	}
	if _, err := st.GetLLMProfile(ctx, "llm_1"); err != nil {
		t.Fatalf("拒绝删除后配置必须还在: %v", err)
	}

	// 解除引用后即可删除
	seedProject(t, st) // 覆盖成 prj_1，但 llm_profile_id 为空
	if rr := do(t, s.Router(), "DELETE", "/api/llm-profiles/llm_1", nil, nil); rr.Code != http.StatusOK {
		t.Fatalf("解除引用后应删除成功，实际 %d: %s", rr.Code, rr.Body.String())
	}
	if _, err := st.GetLLMProfile(ctx, "llm_1"); err == nil {
		t.Fatal("删除后不应还能查到")
	}
}
