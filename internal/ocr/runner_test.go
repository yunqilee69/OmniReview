package ocr

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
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

// 这组用例盯的是「serve 重启不能打断正在跑的 ocr」这个前提。
//
// 原来的实现有两个硬伤，任意一个都能让子进程跟着父进程一起废掉：
//   - stdout/stderr 指向 bytes.Buffer，os/exec 会用管道 + 拷贝 goroutine，
//     父进程一死读端消失，管道写满 64KB 子进程就卡死或死在 EPIPE 上
//   - 结果路径是随机临时名且 defer 删除，重启后没人知道结果写在哪
func TestRunWritesResultToGivenPathAndReportsPID(t *testing.T) {
	dir := t.TempDir()
	outPath := filepath.Join(dir, "out.json")

	// 假 ocr：按 --output 写一份能解析的结果，同时往 stdout/stderr 各写一行。
	script := filepath.Join(dir, "fake-ocr.sh")
	body := `#!/bin/sh
out=""
while [ $# -gt 0 ]; do
  if [ "$1" = "--output" ]; then out="$2"; shift 2; continue; fi
  shift
done
echo "progress line"
echo "warn line" >&2
printf '{"status":"complete","session_id":"sess-42","summary":{"files_reviewed":1}}' > "$out"
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	var gotPID int
	r := &Runner{Bin: script}
	out, err := r.Run(context.Background(), Spec{
		RepoDir: dir, Mode: ModeWorkspace, OutputPath: outPath,
		OnStart: func(pid int) { gotPID = pid },
	})
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if gotPID <= 0 {
		t.Fatalf("必须在 Wait 之前回调 pid，否则重启后无从认领: %d", gotPID)
	}
	if out.Result == nil || out.Result.SessionID != "sess-42" {
		t.Fatalf("应从指定路径读到结果: %+v", out.Result)
	}
	if !strings.Contains(out.Stderr, "warn line") {
		t.Fatalf("stderr 应落文件并读回: %q", out.Stderr)
	}
	// 结果文件必须由调用方给路径、执行完还在（不再 defer 删掉）
	if _, statErr := os.Stat(outPath); statErr != nil {
		t.Fatalf("结果文件应留在指定路径: %v", statErr)
	}
	stdoutFile := outPath + ".stdout"
	b, rerr := os.ReadFile(stdoutFile)
	if rerr != nil || !strings.Contains(string(b), "progress line") {
		t.Fatalf("stdout 应写到文件而不是管道: %v %q", rerr, string(b))
	}
}
