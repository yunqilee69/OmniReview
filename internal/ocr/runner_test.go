package ocr

import (
	"reflect"
	"testing"
)

func TestBuildArgsRangeUsesGivenRefs(t *testing.T) {
	// PR 场景：调用方必须传已经算好的 merge-base，这里只验证透传。
	got := BuildArgs(Spec{Mode: ModeRange, From: "mb123", To: "head456"}, "/tmp/o.json")
	want := []string{"review", "--from", "mb123", "--to", "head456",
		"--format", "json", "--audience", "agent", "--output", "/tmp/o.json"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
}

func TestBuildArgsWorkspaceHasNoRange(t *testing.T) {
	got := BuildArgs(Spec{Mode: ModeWorkspace}, "/tmp/o.json")
	for _, a := range got {
		if a == "--from" || a == "--to" || a == "--commit" {
			t.Fatalf("workspace 模式不应带范围参数: %v", got)
		}
	}
}

func TestBuildArgsOptionalFlagsOmitted(t *testing.T) {
	got := BuildArgs(Spec{Mode: ModeWorkspace}, "/tmp/o.json")
	for _, a := range got {
		switch a {
		case "--effort", "--concurrency", "--timeout", "--max-tokens-budget",
			"--rule", "--exclude", "--resume":
			t.Fatalf("零值参数不应出现: %v", got)
		}
	}
}

func TestBuildArgsAllFlags(t *testing.T) {
	got := BuildArgs(Spec{
		Mode: ModeCommit, Commit: "abc", Effort: "high", Concurrency: 2,
		TimeoutMin: 30, MaxTokensBudget: 200000, RulePath: "/r.json",
		Exclude: "**/generated/*", Resume: "sess-1",
	}, "/tmp/o.json")
	want := []string{"review", "--commit", "abc", "--format", "json",
		"--audience", "agent", "--output", "/tmp/o.json",
		"--effort", "high", "--concurrency", "2", "--timeout", "30",
		"--max-tokens-budget", "200000", "--rule", "/r.json",
		"--exclude", "**/generated/*", "--resume", "sess-1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
}

func TestEnvWhitelistExcludesInheritedSecrets(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "ghp_must_not_leak")
	t.Setenv("OMNIREVIEW_MASTER_KEY", "must_not_leak")
	r := &Runner{Home: "/data/ocr", LLM: LLM{
		BaseURL: "http://llm/v1", Token: "vk-1", Model: "m", Protocol: "openai",
	}}
	env := r.env()
	joined := ""
	for _, e := range env {
		joined += e + "\n"
	}
	if contains(joined, "ghp_must_not_leak") || contains(joined, "must_not_leak") {
		t.Fatalf("子进程环境泄露了宿主密钥:\n%s", joined)
	}
	for _, want := range []string{"OCR_LLM_URL=http://llm/v1", "OCR_LLM_TOKEN=vk-1",
		"OCR_LLM_MODEL=m", "OCR_LLM_PROTOCOL=openai", "OCR_HOME=/data/ocr"} {
		if !contains(joined, want) {
			t.Fatalf("缺少 %q，实际:\n%s", want, joined)
		}
	}
}

func contains(s, sub string) bool {
	if len(sub) == 0 {
		return true
	}
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
