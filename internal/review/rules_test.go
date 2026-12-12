package review

import (
	"os"
	"strings"
	"testing"

	"github.com/yunqilee69/omnireview/internal/store"
)

func TestMaterializeRulesWritesTempFile(t *testing.T) {
	proj := &store.Project{RulesJSON: `{"rules":[{"path":"**/*.java","rule":"- 禁止 X"}]}`}
	path, cleanup, err := materializeRules(proj)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if path == "" {
		t.Fatal("配了规则就应给出 --rule 路径")
	}
	b, rerr := os.ReadFile(path)
	if rerr != nil || !strings.Contains(string(b), "禁止 X") {
		t.Fatalf("临时文件内容不对: %s err=%v", b, rerr)
	}
	cleanup()
	if _, serr := os.Stat(path); !os.IsNotExist(serr) {
		t.Fatal("cleanup 应删除临时文件")
	}
}

func TestMaterializeRulesEmptyFallsBackToRepo(t *testing.T) {
	// 空 = 不传 --rule，让 ocr 自己去仓库里找 .opencodereview/rule.json。
	// 一旦误传了空文件，ocr 会认为「显式指定了规则」而忽略仓库那份。
	proj := &store.Project{RulesJSON: ""}
	path, cleanup, err := materializeRules(proj)
	defer cleanup()
	if err != nil || path != "" {
		t.Fatalf("空规则应返回空路径，得到 %q err=%v", path, err)
	}

	// 历史字段 rule_path 仍要能用
	proj2 := &store.Project{RulePath: "/etc/my-rule.json"}
	p2, c2, _ := materializeRules(proj2)
	defer c2()
	if p2 != "/etc/my-rule.json" {
		t.Fatalf("rule_path 应透传，得到 %q", p2)
	}
}

func TestMaterializeRulesRejectsCorruptJSON(t *testing.T) {
	proj := &store.Project{RulesJSON: `{"rules":"错了"}`}
	if _, _, err := materializeRules(proj); err == nil {
		t.Fatal("库里被写坏时应报错，而不是把坏文件喂给 ocr")
	}
}
