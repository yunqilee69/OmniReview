package dispatch

import (
	"fmt"
	"sort"
	"strings"

	"github.com/yunqilee69/omnireview/internal/ocr"
	"github.com/yunqilee69/omnireview/internal/store"
)

// SummaryMarker 让同一个 PR 的摘要评论可以被定位并 PATCH 更新。
//
// 不加标记的后果：一个 PR 每次 push 都新增一条摘要评论，五个回合之后
// 开发者面前挂着五份互相矛盾的结论，采纳率直接归零。
func SummaryMarker(projectID string, prNumber int) string {
	return fmt.Sprintf("<!-- omnireview:summary:project=%s:pr=%d -->", projectID, prNumber)
}

// InlineMarker 标记行级评论的来源任务，便于排查「这条评论是哪一轮发的」。
func InlineMarker(taskID string, fp string) string {
	if len(fp) > 8 {
		fp = fp[:8]
	}
	return fmt.Sprintf("<!-- omnireview:inline:task=%s:fp=%s -->", taskID, fp)
}

// RenderInput 是渲染摘要所需的一切。
type RenderInput struct {
	ProjectID   string
	PRNumber    int
	Task        *store.Task
	Findings    []store.Finding
	InlineCount int  // 已作为行级评论发出的条数
	HasCoverage bool // 有 manifest 时展示覆盖率
	Coverage    ocr.CoverageStats
	Incomplete  int
	// Capped/Converged 留给第二期的修复闭环使用
	Note string
}

// RenderSummary 生成 PR 摘要评论正文。
func RenderSummary(in RenderInput) string {
	var b strings.Builder

	b.WriteString(SummaryMarker(in.ProjectID, in.PRNumber))
	b.WriteString("\n")

	counts := countBySeverity(in.Findings)
	actionable := counts[ocr.SevCritical] + counts[ocr.SevHigh]

	headline := "## 🤖 OmniReview 审查结果\n\n"
	if in.Task != nil && in.Task.OCRStatus == string(ocr.StatusSkipped) {
		headline = "## 🤖 OmniReview：本次没有可审的改动\n\n"
	}
	b.WriteString(headline)

	switch {
	case len(in.Findings) == 0:
		b.WriteString("**结论**：未发现问题。\n")
	case actionable > 0:
		fmt.Fprintf(&b, "**结论**：发现 %d 个问题，其中 **%d 个需要处理**（critical/high）。\n",
			len(in.Findings), actionable)
	default:
		fmt.Fprintf(&b, "**结论**：发现 %d 个问题，均非阻塞（medium/low）。\n", len(in.Findings))
	}

	// 统计表
	if len(in.Findings) > 0 {
		b.WriteString("\n| 严重度 | 数量 |\n|---|---:|\n")
		for _, sev := range []ocr.Severity{ocr.SevCritical, ocr.SevHigh, ocr.SevMedium, ocr.SevLow} {
			if n := counts[sev]; n > 0 {
				fmt.Fprintf(&b, "| %s | %d |\n", sev, n)
			}
		}
	}

	// 执行信息
	if in.Task != nil {
		var meta []string
		if in.Task.OCRStatus != "" {
			meta = append(meta, "ocr="+in.Task.OCRStatus)
		}
		if in.Task.FilesReviewed > 0 {
			meta = append(meta, fmt.Sprintf("已审 %d 文件", in.Task.FilesReviewed))
		}
		if in.Task.TotalTokens > 0 {
			meta = append(meta, fmt.Sprintf("%d tokens", in.Task.TotalTokens))
		}
		if in.Task.ElapsedMS > 0 {
			meta = append(meta, fmt.Sprintf("%.1fs", float64(in.Task.ElapsedMS)/1000))
		}
		if len(meta) > 0 {
			b.WriteString("\n<sub>" + strings.Join(meta, " · ") + "</sub>\n")
		}
	}

	// 覆盖缺口：这是最容易骗人的地方，必须显式暴露
	if in.HasCoverage && in.Incomplete > 0 {
		fmt.Fprintf(&b, "\n> ⚠️ **覆盖不完整**：%d/%d 个文件没有审完（%d 失败）。以下结论不代表全量代码。\n",
			in.Incomplete, in.Coverage.Selected, in.Coverage.Failed)
	}

	// 需要处理的问题
	if actionable > 0 {
		b.WriteString("\n### 需要处理\n\n")
		for _, f := range in.Findings {
			if !ocr.AtLeast(ocr.Severity(f.Severity), ocr.SevHigh) {
				continue
			}
			renderFinding(&b, f)
		}
	}

	// 折叠的其余问题
	if rest := len(in.Findings) - actionable; rest > 0 {
		b.WriteString("\n<details><summary>其余 ")
		b.WriteString(fmt.Sprint(rest))
		b.WriteString(" 条（medium/low，可延后）</summary>\n\n")
		for _, f := range in.Findings {
			if ocr.AtLeast(ocr.Severity(f.Severity), ocr.SevHigh) {
				continue
			}
			renderFinding(&b, f)
		}
		b.WriteString("</details>\n")
	}

	if in.InlineCount > 0 {
		fmt.Fprintf(&b, "\n> 其中 %d 条已作为行内评论标注在对应代码行。\n", in.InlineCount)
	}
	if in.Note != "" {
		b.WriteString("\n> " + in.Note + "\n")
	}

	b.WriteString("\n<sub>OmniReview · task `" + taskID(in.Task) +
		"` · 重跑只会更新本条评论，不会新增</sub>\n")
	return b.String()
}

