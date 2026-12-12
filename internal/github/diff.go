package github

import (
	"strconv"
	"strings"
)

// CommentableLines 从 PR 文件的 patch 里算出「新文件侧」可评论的行号集合。
//
// 为什么必须算这一步：GitHub 的行级评论要求目标行落在本次 diff 的 hunk 内，
// 落在未变更行会直接 422。而 ocr 给的是**文件内绝对行号**（比如 23），
// 一条指向未改动行的发现会让整批 review 提交失败。
//
// 不做这层映射，就等于把 OCR 想解决的「行号漂移」问题，从模型搬到了网关。
func CommentableLines(files []PRFile) map[string]map[int]struct{} {
	out := make(map[string]map[int]struct{}, len(files))
	for _, f := range files {
		lines := parsePatchLines(f.Patch)
		if len(lines) > 0 {
			out[f.Filename] = lines
		}
	}
	return out
}

// parsePatchLines 解析 unified diff，返回新文件侧被 hunk 覆盖的行号。
//
// 规则：hunk 头 `@@ -a,b +c,d @@` 里的 c 是新侧起始行；随后
//   - ' ' 上下文行 → 计入且行号 +1
//   - '+' 新增行   → 计入且行号 +1
//   - '-' 删除行   → 不计入，行号不动
//   - '\' 结束标记 → 忽略
func parsePatchLines(patch string) map[int]struct{} {
	lines := make(map[int]struct{})
	if patch == "" {
		return lines
	}
	newLine := 0
	inHunk := false
	for _, raw := range strings.Split(patch, "\n") {
		if strings.HasPrefix(raw, "@@") {
			if start, ok := hunkNewStart(raw); ok {
				newLine = start
				inHunk = true
			} else {
				inHunk = false
			}
			continue
		}
		if !inHunk || raw == "" {
			continue
		}
		switch raw[0] {
		case ' ', '+':
			lines[newLine] = struct{}{}
			newLine++
		case '-':
			// 左侧行，新侧行号不动
		case '\\':
			// "\ No newline at end of file"
		default:
			// 无法识别的行，保守地停止本轮 hunk 的推进
			inHunk = false
		}
	}
	return lines
}

// hunkNewStart 从 `@@ -1,3 +4,5 @@ ctx` 里取出新侧起始行 4。
func hunkNewStart(hdr string) (int, bool) {
	plus := strings.Index(hdr, "+")
	if plus < 0 {
		return 0, false
	}
	rest := hdr[plus+1:]
	end := strings.IndexAny(rest, " ,")
	if end < 0 {
		end = len(rest)
	}
	numStr := rest[:end]
	if c := strings.Index(numStr, ","); c >= 0 {
		numStr = numStr[:c]
	}
	n, err := strconv.Atoi(numStr)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}
