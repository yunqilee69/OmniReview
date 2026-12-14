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

func TestComposeRulesFromProject(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	if err := st.UpsertProject(ctx, &store.Project{
		ID: "p", Name: "p", RepoURL: "u", RepoFullName: "o/r", Enabled: true,
		DispatchJSON: "[]",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertProjectRule(ctx, &store.ProjectRule{
		ProjectID: "p", Name: "java", PathGlob: "**/*.java",
		Content: "- 禁止拼 SQL", MergeSystemRule: true, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertProjectRule(ctx, &store.ProjectRule{
		ProjectID: "p", Name: "off", PathGlob: "**/*.go",
		Content: "- 停用的规则", MergeSystemRule: true, Enabled: false,
	}); err != nil {
		t.Fatal(err)
	}
	// 另一个项目的规则不能混进来
	if err := st.UpsertProject(ctx, &store.Project{
		ID: "other", Name: "other", RepoURL: "u2", RepoFullName: "o/r2", Enabled: true,
		DispatchJSON: "[]",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertProjectRule(ctx, &store.ProjectRule{
		ProjectID: "other", Name: "py", PathGlob: "**/*.py",
		Content: "- 别人的规则", MergeSystemRule: true, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	e := &Engine{Store: st, Log: testLogger()}
	path, cleanup, cerr := e.composeRules(ctx, &store.Project{ID: "p"})
	defer cleanup()
	if cerr != nil {
		t.Fatal(cerr)
	}
	b, _ := readFile(path)
	if !strings.Contains(b, "**/*.java") || !strings.Contains(b, "禁止拼 SQL") {
		t.Fatalf("合成的 rule.json 缺内容:\n%s", b)
	}
	if strings.Contains(b, "停用的规则") || strings.Contains(b, "**/*.go") {
		t.Fatal("停用的规则不应进入 rule.json")
	}
	if strings.Contains(b, "别人的规则") {
		t.Fatal("不能把别的项目的规则合成进来")
	}
}

func TestComposeRulesEmptyMeansInherit(t *testing.T) {
	st, _ := store.Open(filepath.Join(t.TempDir(), "t.db"))
	defer st.Close()
	e := &Engine{Store: st, Log: testLogger()}
	path, cleanup, err := e.composeRules(context.Background(), &store.Project{ID: "p"})
	defer cleanup()
	if err != nil || path != "" {
		t.Fatalf("项目没有启用的规则时应返回空路径（交给仓库 .opencodereview/rule.json），got=%q err=%v", path, err)
	}
}
