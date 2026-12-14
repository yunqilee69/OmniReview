// Package api 暴露两类接口：
//   - /webhook/* 入站事件（GitHub 等）
//   - /api/*     面板与管理用的 REST
//
// 所有写操作都是「建任务 / 改状态」，真正的重活由 worker 进程做，
// 所以这里任何一个 handler 都不会阻塞超过一次数据库写入。
package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/yunqilee69/omnireview/internal/config"
	"github.com/yunqilee69/omnireview/internal/dispatch"
	"github.com/yunqilee69/omnireview/internal/ocr"
	"github.com/yunqilee69/omnireview/internal/review"
	"github.com/yunqilee69/omnireview/internal/secret"
	"github.com/yunqilee69/omnireview/internal/store"
)

type Server struct {
	Cfg   config.Config
	Store *store.Store
	Svc   *review.Service
	Box   *secret.Box
	Log   *slog.Logger
	UI    http.Handler // 内嵌面板；可为 nil
	Dsp   *dispatch.Dispatcher
}

func (s *Server) Router() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(s.accessLog)
	r.Use(middleware.Recoverer)

	r.Get("/api/health", s.handleHealth)
	r.Get("/api/status", s.handleStatus)

	// 入站 webhook（单独验签，不走 admin token）
	r.Post("/webhook/github", s.handleGitHubWebhook)

	// 管理 API
	r.Route("/api", func(r chi.Router) {
		r.Use(s.authAdmin)

		r.Get("/projects", s.handleListProjects)
		r.Get("/projects/{id}/branches", s.handleProjectBranches)
		r.Get("/projects/{id}/pulls", s.handleProjectPulls)
		r.Post("/projects/{id}/rules/check", s.handleCheckRules)
		r.Get("/projects/{id}/rules", s.handleListProjectRules)
		r.Post("/projects/{id}/rules", s.handleUpsertProjectRule)
		r.Delete("/projects/{id}/rules/{ruleID}", s.handleDeleteProjectRule)
		r.Post("/projects/{id}/rules/export", s.handleExportProjectRules)
		r.Post("/projects/{id}/rules/import", s.handleImportProjectRules)
		r.Post("/projects", s.handleUpsertProject)
		r.Get("/projects/{id}", s.handleGetProject)
		r.Delete("/projects/{id}", s.handleDeleteProject)

		r.Get("/llm-profiles", s.handleListLLM)
		r.Post("/llm-profiles", s.handleUpsertLLM)
		r.Delete("/llm-profiles/{id}", s.handleDeleteLLM)

		r.Get("/rules/builtin", s.handleListBuiltinRules)
		r.Get("/projects/{id}/rules/preview", s.handlePreviewRules)

		r.Get("/settings", s.handleGetSettings)
		r.Post("/settings", s.handleUpdateSettings)

		// 任务：创建 / 列表 / 状态 / 结果 / 中断 / 续跑 / 重发
		r.Post("/tasks", s.handleCreateTask)
		r.Get("/tasks", s.handleListTasks)
		r.Get("/tasks/{id}", s.handleGetTask)
		r.Get("/tasks/{id}/result", s.handleTaskResult)
		r.Post("/tasks/{id}/cancel", s.handleCancelTask)
		r.Post("/tasks/{id}/resume", s.handleResumeTask)
		r.Post("/tasks/{id}/retry", s.handleRetryTask)
		r.Post("/tasks/{id}/redispatch", s.handleRedispatch)
	})

	if s.UI != nil {
		r.NotFound(s.UI.ServeHTTP)
	}
	return r
}

func (s *Server) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r)
		// 静态资源不刷日志
		if strings.HasPrefix(r.URL.Path, "/api") || strings.HasPrefix(r.URL.Path, "/webhook") {
			s.Log.Info("http", "method", r.Method, "path", r.URL.Path,
				"status", ww.Status(), "ms", time.Since(start).Milliseconds())
		}
	})
}

