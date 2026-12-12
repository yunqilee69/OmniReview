package api

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/yunqilee69/omnireview/internal/ocr"
)

type checkRulesReq struct {
	RulesJSON string   `json:"rules_json"`
	Files     []string `json:"files"`
}

type ruleMatch struct {
	File    string `json:"file"`
	Source  string `json:"source"`
	Pattern string `json:"pattern"`
	Error   string `json:"error,omitempty"`
}

// handleCheckRules 用 ocr 自己的 rules check 做一次干跑：
// 给定规则 JSON 和一组文件，回报每个文件命中了哪一层、哪条 pattern。
//
// 这个端点的价值在于对抗「静默失效」——ocr 对 JSON 结构写错是不报错的，
// 规则会无声退回内置。只有让用户看到 Source 那一行，才知道有没有生效。
func (s *Server) handleCheckRules(w http.ResponseWriter, r *http.Request) {
	var req checkRulesReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	norm, err := ocr.NormalizeRuleJSON(req.RulesJSON)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "项目规则无效："+err.Error())
		return
	}
	if len(req.Files) == 0 || len(req.Files) > 40 {
		writeErr(w, http.StatusBadRequest, "files 需要 1..40 个文件路径")
		return
	}

	args := []string{"rules", "check"}
	var tmp string
	if norm != "" {
		f, ferr := os.CreateTemp("", "omnireview-check-*.json")
		if ferr != nil {
			writeErr(w, http.StatusInternalServerError, ferr.Error())
			return
		}
		defer os.Remove(f.Name())
		f.WriteString(norm)
		f.Close()
		tmp = f.Name()
		args = append(args, "--rule", tmp)
	}

	// 项目仓库路径只用来让 glob 匹配有正确的相对基准；没有 clone 也能跑
	repoDir := ""
	if proj, perr := s.Store.GetProject(r.Context(), chi.URLParam(r, "id")); perr == nil {
		repoDir = filepath.Join(s.Cfg.DataDir, "repos-check", proj.ID)
		os.MkdirAll(repoDir, 0o755)
		args = append(args, "--repo", repoDir)
	}

	bin := s.Cfg.OCR.Bin
	if bin == "" {
		bin = "ocr"
	}
	out := make([]ruleMatch, 0, len(req.Files))
	for _, f := range req.Files {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		cmd := exec.CommandContext(r.Context(), bin, append(args, f)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + s.Cfg.OCR.Home}
		raw, cerr := cmd.CombinedOutput()
		m := ruleMatch{File: f}
		if cerr != nil {
			m.Error = strings.TrimSpace(string(raw))
			if m.Error == "" {
				m.Error = cerr.Error()
			}
		} else {
			for _, line := range strings.Split(string(raw), "\n") {
				line = strings.TrimSpace(line)
				switch {
				case strings.HasPrefix(line, "Source:"):
					m.Source = strings.TrimSpace(strings.TrimPrefix(line, "Source:"))
				case strings.HasPrefix(line, "Pattern:"):
					m.Pattern = strings.TrimSpace(strings.TrimPrefix(line, "Pattern:"))
				}
			}
		}
		out = append(out, m)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"matches": out,
		"applied": norm != "",
		"summary": ocr.SummarizeRules(norm),
		"note":    "Source 若是 \"System built-in\"，说明你的规则没有命中——检查 path glob 是否匹配该文件",
	})
}
