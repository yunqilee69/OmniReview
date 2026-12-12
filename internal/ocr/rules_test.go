package ocr

import "testing"

func TestNormalizeRuleJSONRejectsSilentFailureShapes(t *testing.T) {
	// 这几种写法 ocr **不会报错、只会静默忽略**（规则无声退回内置）。
	// 必须在保存前拦住，否则用户以为规则生效了。
	bad := []struct{ name, in string }{
		{"未知顶层键", `{"path_rule_map":{"**/*.java":"x"}}`},
		{"没有 rules 数组", `{"**/*.java":"x"}`},
		{"rules 是空数组", `{"rules":[]}`},
		{"条目缺 path", `{"rules":[{"rule":"x"}]}`},
		{"条目缺 rule", `{"rules":[{"path":"**/*.java"}]}`},
		{"未知字段", `{"rules":[{"path":"a","rule":"b","content":"c"}]}`},
		{"语法错误", `{not json`},
	}
	for _, c := range bad {
		if _, err := NormalizeRuleJSON(c.in); err == nil {
			t.Fatalf("%s 应当被拒绝：%s", c.name, c.in)
		}
	}
}

func TestNormalizeRuleJSONFillsMergeDefault(t *testing.T) {
	out, err := NormalizeRuleJSON(`{"rules":[{"path":"**/*.java","rule":"- 禁止 X"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	// 缺省必须显式落成 true：替换掉 70 份内置规则几乎总是意外
	if !contains(out, `"merge_system_rule": true`) {
		t.Fatalf("缺省 merge_system_rule 应落成 true，实际:\n%s", out)
	}
	if s := SummarizeRules(out); s.ReplacesBuiltin {
		t.Fatal("默认不应标记为替换内置")
	}
}

func TestNormalizeRuleJSONKeepsExplicitFalse(t *testing.T) {
	out, err := NormalizeRuleJSON(`{"rules":[{"path":"**/*.java","rule":"- 只查 X","merge_system_rule":false}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if s := SummarizeRules(out); !s.ReplacesBuiltin {
		t.Fatal("显式 false 应被识别为替换内置")
	}
}

func TestNormalizeRuleJSONEmptyMeansInherit(t *testing.T) {
	out, err := NormalizeRuleJSON("   ")
	if err != nil || out != "" {
		t.Fatalf("空输入应返回空串（表示沿用仓库规则），得到 %q err=%v", out, err)
	}
}

func TestSummarizeRules(t *testing.T) {
	raw, _ := NormalizeRuleJSON(`{"rules":[
		{"path":"**/*.java","rule":"a"},
		{"path":"**/*.py","rule":"b"}]}`)
	s := SummarizeRules(raw)
	if s.Count != 2 || len(s.Paths) != 2 {
		t.Fatalf("summary = %+v", s)
	}
}
