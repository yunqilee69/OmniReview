package review

import (
	"os"
	"testing"

	"github.com/yunqilee69/omnireview/internal/ocr"
	"github.com/yunqilee69/omnireview/internal/store"
)

func loadComments(t *testing.T, path string) []ocr.Comment {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	r, err := ocr.ParseResult(b)
	if err != nil {
		t.Fatal(err)
	}
	return r.Comments
}

// 这条测试来自真实事故：一次 8 文件的审查，OCR 输出了 32 条 comment，
// 但实际只有 16 个缺陷——每个缺陷被重复输出了一次。
// 不去重会同时污染：行内评论（同一条说两遍）、摘要统计、以及 dispatch 噪音。
func TestBuildFindingsDeduplicatesRealOCRDuplicates(t *testing.T) {
	comments := loadComments(t, "testdata/result_duplicates.json")
	if len(comments) != 32 {
		t.Fatalf("fixture 期望 32 条原始 comment，实际 %d", len(comments))
	}

	got := buildFindings("tsk_x", comments, nil)
	if len(got) != 16 {
		t.Fatalf("去重后应为 16 条，实际 %d", len(got))
	}

	// 指纹必须唯一
	seen := map[string]bool{}
	for _, f := range got {
		if seen[f.Fingerprint] {
			t.Fatalf("重复指纹 %s", f.Fingerprint)
		}
		seen[f.Fingerprint] = true
	}

	// ID 必须连续且唯一
	ids := map[string]bool{}
	for _, f := range got {
		if ids[f.ID] {
			t.Fatalf("重复 ID %s", f.ID)
		}
		ids[f.ID] = true
	}
}

func TestBuildFindingsKeepsRicherDuplicate(t *testing.T) {
	// 同一缺陷两条：第二条建议代码更完整，应保留第二条的
	a := ocr.Comment{Path: "a.go", Category: "bug",
		ExistingCode: "if x == y {", Content: "短", SuggestionCode: "短建议"}
	b := a
	b.Content = "更完整的说明"
	b.SuggestionCode = "更长更完整的建议代码"
	b.EndLine = 9

	got := buildFindings("t", []ocr.Comment{a, b}, nil)
	if len(got) != 1 {
		t.Fatalf("应合并为 1 条，实际 %d", len(got))
	}
	if got[0].SuggestionCode != b.SuggestionCode {
		t.Fatalf("应保留信息更全的建议代码，实际 %q", got[0].SuggestionCode)
	}
	if got[0].EndLine != 9 {
		t.Fatalf("应取更大的 EndLine，实际 %d", got[0].EndLine)
	}
}

func TestBuildFindingsMarksNewAgainstPrevious(t *testing.T) {
	old := ocr.Comment{Path: "a.go", Category: "bug", ExistingCode: "old bug"}
	fresh := ocr.Comment{Path: "a.go", Category: "bug", ExistingCode: "new bug"}

	prev := map[string]struct{}{ocr.Fingerprint(old): {}}
	got := buildFindings("t", []ocr.Comment{old, fresh}, prev)

	byCode := map[string]store.Finding{}
	for _, f := range got {
		byCode[f.ExistingCode] = f
	}
	if byCode["old bug"].IsNew {
		t.Fatal("上一轮已存在的缺陷不应标记为新增")
	}
	if !byCode["new bug"].IsNew {
		t.Fatal("新出现的缺陷应标记为新增")
	}
}

func TestBuildFindingsNormalizesSeverity(t *testing.T) {
	got := buildFindings("t", []ocr.Comment{
		{Path: "a", Category: "bug", ExistingCode: "1", Severity: "CRITICAL"},
		{Path: "b", Category: "bug", ExistingCode: "2", Severity: "weird"},
	}, nil)
	if got[0].Severity != "critical" {
		t.Fatalf("大小写应归一，实际 %q", got[0].Severity)
	}
	if got[1].Severity != "medium" {
		t.Fatalf("未知等级应归为 medium（不能静音），实际 %q", got[1].Severity)
	}
}

func TestBuildFindingsEmpty(t *testing.T) {
	if got := buildFindings("t", nil, nil); len(got) != 0 {
		t.Fatalf("空输入应返回空切片，实际 %v", got)
	}
}
