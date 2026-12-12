package ocr

import (
	"os"
	"testing"
)

// 这些 fixture 是真实跑出来的 ocr 输出（v1.14.12 + glm-5.3 / deepseek），
// 不是手写的。任何 schema 漂移都会在这里炸，而不是在线上静默丢数据。

func load(t *testing.T, name string) *Result {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	r, err := ParseResult(b)
	if err != nil {
		t.Fatalf("解析 %s: %v", name, err)
	}
	return r
}

func TestParseCompleteResult(t *testing.T) {
	r := load(t, "result_complete.json")
	if r.Status != StatusComplete {
		t.Fatalf("status = %q, want complete", r.Status)
	}
	if len(r.Comments) != 2 {
		t.Fatalf("comments = %d, want 2", len(r.Comments))
	}
	if r.SessionID == "" {
		t.Fatal("session_id 必须存在，中断续跑依赖它")
	}
	c := r.Comments[0]
	if c.Path == "" {
		t.Fatal("path 为空") // 注意字段名是 path，不是 file
	}
	if c.ExistingCode == "" {
		t.Fatal("existing_code 为空：指纹以它为锚，缺了就没法稳定收敛")
	}
	if c.SuggestionCode == "" {
		t.Fatal("suggestion_code 为空：下游智能体拿不到可落地修复")
	}
	if c.Severity == "" || c.Category == "" {
		t.Fatal("severity/category 必填")
	}
}

func TestParseFailedResultKeepsDiagnostics(t *testing.T) {
	r := load(t, "result_failed.json")
	if r.Status != StatusFailed {
		t.Fatalf("status = %q", r.Status)
	}
	if r.SessionID == "" {
		t.Fatal("失败也要有 session_id，才能 --resume")
	}
	if r.RetryReport == nil || len(r.RetryReport.Requests) == 0 {
		t.Fatal("失败时必须保留 retry_report，否则无法判断是限流还是配置错")
	}
	att := r.RetryReport.Requests[0].Attempts[0]
	if att.ErrorClass == "" {
		t.Fatalf("attempt 缺少 error_class: %+v", att)
	}
	if r.RetryReport.FirstProviderError() == "" {
		t.Fatal("FirstProviderError 应能给出可读摘要")
	}
}

// 中断与 provider 故障在 retry_report 里是可区分的——这是任务状态的判定依据。
func TestCancelIsDistinguishableFromProviderError(t *testing.T) {
	cancelled := load(t, "result_failed.json")
	if !cancelled.IsCancelled() {
		t.Fatal("中断的结果必须被识别为 cancelled")
	}
	providerErr := load(t, "result_provider_error.json")
	if providerErr.IsCancelled() {
		t.Fatal("provider 故障不应被误判为中断")
	}
	if providerErr.RetryReport.Requests[0].Attempts[0].StatusCode != 404 {
		t.Fatalf("应保留 provider 返回码, got %+v",
			providerErr.RetryReport.Requests[0].Attempts[0])
	}
}

func TestCancelIsReportedAsFailed(t *testing.T) {
	// 这是本项目最重要的一个认知：ocr 不区分「被人中断」和「执行失败」。
	// 所以任务状态必须我们自己兜；测试固化这个事实，防止有人误以为
	// 可以直接把 Result.Status 当成任务状态。
	r := load(t, "result_failed.json")
	if r.Status == StatusComplete {
		t.Fatal("中断不应被报成 complete")
	}
	if r.Manifest == nil || r.Manifest.TerminalState != "failed" {
		t.Fatalf("manifest.terminal_state 期望 failed，实际 %+v", r.Manifest)
	}
}

func TestCoverageIncompleteDetectsUnreviewedFiles(t *testing.T) {
	r := load(t, "result_failed.json")
	if r.Manifest == nil {
		t.Fatal("缺 manifest")
	}
	// 8 个文件全部 selected 但全部 failed → 覆盖率缺口应为 8
	if got := r.Manifest.Coverage.Incomplete(); got != 8 {
		t.Fatalf("Incomplete = %d, want 8", got)
	}
	st := r.Manifest.Coverage.Stats()
	if st.Selected != 8 || st.Failed != 8 {
		t.Fatalf("coverage stats = %+v", st)
	}
}

func TestCoverageCompleteHasNoGap(t *testing.T) {
	r := load(t, "result_complete_multi.json")
	if r.Status != StatusComplete {
		t.Fatalf("status = %q", r.Status)
	}
	if got := r.Manifest.Coverage.Incomplete(); got != 0 {
		t.Fatalf("完整审查不应有覆盖缺口，得到 %d", got)
	}
	if len(r.Comments) < 10 {
		t.Fatalf("多文件样本应有多条发现，得到 %d", len(r.Comments))
	}
	// 同一批结果里指纹必须互不相同，否则收敛判定会把它们当同一个问题
	seen := map[string]string{}
	for _, c := range r.Comments {
		fp := Fingerprint(c)
		if prev, ok := seen[fp]; ok {
			t.Fatalf("指纹碰撞: %q 与 %q 算出同一个指纹", prev, c.Content)
		}
		seen[fp] = c.Content
	}
}

func TestParseSkippedResult(t *testing.T) {
	r := load(t, "result_skipped.json")
	if r.Status != StatusSkipped {
		t.Fatalf("status = %q", r.Status)
	}
	if r.Summary.FilesReviewed != 0 {
		t.Fatal("skipped 不应有已审文件")
	}
}

func TestCoverageItemAcceptsStringAndObject(t *testing.T) {
	var c CoverageItem
	if err := c.UnmarshalJSON([]byte(`"a.go"`)); err != nil || c.Path != "a.go" {
		t.Fatalf("字符串形态解析失败: %+v err=%v", c, err)
	}
	var c2 CoverageItem
	if err := c2.UnmarshalJSON([]byte(`{"path":"b.go","reason":"excluded by pattern"}`)); err != nil {
		t.Fatal(err)
	}
	if c2.Path != "b.go" || c2.Reason == "" {
		t.Fatalf("对象形态解析失败: %+v", c2)
	}
}

func TestElapsedDuration(t *testing.T) {
	r := load(t, "result_complete_multi.json")
	if d := r.Summary.ElapsedDuration(); d <= 0 {
		t.Fatalf("elapsed %q 解析出的 duration = %v", r.Summary.Elapsed, d)
	}
	if d := (Summary{Elapsed: "garbage"}).ElapsedDuration(); d != 0 {
		t.Fatal("非法 duration 应返回 0 而不是 panic")
	}
}
