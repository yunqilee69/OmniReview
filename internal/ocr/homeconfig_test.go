package ocr

import (
	"os"
	"path/filepath"
	"testing"
)

// 这条链路是「思考强度」的唯一入口：extra_body 只能经 config.json 注入。
// 一旦有人改回 OCR_LLM_* 环境变量，整个 llm 配置块会被短路，档位就失效了。
func TestWriteHomeConfigCarriesExtraBody(t *testing.T) {
	dir := t.TempDir()
	err := WriteHomeConfig(dir, LLMConfig{
		URL: "http://llm/v1", AuthToken: "tk", Model: "m", Protocol: "openai",
		ExtraBody: map[string]any{"reasoning_effort": "high", "top_k": 5},
	})
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "config.json")
	b, rerr := os.ReadFile(p)
	if rerr != nil {
		t.Fatal(rerr)
	}
	s := string(b)
	for _, want := range []string{`"url": "http://llm/v1"`, `"reasoning_effort": "high"`, `"top_k": 5`} {
		if !contains(s, want) {
			t.Fatalf("config.json 缺 %s:\n%s", want, s)
		}
	}
	// 里面有模型 token，必须只有 owner 可读
	info, _ := os.Stat(p)
	if info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("config.json 权限过松: %v", info.Mode().Perm())
	}
}

func TestProjectHomeIsolatesProjects(t *testing.T) {
	a := ProjectHome("/data/ocr-home", "prj_a")
	b := ProjectHome("/data/ocr-home", "prj_b")
	if a == b {
		t.Fatal("不同项目必须用不同 OCR_HOME，否则模型/思考强度会串味")
	}
}

func TestParseThinkingOptions(t *testing.T) {
	opts, err := ParseThinkingOptions(`[{"label":"高","extra_body":{"reasoning_effort":"high"}}]`)
	if err != nil || len(opts) != 1 || opts[0].Label != "高" {
		t.Fatalf("opts=%+v err=%v", opts, err)
	}
	if _, err := ParseThinkingOptions(`[{"label":""}]`); err == nil {
		t.Fatal("缺 label 应报错")
	}
	if _, err := ParseThinkingOptions(`[{"label":"高"},{"label":"高"}]`); err == nil {
		t.Fatal("重复档位名应报错")
	}
	if o, err := ParseThinkingOptions(`[]`); err != nil || len(o) != 0 {
		t.Fatal("空数组应为空档位")
	}
}

func TestParseRulesCheck(t *testing.T) {
	out := `File: A.java
Source: System built-in
Pattern: **/*.java
Rule:
────────────────────────────────────────
#### Tips
- 不要拼 SQL
`
	pattern, content := parseRulesCheck(out)
	if pattern != "**/*.java" {
		t.Fatalf("pattern = %q", pattern)
	}
	if !contains(content, "不要拼 SQL") {
		t.Fatalf("content = %q", content)
	}
}
