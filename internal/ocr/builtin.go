package ocr

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// BuiltinRule 是一条内置规则的展示形态。
//
// ocr 没有「列出全部规则」的命令，但 `ocr rules check <file>` 会打印
// 该文件命中的 Pattern 和规则正文。所以用一组代表性文件名把整张表枚举出来：
// 纯本地调用、不烧 token，结果缓存在内存里。
type BuiltinRule struct {
	Pattern string `json:"pattern"`
	// Sample 是探测用的文件名，方便用户理解这条规则什么时候生效
	Sample  string `json:"sample"`
	Content string `json:"content"`
}

// builtinSamples 覆盖 ocr 内置的 70 份语言规则文档。
// 顺序即展示顺序（粗分：语言 → 配置/构建 → 基础设施）。
var builtinSamples = []string{
	"a.py", "a.pyi", "a.go", "A.java", "a.kt", "a.scala", "a.rs", "a.rb", "a.php",
	"a.c", "a.h", "a.cpp", "a.cs", "a.swift", "a.m", "a.mm", "a.ml", "a.fs",
	"a.hs", "a.clj", "a.elm", "a.erl", "a.ex", "a.nim", "a.zig", "a.jl", "a.r",
	"a.lua", "a.pl", "a.dart", "a.ets", "a.astro", "a.vue", "a.svelte",
	"a.ts", "a.tsx", "a.js", "a.jsx", "a.mjs",
	"a.sql", "XMapper.xml", "pom.xml", "build.gradle", "build.gradle.kts",
	"gradle.properties", "Cargo.toml", "go.mod", "package.json", "composer.json",
	"a.json", "a.json5", "a.yaml", "a.toml", "a.properties", "a.proto", "a.thrift",
	"a.graphql", "a.prisma", "a.tf", "a.bicep", "a.capnp", "a.jsonnet", "a.dhall",
	"a.nix", "BUILD.bazel", "a.rego", "a.move", "Move.toml", "a.sol", "a.vy",
	"a.v", "a.vhd", "a.glsl", "a.cu", "a.m", "a.po", "a.pot",
	"a.ps1", "a.sh", "a.nu", "a.jinja", "a.erb", "a.hbs", "a.pug", "a.ejs",
	".github/workflows/ci.yml", ".github/dependabot.yml", "Dockerfile", "a.txt",
}

type builtinCache struct {
	mu    sync.Mutex
	at    time.Time
	rules []BuiltinRule
}

var builtins builtinCache

// ListBuiltin 返回内置规则表（带缓存）。ttl<=0 时缓存 10 分钟。
func ListBuiltin(ctx context.Context, bin, home string, ttl time.Duration, force bool) ([]BuiltinRule, error) {
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	builtins.mu.Lock()
	defer builtins.mu.Unlock()
	if !force && len(builtins.rules) > 0 && time.Since(builtins.at) < ttl {
		return builtins.rules, nil
	}
	if bin == "" {
		bin = "ocr"
	}

	// rules check 需要一个存在的目录做相对基准；这里用临时目录就行，
	// 因为内置规则的匹配只看文件名字本身。
	dir, err := os.MkdirTemp("", "omnireview-builtin-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)

	seen := map[string]bool{}
	var out []BuiltinRule
	for _, name := range builtinSamples {
		full := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(full), 0o755)
		os.WriteFile(full, nil, 0o644)

		cmd := exec.CommandContext(ctx, bin, "rules", "check", "--repo", dir, name)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}
		raw, cerr := cmd.CombinedOutput()
		if cerr != nil {
			continue
		}
		pattern, content := parseRulesCheck(string(raw))
		if pattern == "" || seen[pattern] {
			continue
		}
		seen[pattern] = true
		out = append(out, BuiltinRule{Pattern: pattern, Sample: name, Content: content})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Pattern < out[j].Pattern })
	if len(out) > 0 {
		builtins.rules = out
		builtins.at = time.Now()
	}
	return out, nil
}

// parseRulesCheck 解析 `ocr rules check` 的文本输出。
func parseRulesCheck(s string) (pattern, content string) {
	lines := strings.Split(s, "\n")
	var body []string
	inBody := false
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if !inBody {
			if strings.HasPrefix(t, "Pattern:") {
				pattern = strings.TrimSpace(strings.TrimPrefix(t, "Pattern:"))
			}
			// 规则正文从分隔线之后开始
			if strings.HasPrefix(t, "────") {
				inBody = true
			}
			continue
		}
		body = append(body, line)
	}
	content = strings.TrimSpace(strings.Join(body, "\n"))
	return pattern, content
}
