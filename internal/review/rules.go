package review

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/yunqilee69/omnireview/internal/ocr"
	"github.com/yunqilee69/omnireview/internal/store"
)

// composeRules 把项目「选用的规则库条目」合成一份 rule.json，落成临时文件。
//
// 规则库是全局的、项目只做选择，所以同一套「Java 团队规范」可以被多个项目复用。
//
// 返回空路径表示「不传 --rule」，此时 ocr 会自己去仓库里找
// <repo>/.opencodereview/rule.json 与 ~/.opencodereview/rule.json。
// 这个区分很重要：**一旦传了 --rule，仓库内的 rule.json 就不再生效**
// （实测优先级 Custom > Project > Global > Built-in）。
func (e *Engine) composeRules(ctx context.Context, proj *store.Project) (string, func(), error) {
	noop := func() {}

	var ids []string
	if raw := strings.TrimSpace(proj.RuleSetIDs); raw != "" && raw != "[]" {
		if err := json.Unmarshal([]byte(raw), &ids); err != nil {
			return "", noop, fmt.Errorf("项目选用的规则库格式错误：%w", err)
		}
	}

	var entries []ocr.RuleEntry
	for _, id := range ids {
		rs, err := e.Store.GetRuleSet(ctx, id)
		if err != nil {
			// 规则库被删了但项目还引用着：跳过而不是让整个任务失败
			e.Log.Warn("项目引用的规则库不存在，已跳过", "project", proj.ID, "rule_set", id)
			continue
		}
		if !rs.Enabled {
			continue
		}
		glob := strings.TrimSpace(rs.PathGlob)
		if glob == "" {
			glob = "**/*"
		}
		merged := rs.MergeSystemRule
		entries = append(entries, ocr.RuleEntry{
			Path: glob, Rule: rs.Content, MergeSystemRule: &merged,
		})
	}

	// 兼容面板里手工写的 rules_json（历史字段，优先级最低）
	if raw := strings.TrimSpace(proj.RulesJSON); raw != "" {
		norm, err := ocr.NormalizeRuleJSON(raw)
		if err != nil {
			return "", noop, fmt.Errorf("项目规则无效：%w", err)
		}
		var rf ocr.RuleFile
		if jerr := json.Unmarshal([]byte(norm), &rf); jerr == nil {
			entries = append(entries, rf.Rules...)
		}
	}

	if len(entries) == 0 {
		return proj.RulePath, noop, nil
	}

	merged := true
	for _, en := range entries {
		if !en.MergesSystem() {
			merged = false
		}
	}
	_ = merged

	out := ocr.RuleFile{Rules: entries}
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return "", noop, err
	}
	if _, verr := ocr.NormalizeRuleJSON(string(b)); verr != nil {
		return "", noop, fmt.Errorf("合成后的规则无效：%w", verr)
	}

	f, ferr := os.CreateTemp("", "omnireview-rule-*.json")
	if ferr != nil {
		return "", noop, ferr
	}
	if _, werr := f.Write(b); werr != nil {
		f.Close()
		os.Remove(f.Name())
		return "", noop, werr
	}
	f.Close()
	return f.Name(), func() { os.Remove(f.Name()) }, nil
}

// resolveThinking 把「档位名」解析成要合并进请求体的 extra_body。
//
// 档位未指定时用模型配置的默认档位；模型没配档位则返回 nil（保持端点默认行为）。
func resolveThinking(prof *store.LLMProfile, chosen string) (map[string]any, error) {
	opts, err := ocr.ParseThinkingOptions(prof.ThinkingOptions)
	if err != nil {
		return nil, err
	}
	if len(opts) == 0 {
		return nil, nil
	}
	label := strings.TrimSpace(chosen)
	if label == "" {
		label = strings.TrimSpace(prof.DefaultThinking)
	}
	if label == "" {
		return nil, nil
	}
	for _, o := range opts {
		if o.Label == label {
			return o.ExtraBody, nil
		}
	}
	return nil, fmt.Errorf("思考强度档位 %q 不存在于模型 %q 的配置里", label, prof.Name)
}
