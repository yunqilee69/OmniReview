package review

import (
	"fmt"
	"os"
	"strings"

	"github.com/yunqilee69/omnireview/internal/ocr"
	"github.com/yunqilee69/omnireview/internal/store"
)

// materializeRules 把面板里配的项目规则落成临时文件，返回 --rule 需要的路径。
//
// 为什么必须落文件：ocr 的 rule.json 只有「路径」一种入口，没有 stdin 或 env。
// 而面板配的东西在数据库里，worker 又是容器里的另一个进程——只能先写临时文件。
//
// 返回空字符串表示「不用 --rule」，此时 ocr 会自动去仓库里找
// <repo>/.opencodereview/rule.json 与 ~/.opencodereview/rule.json。
// 这个区分很重要：**一旦传了 --rule，仓库内的 rule.json 就不再生效**（实测优先级
// Custom > Project > Global > Built-in），所以只能在真的配了规则时才传。
func materializeRules(proj *store.Project) (path string, cleanup func(), err error) {
	raw := strings.TrimSpace(proj.RulesJSON)
	if raw == "" {
		// 回落到「显式路径」这个历史字段；再空就交给仓库自己管
		return proj.RulePath, func() {}, nil
	}
	// 保存时已校验过，但库里可能被别的途径写坏，这里再兜一次
	if _, verr := ocr.NormalizeRuleJSON(raw); verr != nil {
		return "", nil, fmt.Errorf("项目规则无效：%w", verr)
	}
	f, ferr := os.CreateTemp("", "omnireview-rule-*.json")
	if ferr != nil {
		return "", nil, ferr
	}
	if _, werr := f.WriteString(raw); werr != nil {
		f.Close()
		os.Remove(f.Name())
		return "", nil, werr
	}
	f.Close()
	return f.Name(), func() { os.Remove(f.Name()) }, nil
}
