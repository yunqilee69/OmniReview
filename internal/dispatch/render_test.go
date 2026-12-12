package dispatch

import (
	"strings"
	"testing"

	"github.com/yunqilee69/omnireview/internal/ocr"
	"github.com/yunqilee69/omnireview/internal/store"
)

func f(sev, cat, path, content string, line int) store.Finding {
	return store.Finding{Path: path, StartLine: line, EndLine: line,
		Severity: sev, Category: cat, Content: content}
}

func TestSummaryHasStableMarker(t *testing.T) {
	body := RenderSummary(RenderInput{ProjectID: "p1", PRNumber: 7,
		Findings: []store.Finding{f("high", "bug", "a.go", "越界", 10)}})
	want := SummaryMarker("p1", 7)
	if !strings.Contains(body, want) {
		t.Fatalf("摘要必须带可定位标记 %q，否则重跑会重复发评论", want)
	}
	// 标记必须只由 project+pr 决定，不含 task id——换了任务也要能 PATCH 同一条
	if strings.Contains(want, "task") {
		t.Fatal("marker 不应包含 task id")
	}
}

func TestSummarySplitsActionableAndCollapsesRest(t *testing.T) {
	body := RenderSummary(RenderInput{ProjectID: "p1", PRNumber: 1, Findings: []store.Finding{
		f("critical", "bug", "a.go", "空指针", 1),
		f("high", "security", "b.go", "SQL 注入", 2),
		f("medium", "style", "c.go", "命名", 3),
		f("low", "style", "d.go", "空格", 4),
	}})
	if !strings.Contains(body, "### 需要处理") {
		t.Fatal("critical/high 必须有独立小节")
	}
	if !strings.Contains(body, "<details>") {
		t.Fatal("medium/low 必须折叠，否则摘要变噪音墙")
	}
	if !strings.Contains(body, "2 个需要处理") {
		t.Fatalf("结论行应统计出 2 个需处理，实际:\n%s", body)
	}
}

func TestSummaryExposesCoverageGap(t *testing.T) {
	body := RenderSummary(RenderInput{ProjectID: "p1", PRNumber: 1,
		Findings:    []store.Finding{f("high", "bug", "a.go", "x", 1)},
		HasCoverage: true,
		Coverage:    ocr.CoverageStats{Selected: 8, Completed: 0, Failed: 8},
		Incomplete:  8,
	})
	if !strings.Contains(body, "覆盖不完整") {
		t.Fatalf("覆盖率缺口必须显式暴露，否则用户会以为全量审过了:\n%s", body)
	}
}

func TestSummaryCleanCase(t *testing.T) {
	body := RenderSummary(RenderInput{ProjectID: "p1", PRNumber: 1})
	if !strings.Contains(body, "未发现问题") {
		t.Fatalf("零发现时应有明确结论:\n%s", body)
	}
	if strings.Contains(body, "### 需要处理") {
		t.Fatal("零发现不应有处理小节")
	}
}

func TestInlineBodyUsesSuggestionBlockOnlyWithBothParts(t *testing.T) {
	both := RenderInlineBody("t1", store.Finding{Severity: "high", Category: "bug",
		Content: "越界", ExistingCode: "for(;;)", SuggestionCode: "for(;i<n;)", Fingerprint: "abcdef1234"})
	if !strings.Contains(both, "```suggestion") {
		t.Fatal("同时有 existing_code 与 suggestion_code 时应渲染 suggestion 块（可一键应用）")
	}
	if !strings.Contains(both, "fp=abcdef12") {
		t.Fatalf("行内评论应带来源标记: %s", both)
	}

	onlySuggestion := RenderInlineBody("t1", store.Finding{Severity: "high",
		Content: "x", SuggestionCode: "fix()", Fingerprint: "f"})
	if strings.Contains(onlySuggestion, "```suggestion") {
		t.Fatal("没有 original 代码片段时不能用 suggestion 块——GitHub 会把它当整行替换，导致误改")
	}

	none := RenderInlineBody("t1", store.Finding{Severity: "high", Content: "x", Fingerprint: "f"})
	if strings.Contains(none, "```") {
		t.Fatal("无建议代码时不应出现代码块")
	}
}

func TestSortFindingsPutsSeverityFirst(t *testing.T) {
	fs := []store.Finding{
		f("low", "style", "a.go", "1", 1),
		f("critical", "bug", "z.go", "2", 9),
		f("high", "bug", "a.go", "3", 5),
		f("high", "bug", "a.go", "4", 2),
	}
	SortFindings(fs)
	order := []string{fs[0].Severity, fs[1].Severity, fs[2].Severity, fs[3].Severity}
	want := []string{"critical", "high", "high", "low"}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("排序错误: %v", order)
		}
	}
	if fs[1].StartLine > fs[2].StartLine {
		t.Fatal("同严重度应按行号升序")
	}
}

func TestFilterSeverityThreshold(t *testing.T) {
	fs := []store.Finding{
		f("critical", "", "a", "", 0), f("high", "", "a", "", 0),
		f("medium", "", "a", "", 0), f("low", "", "a", "", 0),
	}
	if n := len(filterSeverity(fs, "high")); n != 2 {
		t.Fatalf("high 阈值应留 2 条，得到 %d", n)
	}
	if n := len(filterSeverity(fs, "low")); n != 4 {
		t.Fatalf("low 阈值应留 4 条，得到 %d", n)
	}
	if n := len(filterSeverity(fs, "")); n != 2 {
		t.Fatalf("空阈值默认 high，得到 %d", n)
	}
}

func TestPayloadShape(t *testing.T) {
	proj := &store.Project{ID: "p1", Name: "nebula", RepoFullName: "o/r"}
	task := &store.Task{ID: "t1", PRNumber: 3, Title: "feat", HeadSHA: "abc",
		Status: store.TaskCompleted, OCRStatus: "complete"}
	withFP := f("high", "bug", "a.go", "越界", 10)
	withFP.Fingerprint = "deadbeef"
	p := buildPayload(proj, task, []store.Finding{withFP})
	if p.Schema != "omnireview.result.v1" {
		t.Fatalf("schema = %q", p.Schema)
	}
	if p.PR == nil || p.PR.Number != 3 {
		t.Fatal("PR 引用缺失，下游智能体无法定位分支")
	}
	if p.Findings[0].Fingerprint == "" {
		t.Fatal("指纹必须透出，否则无法区分新旧问题")
	}
	if p.Conclusion != "actionable" {
		t.Fatalf("conclusion = %q", p.Conclusion)
	}

	clean := buildPayload(proj, task, nil)
	if clean.Conclusion != "clean" {
		t.Fatalf("无发现时 conclusion 应为 clean，得到 %q", clean.Conclusion)
	}
}