// authAdmin：配置了 AdminToken 就强制校验；未配置则不校验
// （默认只监听 127.0.0.1，本机使用无需登录）。
func (s *Server) authAdmin(next http.Handler) http.Handler {
	token := strings.TrimSpace(s.Cfg.AdminToken)
	if token == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if got == "" {
			got = r.URL.Query().Get("token")
		}
		if !hmac.Equal([]byte(got), []byte(token)) {
			writeErr(w, http.StatusUnauthorized, "未授权：请在 Authorization: Bearer <token> 中带上管理令牌")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "time": store.Now()})
}

// ---------- webhook ----------

func (s *Server) handleGitHubWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "读取请求体失败")
		return
	}
	// secret 优先取面板里配的（可轮换），回落到启动层 env
	secret := s.effectiveWebhookSecret(r)
	if secret != "" {
		sig := r.Header.Get("X-Hub-Signature-256")
		if !verifyHMAC(body, sig, secret) {
			writeErr(w, http.StatusUnauthorized, "签名校验失败")
			return
		}
	}
	event := r.Header.Get("X-GitHub-Event")
	if event != "pull_request" {
		// 其它事件一律 200 丢弃：GitHub 会对非 2xx 反复重投
		writeJSON(w, http.StatusOK, map[string]any{"ignored": true, "reason": "event " + event})
		return
	}
	task, created, handled, err := s.Svc.HandlePRWebhook(r.Context(), body)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if !handled {
		writeJSON(w, http.StatusOK, map[string]any{"ignored": true})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"task_id": task.ID, "created": created, "status": task.Status,
	})
}

func verifyHMAC(body []byte, header, secrt string) bool {
	if header == "" {
		return false
	}
	parts := strings.SplitN(header, "=", 2)
	if len(parts) != 2 || parts[0] != "sha256" {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secrt))
	mac.Write(body)
	want := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(parts[1]), []byte(want))
}

// ---------- projects ----------

type projectReq struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Provider        string `json:"provider"`
	RepoFullName    string `json:"repo_full_name"`
	RepoURL         string `json:"repo_url"`
	DefaultBranch   string `json:"default_branch"`
	Enabled         *bool  `json:"enabled"`
	AccessToken     string `json:"access_token"`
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
	ReportSeverity  string `json:"report_severity"`
	NotifySeverity  string `json:"notify_severity"`
	DispatchJSON    string `json:"dispatch_json"`
	AutoFix         bool   `json:"auto_fix"`
	MaxFixRounds    int    `json:"max_fix_rounds"`
	MaxAttempts     *int   `json:"max_attempts"`
}

