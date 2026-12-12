package ocr

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// RuleFile 是 .opencodereview/rule.json 的结构。
//
// 从 ocr 官方仓库的 .opencodereview/rule.json 反推确认，并用
// `ocr rules check --rule` 实测过两种 merge 语义。
type RuleFile struct {
	Rules []RuleEntry `json:"rules"`
}

type RuleEntry struct {
	// Path 是 glob，**相对仓库根**，例如 **/*.java 或 internal/llm/*.go
	Path string `json:"path"`
	// Rule 是 Markdown 形式的审查条目，会直接拼到 Review Checklist 里
	Rule string `json:"rule"`
	// MergeSystemRule 决定与内置规则的关系：
	//   true  → 内置规则包在 "## System-Specific Rules (Mandatory)" 下，再接自定义
	//   false → 整段替换内置规则
	// 置 nil 时按 false 处理（即替换），所以下面的加载逻辑会显式归一成 true/false。
	MergeSystemRule *bool `json:"merge_system_rule"`
}

// MergesSystem 返回归一后的合并开关。缺省视为 true：
// 替换掉 70 份内置规则里积累的检查项，几乎总是得不偿失的意外。
func (r RuleEntry) MergesSystem() bool {
	if r.MergeSystemRule == nil {
		return true
	}
	return *r.MergeSystemRule
}

// NormalizeRuleJSON 校验并规范化用户填写的规则 JSON。
//
// 存在的理由：ocr 对「JSON 语法错误」会报错，但对「字段名写错 / 结构不对」
// 是**静默忽略**——规则会无声退回内置，用户以为生效了，其实什么也没加。
// 所以必须在保存前自己把关。
func NormalizeRuleJSON(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	var probe any
	if err := json.Unmarshal([]byte(raw), &probe); err != nil {
		return "", fmt.Errorf("不是合法 JSON：%w", err)
	}
	var rf RuleFile
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rf); err != nil {
		return "", fmt.Errorf("结构不符合 rule.json 格式（顶层只能是 rules 数组，条目只能含 "+
			"path / rule / merge_system_rule）：%w", err)
	}
	if len(rf.Rules) == 0 {
		return "", errors.New("rules 是空数组：这样等于没有任何自定义规则")
	}
	for i := range rf.Rules {
		e := &rf.Rules[i]
		e.Path = strings.TrimSpace(e.Path)
		if e.Path == "" {
			return "", fmt.Errorf("第 %d 条规则缺少 path（glob，例如 **/*.java）", i+1)
		}
		if strings.TrimSpace(e.Rule) == "" {
			return "", fmt.Errorf("第 %d 条规则（%s）的 rule 内容为空", i+1, e.Path)
		}
		// 显式落成 true/false，避免下游再猜
		merged := e.MergesSystem()
		e.MergeSystemRule = &merged
	}
	out, err := json.MarshalIndent(rf, "", "  ")
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// RuleSummary 用于面板展示「你配了几条、覆盖哪些路径」。
type RuleSummary struct {
	Count           int      `json:"count"`
	Paths           []string `json:"paths"`
	ReplacesBuiltin bool     `json:"replaces_builtin"`
}

func SummarizeRules(raw string) RuleSummary {
	var rf RuleFile
	if err := json.Unmarshal([]byte(raw), &rf); err != nil {
		return RuleSummary{}
	}
	s := RuleSummary{Count: len(rf.Rules)}
	for _, e := range rf.Rules {
		s.Paths = append(s.Paths, e.Path)
		if !e.MergesSystem() {
			s.ReplacesBuiltin = true
		}
	}
	return s
}