func renderFinding(b *strings.Builder, f store.Finding) {
	title := f.Path
	if f.StartLine > 0 {
		title = fmt.Sprintf("%s:%d", f.Path, f.StartLine)
	}
	fmt.Fprintf(b, "- `%s` **[%s/%s]** %s\n", title, f.Severity, f.Category, f.Content)
	// 摘要里不再展开 suggestion_code：行内评论里已经给了，
	// 这里再贴一遍会让摘要变成墙，反而没人看。
}

// RenderInlineBody 生成单条行内评论正文（带 suggestion 块）。
func RenderInlineBody(taskID string, f store.Finding) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**[%s/%s]** %s\n", f.Severity, f.Category, f.Content)
	if f.SuggestionCode != "" && f.ExistingCode != "" {
		// 有建议代码才给 suggestion 块：GitHub 会渲染成「直接提交建议」按钮。
		b.WriteString("\n```suggestion\n")
		b.WriteString(strings.TrimRight(f.SuggestionCode, "\n"))
		b.WriteString("\n```\n")
	} else if f.SuggestionCode != "" {
		b.WriteString("\n建议改为：\n\n```\n")
		b.WriteString(strings.TrimRight(f.SuggestionCode, "\n"))
		b.WriteString("\n```\n")
	}
	b.WriteString("\n")
	b.WriteString(InlineMarker(taskID, f.Fingerprint))
	return b.String()
}

// CountBySeverity 暴露给面板复用。
func CountBySeverity(fs []store.Finding) map[ocr.Severity]int { return countBySeverity(fs) }

func countBySeverity(fs []store.Finding) map[ocr.Severity]int {
	m := map[ocr.Severity]int{}
	for _, f := range fs {
		m[ocr.Normalize(ocr.Severity(f.Severity))]++
	}
	return m
}

// SortFindings 把严重度高的排前面，同级按路径行号。
func SortFindings(fs []store.Finding) {
	sort.SliceStable(fs, func(i, j int) bool {
		ri, rj := ocr.Rank(ocr.Severity(fs[i].Severity)), ocr.Rank(ocr.Severity(fs[j].Severity))
		if ri != rj {
			return ri > rj
		}
		if fs[i].Path != fs[j].Path {
			return fs[i].Path < fs[j].Path
		}
		return fs[i].StartLine < fs[j].StartLine
	})
}

func taskID(t *store.Task) string {
	if t == nil {
		return "-"
	}
	return t.ID
}