func (s *Server) handleUpsertProject(w http.ResponseWriter, r *http.Request) {
	var req projectReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON: "+err.Error())
		return
	}
	if req.Name == "" || req.RepoURL == "" {
		writeErr(w, http.StatusBadRequest, "name 与 repo_url 必填")
		return
	}
	// 项目规则必须在这里就校验：ocr 对结构错误是静默忽略的，
	// 不在这里拦住，用户会以为规则生效了，实际什么都没加。
	normalizedRules, rerr := ocr.NormalizeRuleJSON(req.RulesJSON)
	if rerr != nil {
		writeErr(w, http.StatusBadRequest, "项目规则无效："+rerr.Error())
		return
	}
	p := &store.Project{
		ID: req.ID, Name: req.Name, Provider: orDefault(req.Provider, "github"),
		RepoFullName: req.RepoFullName, RepoURL: req.RepoURL,
		DefaultBranch: orDefault(req.DefaultBranch, "main"),
		LLMProfileID:  req.LLMProfileID,
		// 「新建项目默认值」由配置页维护，逐级回落：请求 > 面板设置 > 硬编码默认
		Effort:          orDefault(req.Effort, s.settingOr(r, store.SetDefaultEffort, "medium")),
		Concurrency:     defaultInt(req.Concurrency, s.settingInt(r, store.SetDefaultConcurr, 2)),
		TimeoutMin:      defaultInt(req.TimeoutMin, s.settingInt(r, store.SetDefaultTimeout, 15)),
		MaxTokensBudget: req.MaxTokensBudget,
		RulesJSON:       normalizedRules,
		RuleSetIDs:      orDefault(strings.TrimSpace(req.RuleSetIDs), "[]"),
		Thinking:        strings.TrimSpace(req.Thinking),
		RulePath:        req.RulePath, Exclude: req.Exclude,
		ReportSeverity: orDefault(req.ReportSeverity, "high"),
		NotifySeverity: orDefault(req.NotifySeverity, "high"),
		DispatchJSON:   orDefault(req.DispatchJSON, "[]"),
		AutoFix:        req.AutoFix, MaxFixRounds: defaultInt(req.MaxFixRounds, 2),
		MaxAttempts: 3,
	}
	if p.RepoFullName == "" {
		if owner, repo, err := splitRepoURL(req.RepoURL); err == nil {
			p.RepoFullName = owner + "/" + repo
		}
	}
	if req.MaxAttempts != nil {
		// 0 表示不自动重试，是合法配置，所以不能用 defaultInt
		if *req.MaxAttempts < 0 || *req.MaxAttempts > 10 {
			writeErr(w, http.StatusBadRequest, "max_attempts 应在 0..10 之间")
			return
		}
		p.MaxAttempts = *req.MaxAttempts
	}
	if req.Enabled != nil {
		p.Enabled = *req.Enabled
	} else {
		p.Enabled = true
	}
	if p.ID == "" {
		p.ID = review.NewID("prj_")
	}
	if req.AccessToken != "" {
		enc, err := s.Box.Seal(req.AccessToken)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "加密访问令牌失败: "+err.Error())
			return
		}
		p.AccessTokenEnc = enc
	}
	if err := s.Store.UpsertProject(r.Context(), p); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	got, _ := s.Store.GetProject(r.Context(), p.ID)
	writeJSON(w, http.StatusOK, got)
}

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	ps, err := s.Store.ListProjects(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if ps == nil {
		ps = []store.Project{}
	}
	writeJSON(w, http.StatusOK, ps)
}

