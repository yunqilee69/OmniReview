package review

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yunqilee69/omnireview/internal/store"
)

func TestResolveThinking(t *testing.T) {
	prof := &store.LLMProfile{
		Name:            "m",
		ThinkingOptions: `[{"label":"关闭","extra_body":{"reasoning_effort":"none"}},{"label":"高","extra_body":{"reasoning_effort":"high"}}]`,
		DefaultThinking: "关闭",
	}
	// 显式选择
	got, err := resolveThinking(prof, "高")
	if err != nil || got["reasoning_effort"] != "high" {
		t.Fatalf("got=%v err=%v", got, err)
	}
	// 未选择 → 用默认档位
	got, err = resolveThinking(prof, "")
	if err != nil || got["reasoning_effort"] != "none" {
		t.Fatalf("默认档位应用「关闭」，got=%v err=%v", got, err)
	}
	// 选了不存在的档位 → 明确报错，而不是静默用默认
	if _, err := resolveThinking(prof, "中"); err == nil {
		t.Fatal("不存在的档位应报错")
	}
	// 模型没配档位 → 不加 extra_body
	empty := &store.LLMProfile{Name: "x", ThinkingOptions: "[]"}
	if got, err := resolveThinking(empty, "高"); err != nil || got != nil {
		t.Fatalf("无档位配置时应返回 nil，got=%v err=%v", got, err)
	}
}

func TestComposeRulesFromRuleLibrary(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	st.UpsertRuleSet(ctx, &store.RuleSet{ID: "r1", Name: "java", PathGlob: "**/*.java",
		Content: "- 禁止拼 SQL", MergeSystemRule: true, Enabled: true})
	st.UpsertRuleSet(ctx, &store.RuleSet{ID: "r2", Name: "off", PathGlob: "**/*.go",
		Content: "- 停用的规则", MergeSystemRule: true, Enabled: false})

	e := &Engine{Store: st, Log: testLogger()}
	proj := &store.Project{ID: "p", RuleSetIDs: `["r1","r2","missing"]`}
	path, cleanup, cerr := e.composeRules(ctx, proj)
	defer cleanup()
	if cerr != nil {
		t.Fatal(cerr)
	}
	b, _ := readFile(path)
	if !strings.Contains(b, "**/*.java") || !strings.Contains(b, "禁止拼 SQL") {
		t.Fatalf("合成的 rule.json 缺内容:\n%s", b)
	}
	// 停用的、以及引用了但已删除的规则都应被跳过，且不能让任务失败
	if strings.Contains(b, "停用的规则") {
		t.Fatal("停用的规则不应进入 rule.json")
	}
	if strings.Contains(b, "**/*.go") {
		t.Fatal("停用规则的作用范围也不应出现")
	}
}

func TestComposeRulesEmptyMeansInherit(t *testing.T) {
	st, _ := store.Open(filepath.Join(t.TempDir(), "t.db"))
	defer st.Close()
	e := &Engine{Store: st, Log: testLogger()}
	path, cleanup, err := e.composeRules(context.Background(), &store.Project{ID: "p"})
	defer cleanup()
	if err != nil || path != "" {
		t.Fatalf("没选规则库应返回空路径（交给仓库 .opencodereview/rule.json），got=%q err=%v", path, err)
	}
}
