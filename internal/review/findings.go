package review

import (
	"fmt"

	"github.com/yunqilee69/omnireview/internal/ocr"
	"github.com/yunqilee69/omnireview/internal/store"
)

// buildFindings 把 ocr 的 comments 转成待入库的 finding 列表。
//
// 两件事在这里发生，都很重要：
//
//  1. **按指纹去重**。实测 OCR 会对同一个文件的同一个缺陷输出两条完全相同的
//     comment（一次 8 文件的审查里 16 个发现变成了 32 条）。不去重的话，
//     行内评论会在同一行说两遍，摘要把同一个问题统计两次，
//     而收敛判定又会把它们当成一条——数据库与实际报出的数量对不上。
//
//  2. **标记 is_new**。以同一任务上一次落库的指纹为基线，供第二期的收敛判定使用。
func buildFindings(taskID string, comments []ocr.Comment, prevFP map[string]struct{}) []store.Finding {
	out := make([]store.Finding, 0, len(comments))
	seen := make(map[string]int, len(comments)) // fingerprint -> out 下标

	for _, c := range comments {
		fp := ocr.Fingerprint(c)
		if idx, dup := seen[fp]; dup {
			// 重复项：保留信息更全的那条（建议代码更长通常意味着更完整）
			if len(c.SuggestionCode) > len(out[idx].SuggestionCode) {
				out[idx].SuggestionCode = c.SuggestionCode
				out[idx].Content = c.Content
			}
			if c.EndLine > out[idx].EndLine {
				out[idx].EndLine = c.EndLine
			}
			continue
		}
		_, seenBefore := prevFP[fp]
		seen[fp] = len(out)
		out = append(out, store.Finding{
			ID:             fmt.Sprintf("%s-%03d", taskID, len(out)),
			TaskID:         taskID,
			Path:           c.Path,
			StartLine:      c.StartLine,
			EndLine:        c.EndLine,
			Severity:       string(ocr.Normalize(ocr.Severity(c.Severity))),
			Category:       c.Category,
			Content:        c.Content,
			ExistingCode:   c.ExistingCode,
			SuggestionCode: c.SuggestionCode,
			Fingerprint:    fp,
			IsNew:          !seenBefore,
		})
	}
	return out
}