func (s *Server) handleGetProject(w http.ResponseWriter, r *http.Request) {
	p, err := s.Store.GetProject(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		notFoundOr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.DeleteProject(r.Context(), chi.URLParam(r, "id")); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

// ---------- llm profiles ----------

type llmReq struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	BaseURL  string `json:"base_url"`
	Model    string `json:"model"`
	Protocol string `json:"protocol"`
	Token    string `json:"token"`
	// 思考强度档位（JSON 字符串）：[{"label":"高","extra_body":{"reasoning_effort":"high"}}]
	ThinkingOptions string `json:"thinking_options"`
	DefaultThinking string `json:"default_thinking"`
}

func (s *Server) handleUpsertLLM(w http.ResponseWriter, r *http.Request) {
	var req llmReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Name == "" || req.BaseURL == "" || req.Model == "" {
		writeErr(w, http.StatusBadRequest, "name / base_url / model 必填")
		return
	}
	opts, oerr := ocr.ParseThinkingOptions(req.ThinkingOptions)
	if oerr != nil {
		writeErr(w, http.StatusBadRequest, oerr.Error())
		return
	}
	// 默认档位必须存在于档位列表里，否则运行时永远报错
	if req.DefaultThinking != "" && len(opts) > 0 {
		found := false
		for _, o := range opts {
			if o.Label == req.DefaultThinking {
				found = true
			}
		}
		if !found {
			writeErr(w, http.StatusBadRequest,
				"默认思考强度 "+req.DefaultThinking+" 不在档位列表里")
			return
		}
	}
	normOpts := "[]"
	if len(opts) > 0 {
		if b, jerr := json.Marshal(opts); jerr == nil {
			normOpts = string(b)
		}
	}
	p := &store.LLMProfile{ID: req.ID, Name: req.Name, BaseURL: req.BaseURL,
		Model: req.Model, Protocol: orDefault(req.Protocol, "openai"),
		ThinkingOptions: normOpts, DefaultThinking: req.DefaultThinking}
	if p.ID == "" {
		p.ID = review.NewID("llm_")
	}
	if req.Token != "" {
		enc, err := s.Box.Seal(req.Token)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		p.TokenEnc = enc
	}
	if err := s.Store.UpsertLLMProfile(r.Context(), p); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	got, _ := s.Store.GetLLMProfile(r.Context(), p.ID)
	writeJSON(w, http.StatusOK, got)
}

func (s *Server) handleListLLM(w http.ResponseWriter, r *http.Request) {
	ps, err := s.Store.ListLLMProfiles(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if ps == nil {
		ps = []store.LLMProfile{}
	}
	writeJSON(w, http.StatusOK, ps)
}

func (s *Server) handleDeleteLLM(w http.ResponseWriter, r *http.Request) {
	err := s.Store.DeleteLLMProfile(r.Context(), chi.URLParam(r, "id"))
	switch {
	case errors.Is(err, store.ErrInUse):
		// 409 而不是 500：这是「先换掉引用」的可操作状态，不是服务端故障
		writeErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "模型配置不存在")
	case err != nil:
		writeErr(w, http.StatusInternalServerError, err.Error())
	default:
		writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
	}
}

// ---------- tasks ----------

type createTaskReq struct {
	ProjectID string `json:"project_id"`
	// kind: pr_review | code_review
	Kind     string `json:"kind"`
	PRNumber int    `json:"pr_number"`
	Title    string `json:"title"`
	BaseRef  string `json:"base_ref"`
	HeadRef  string `json:"head_ref"`
	BaseSHA  string `json:"base_sha"`
	HeadSHA  string `json:"head_sha"`
	// code_review 用：审哪个 ref
	Ref string `json:"ref"`
	// Background 本次审查的补充信息（需求背景 / 关注点）
	Background string `json:"background"`
	// dedupe: 默认 true（幂等）；手动重跑传 false
	Dedupe bool `json:"dedupe"`
}

func (s *Server) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	var req createTaskReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.ProjectID == "" {
		writeErr(w, http.StatusBadRequest, "project_id 必填")
		return
	}
	if _, err := s.Store.GetProject(r.Context(), req.ProjectID); err != nil {
		notFoundOr(w, err)
		return
	}

	switch req.Kind {
	case "", "pr_review":
		if req.PRNumber <= 0 {
			writeErr(w, http.StatusBadRequest, "pr_review 需要 pr_number")
			return
		}
		// 允许只给 PR 号：面板里「手动选择 MR」就是这么用的。
		// head_sha 是幂等键的组成部分，所以必须补齐后才建任务。
		if req.HeadSHA == "" {
			pr, err := s.lookupPull(r.Context(), req.ProjectID, req.PRNumber)
			if err != nil {
				writeErr(w, http.StatusBadRequest,
					"无法获取该 MR 的信息（需要仓库访问令牌）："+err.Error())
				return
			}
			req.Title = pr.Title
			req.BaseRef = pr.Base.Ref
			req.HeadRef = pr.Head.Ref
			req.BaseSHA = pr.Base.SHA
			req.HeadSHA = pr.Head.SHA
		}
		task, created, err := s.Svc.CreatePRTask(r.Context(), req.ProjectID,
			req.PRNumber, req.Title, req.BaseRef, req.HeadRef,
			req.BaseSHA, req.HeadSHA, req.Background, "api")
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"task": task, "created": created})
	case "code_review":
		if strings.TrimSpace(req.Ref) == "" || strings.TrimSpace(req.BaseRef) == "" {
			writeErr(w, http.StatusBadRequest,
				"code_review 仅支持分支范围审查，必须同时提供 ref（目标分支）和 base_ref（基线分支）")
			return
		}
		key := ""
		if req.Dedupe {
			key = "code:" + req.Ref + ":" + req.HeadSHA
		}
		task, created, err := s.Svc.CreateCodeTask(r.Context(), req.ProjectID,
			req.Ref, req.BaseRef, req.HeadSHA, req.Background, key, "api")
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"task": task, "created": created})
	default:
		writeErr(w, http.StatusBadRequest, "kind 只能是 pr_review 或 code_review")
	}
}

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	ts, total, err := s.Store.ListTasks(r.Context(), store.TaskFilter{
		ProjectID: q.Get("project_id"),
		Status:    q.Get("status"),
		Kind:      q.Get("kind"),
		Since:     q.Get("since"),
		Until:     q.Get("until"),
		Limit:     limit, Offset: offset,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if ts == nil {
		ts = []store.Task{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": ts, "total": total})
}

func (s *Server) handleGetTask(w http.ResponseWriter, r *http.Request) {
	t, err := s.Store.GetTask(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		notFoundOr(w, err)
		return
	}
	ds, _ := s.Store.ListDispatches(r.Context(), t.ID)
	if ds == nil {
		ds = []store.Dispatch{}
	}
	resp := map[string]any{"task": t, "dispatches": ds}
	// 运行中附带 bundle 级进度：用户要知道「一共几个、跑完几个」，
	// 光有「执行中」等于没有信息。
	if p := s.taskProgress(r.Context(), t); p != nil {
		resp["progress"] = p
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleTaskResult 返回「实际审查结果与信息」——面板和下游智能体都读这一个端点。
func (s *Server) handleTaskResult(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	t, err := s.Store.GetTask(r.Context(), id)
	if err != nil {
		notFoundOr(w, err)
		return
	}
	findings, err := s.Store.ListFindings(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if findings == nil {
		findings = []store.Finding{}
	}
	ds, _ := s.Store.ListDispatches(r.Context(), id)
	if ds == nil {
		ds = []store.Dispatch{}
	}

	resp := map[string]any{
		"task":       t,
		"findings":   findings,
		"dispatches": ds,
	}
	// 附加 ocr 的原始结构化信息：summary / coverage / retry_report
	if raw, rerr := s.Store.GetTaskResultJSON(r.Context(), id); rerr == nil && raw != "" {
		if res, perr := ocr.ParseResult([]byte(raw)); perr == nil {
			resp["ocr"] = map[string]any{
				"status":       res.Status,
				"summary":      res.Summary,
				"tool_calls":   res.ToolCalls,
				"session_id":   res.SessionID,
				"manifest":     res.Manifest,
				"retry_report": res.RetryReport,
			}
			if res.Manifest != nil {
				resp["coverage"] = res.Manifest.Coverage.Stats()
				resp["incomplete_files"] = res.Manifest.Coverage.Incomplete()
			}
		}
	}
	// 运行中附带 bundle 级进度。详情页本来就在轮询这个端点，
	// 放这里比再开一个轮询省一半请求。
	if p := s.taskProgress(r.Context(), t); p != nil {
		resp["progress"] = p
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleCancelTask 中断任务。
//
// 两种情形分开处理：
//   - 还在排队：直接标记 canceled
//   - 正在执行：置 cancel 标记，worker 侧 2 秒内会终止 ocr 子进程
//
// ocr 被 SIGTERM 后仍会把已得结果落盘，且给出 --resume 的 session id，
// 所以中断是「暂停」而不是「丢弃」——之后可以 resume 接着跑。
func (s *Server) handleCancelTask(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	t, err := s.Store.GetTask(r.Context(), id)
	if err != nil {
		notFoundOr(w, err)
		return
	}
	switch t.Status {
	case store.TaskQueued:
		ok, cerr := s.Store.CancelQueued(r.Context(), id)
		if cerr != nil {
			writeErr(w, http.StatusInternalServerError, cerr.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"canceled": ok, "immediate": true})
	case store.TaskRunning:
		if err := s.Store.RequestCancel(r.Context(), id); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{
			"canceled": true, "immediate": false,
			"note": "已置中断标记，worker 将在数秒内终止子进程；已得结果会保留，可 resume 续跑",
		})
	default:
		writeErr(w, http.StatusConflict,
			"任务已是终态（"+string(t.Status)+"），无需中断；如需重跑请新建任务")
	}
}

func (s *Server) handleResumeTask(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	t, err := s.Store.GetTask(r.Context(), id)
	if err != nil {
		notFoundOr(w, err)
		return
	}
	if t.SessionID == "" {
		// 没有 session 就只能整跑一遍，这时不该假装能续跑
		writeErr(w, http.StatusConflict,
			"该任务没有可续跑的 ocr session，请新建任务重新审查")
		return
	}
	if err := s.Store.MarkResume(r.Context(), id); err != nil {
		notFoundOr(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"resumed": true, "session_id": t.SessionID,
	})
}

// handleRetryTask 手动重试：清零重试计数立刻重跑。
//
// 和 resume 的区别：resume 是「接着上次的 session 跑」，
// retry 是「把重试预算也重置」——适合你已经修好了配置（比如换了 token）之后。
func (s *Server) handleRetryTask(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	t, err := s.Store.GetTask(r.Context(), id)
	if err != nil {
		notFoundOr(w, err)
		return
	}
	if t.Status == store.TaskRunning || t.Status == store.TaskQueued {
		writeErr(w, http.StatusConflict, "任务正在排队或执行中，无需重试")
		return
	}
	if err := s.Store.ResetForManualRetry(r.Context(), id); err != nil {
		notFoundOr(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"retried": true, "attempt_reset": true,
		"resume": t.SessionID != "",
		"note":   "已重新排队，将复用已有 session 续跑",
	})
}

func (s *Server) handleRedispatch(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	t, err := s.Store.GetTask(r.Context(), id)
	if err != nil {
		notFoundOr(w, err)
		return
	}
	// 只重发分发，不重跑审查（重跑要烧 token）
	if s.Dsp == nil {
		writeErr(w, http.StatusServiceUnavailable, "分发器未初始化")
		return
	}
	if err := s.Dsp.Dispatch(r.Context(), t.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"redispatched": true})
}

// ---------- helpers ----------

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": msg, "status": code})
}

func notFoundOr(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "资源不存在")
		return
	}
	writeErr(w, http.StatusInternalServerError, err.Error())
}

// settingOr / settingInt 读面板里配置的默认值。
func (s *Server) settingOr(r *http.Request, key, def string) string {
	if v, err := s.Store.GetSetting(r.Context(), key); err == nil && strings.TrimSpace(v) != "" {
		return v
	}
	return def
}

func (s *Server) settingInt(r *http.Request, key string, def int) int {
	v, err := s.Store.GetSetting(r.Context(), key)
	if err != nil || strings.TrimSpace(v) == "" {
		return def
	}
	n, cerr := strconv.Atoi(strings.TrimSpace(v))
	if cerr != nil || n <= 0 {
		return def
	}
	return n
}

func orDefault(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}

func defaultInt(v, def int) int {
	if v == 0 {
		return def
	}
	return v
}

// splitRepoURL 从 clone url 里提取 owner/repo。
func splitRepoURL(raw string) (string, string, error) {
	s := strings.TrimSuffix(strings.TrimSpace(raw), ".git")
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
		if j := strings.Index(s, "@"); j >= 0 && j < strings.Index(s, "/") {
			s = s[j+1:]
		}
		if j := strings.Index(s, "/"); j >= 0 {
			s = s[j+1:]
		}
	} else if i := strings.Index(s, "@"); i >= 0 {
		// git@host:owner/repo
		if j := strings.Index(s, ":"); j >= 0 {
			s = s[j+1:]
		}
	}
	parts := strings.Split(strings.Trim(s, "/"), "/")
	if len(parts) < 2 {
		return "", "", errors.New("无法从 URL 解析 owner/repo")
	}
	return parts[len(parts)-2], parts[len(parts)-1], nil
}
