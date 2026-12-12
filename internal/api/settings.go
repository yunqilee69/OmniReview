package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/yunqilee69/omnireview/internal/github"
	"github.com/yunqilee69/omnireview/internal/ocr"
	"github.com/yunqilee69/omnireview/internal/store"
)

// effectiveWebhookSecret 决定用哪个验签密钥：面板配置优先，其次启动层 env。
func (s *Server) effectiveWebhookSecret(r *http.Request) string {
	if v, err := s.Store.GetSetting(r.Context(), store.SetWebhookSecret); err == nil && v != "" {
		return v
	}
	return strings.TrimSpace(s.Cfg.WebhookSecret)
}

// effectiveGitHubBase 同理：面板可改（GHE 场景），默认用启动层配置。
func (s *Server) effectiveGitHubBase(r *http.Request) string {
	if v, err := s.Store.GetSetting(r.Context(), store.SetGitHubAPIBase); err == nil && v != "" {
		return v
	}
	return s.Cfg.GitHub.APIBase
}

func (s *Server) effectivePublicBase(r *http.Request) string {
	if v, err := s.Store.GetSetting(r.Context(), store.SetPublicBaseURL); err == nil && v != "" {
		return v
	}
	return s.Cfg.Server.PublicBaseURL
}

// ---------- 分支与 MR 选择 ----------

// handleProjectBranches 列远端分支，供面板「选择分支进行审查」用。
func (s *Server) handleProjectBranches(w http.ResponseWriter, r *http.Request) {
	proj, err := s.Store.GetProject(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		notFoundOr(w, err)
		return
	}
	token, _ := s.Box.Open(proj.AccessTokenEnc)
	branches, err := ocr.ListRemoteBranches(r.Context(), proj.RepoURL, ocr.Credential{Token: token})
	if err != nil {
		// 不当作 500：可能只是网络或凭据问题，面板需要展示原因而不是白屏
		writeErr(w, http.StatusBadGateway, "获取分支列表失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"branches": branches,
		"default":  proj.DefaultBranch,
	})
}

// handleProjectPulls 列出该仓库的开放 MR，供面板「手动选择 MR」用。
//
// 只有 GitHub 类托管才有 MR 概念；本地路径仓库直接返回空列表 + 说明。
func (s *Server) handleProjectPulls(w http.ResponseWriter, r *http.Request) {
	proj, err := s.Store.GetProject(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		notFoundOr(w, err)
		return
	}
	token, _ := s.Box.Open(proj.AccessTokenEnc)
	owner, repo, perr := github.ParseOwnerRepo(proj.RepoFullName)
	if perr != nil || token == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"pulls": []any{},
			"note":  "该仓库未配置 GitHub 访问令牌，无法列出 MR；可直接手填 MR 号或改用分支审查",
		})
		return
	}
	gh := github.New(s.effectiveGitHubBase(r), token)
	pulls, lerr := gh.ListOpenPulls(r.Context(), owner, repo)
	if lerr != nil {
		writeErr(w, http.StatusBadGateway, "获取 MR 列表失败: "+lerr.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"pulls": pulls})
}

// lookupPull 按 MR 号补齐 base/head 信息。
//
// 面板里「手动选择 MR」只给一个号码，而建任务需要 base/head 的 SHA 做幂等键，
// 所以这里向 GitHub 取一次。没有令牌时明确报错，而不是建出一个跑不起来的任务。
func (s *Server) lookupPull(ctx context.Context, projectID string, number int) (*github.PullRequest, error) {
	proj, err := s.Store.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	token, err := s.Box.Open(proj.AccessTokenEnc)
	if err != nil || token == "" {
		return nil, errors.New("项目未配置仓库访问令牌")
	}
	owner, repo, err := github.ParseOwnerRepo(proj.RepoFullName)
	if err != nil {
		return nil, err
	}
	gh := github.New(s.cfgBase(ctx), token)
	return gh.GetPull(ctx, owner, repo, number)
}

// cfgBase 在没有 *http.Request 的场合取 GitHub 基址。
func (s *Server) cfgBase(ctx context.Context) string {
	if v, err := s.Store.GetSetting(ctx, store.SetGitHubAPIBase); err == nil && v != "" {
		return v
	}
	return s.Cfg.GitHub.APIBase
}

// ---------- 设置 ----------

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	all, err := s.Store.AllSettings(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	secret := all[store.SetWebhookSecret]
	if secret == "" {
		secret = s.Cfg.WebhookSecret
	}
	publicBase := s.effectivePublicBase(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"public_base_url": publicBase,
		"github_api_base": s.effectiveGitHubBase(r),
		// 只回显掩码，绝不回传明文
		"webhook_secret_set":  secret != "",
		"webhook_secret_hint": maskSecret(secret),
		"webhook_url":         strings.TrimRight(publicBase, "/") + "/webhook/github",
		"default_effort":      all[store.SetDefaultEffort],
		"default_timeout_min": all[store.SetDefaultTimeout],
		"default_concurrency": all[store.SetDefaultConcurr],
	})
}

type settingsReq struct {
	PublicBaseURL *string `json:"public_base_url"`
	GitHubAPIBase *string `json:"github_api_base"`
	// WebhookSecret 传 "generate" 表示生成一个新的随机密钥
	WebhookSecret      *string `json:"webhook_secret"`
	ClearWebhookSecret bool    `json:"clear_webhook_secret"`
	DefaultEffort      *string `json:"default_effort"`
	DefaultTimeout     *string `json:"default_timeout_min"`
	DefaultConcurrency *string `json:"default_concurrency"`
}

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var req settingsReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	set := func(key string, v *string) error {
		if v == nil {
			return nil
		}
		return s.Store.SetSetting(r.Context(), key, strings.TrimSpace(*v))
	}
	if err := set(store.SetPublicBaseURL, req.PublicBaseURL); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := set(store.SetGitHubAPIBase, req.GitHubAPIBase); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := set(store.SetDefaultEffort, req.DefaultEffort); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := set(store.SetDefaultTimeout, req.DefaultTimeout); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := set(store.SetDefaultConcurr, req.DefaultConcurrency); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if req.ClearWebhookSecret {
		if err := s.Store.SetSetting(r.Context(), store.SetWebhookSecret, ""); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
	} else if req.WebhookSecret != nil {
		v := strings.TrimSpace(*req.WebhookSecret)
		if v == "generate" {
			buf := make([]byte, 24)
			if _, err := rand.Read(buf); err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			v = hex.EncodeToString(buf)
		}
		if err := s.Store.SetSetting(r.Context(), store.SetWebhookSecret, v); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	s.handleGetSettings(w, r)
}

// maskSecret 只保留首尾各 4 位，用于「已配置」的确认展示。
func maskSecret(s string) string {
	if s == "" {
		return ""
	}
	if len(s) <= 10 {
		return strings.Repeat("•", len(s))
	}
	return s[:4] + strings.Repeat("•", 6) + s[len(s)-4:]
}
