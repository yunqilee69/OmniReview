package ocr

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// LLMConfig 是写到 <OCR_HOME>/config.json 里的 llm 段。
//
// 为什么不用 OCR_LLM_* 环境变量：**环境变量会把整个 llm 配置块短路掉**。
// 实测——只要设了 OCR_LLM_URL，config.json 里的 llm.extra_body 就不再注入请求；
// 而 extra_body 是唯一能把 reasoning_effort / thinking 预算塞进请求的入口。
// 所以本项目一律走 config.json，每个项目一个独立 OCR_HOME。
type LLMConfig struct {
	URL        string `json:"url,omitempty"`
	AuthToken  string `json:"auth_token,omitempty"`
	Model      string `json:"model,omitempty"`
	Protocol   string `json:"protocol,omitempty"`
	TimeoutSec int    `json:"timeout_sec,omitempty"`
	// ExtraBody 会被原样合并进请求体：reasoning_effort、thinking.budget_tokens、
	// top_k、verbosity 等都走这里。
	ExtraBody map[string]any `json:"extra_body,omitempty"`
}

type homeConfig struct {
	LLM LLMConfig `json:"llm"`
}

// ProjectHome 返回某个项目专属的 OCR_HOME。
//
// 每项目一个目录，换来三件事：
//  1. 不同项目可以用不同的模型 / 思考强度（extra_body 不同）
//  2. 会话（sessions/）按项目隔离，--resume 不会串到别的项目
//  3. config.json 里存的是该项目的模型 token，0600 且互不可见
func ProjectHome(root, projectID string) string {
	return filepath.Join(root, projectID)
}

// WriteHomeConfig 把模型配置写到 <dir>/config.json（0600）。
func WriteHomeConfig(dir string, c LLMConfig) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(homeConfig{LLM: c}, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "config.json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return fmt.Errorf("写 %s: %w", tmp, err)
	}
	// 原子替换：worker 可能被中断后立刻重跑，半截 config 会让 ocr 启动失败
	return os.Rename(tmp, path)
}

// ThinkingOption 是模型配置里可选的「思考强度」档位。
//
// 之所以存成「名字 + 任意 body 片段」而不是枚举 low/medium/high：
// 不同提供商的开关完全不同——OpenAI 兼容端点是 reasoning_effort，
// Anthropic 是 thinking.budget_tokens，还有的用 thinking.type。
// 硬编码枚举会把用户锁死在某一家。
type ThinkingOption struct {
	Label     string         `json:"label"`
	ExtraBody map[string]any `json:"extra_body"`
}

// ParseThinkingOptions 解析并校验档位列表。
func ParseThinkingOptions(raw string) ([]ThinkingOption, error) {
	if raw == "" || raw == "[]" {
		return nil, nil
	}
	var opts []ThinkingOption
	if err := json.Unmarshal([]byte(raw), &opts); err != nil {
		return nil, fmt.Errorf("思考强度档位格式错误：%w", err)
	}
	seen := map[string]bool{}
	for i, o := range opts {
		if o.Label == "" {
			return nil, fmt.Errorf("第 %d 个档位缺少 label", i+1)
		}
		if seen[o.Label] {
			return nil, fmt.Errorf("档位名重复：%s", o.Label)
		}
		seen[o.Label] = true
	}
	return opts, nil
}
