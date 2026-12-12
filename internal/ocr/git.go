package ocr

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// RepoCache 维护本地仓库镜像，供 ocr 读取 git 历史。
//
// 复用而不是每次 clone：ocr 的 review 模式需要 base/head 两个 ref 都存在，
// 每次全量 clone 在大仓上比审查本身还慢。
type RepoCache struct {
	Root string // 例如 data/repos
}

// Dir 返回某个远端对应的本地目录（按 URL 哈希，避免路径穿越与长度问题）。
func (c *RepoCache) Dir(repoURL string) string {
	sum := sha1.Sum([]byte(repoURL))
	return filepath.Join(c.Root, hex.EncodeToString(sum[:8]))
}

// Credential 是注入 git 的访问凭据。
//
// 它只用于 HTTPS；SSH 场景用 GIT_SSH_COMMAND 或部署密钥，不走这里。
type Credential struct {
	Username string // 默认 "x-access-token"
	Token    string
}

// normalizeRepoURL 把本地绝对路径改写成 file:// URL。
//
// 原因：`git clone --filter=blob:none /path/to/repo` 会告警
// "`--filter` is ignored in local clones; use file:// instead"，于是「只取需要的
// blob」变成「全量取」，大仓上会慢一个量级。加 file:// 前缀即可让它走正常的传输路径。
func normalizeRepoURL(url string) string {
	if strings.HasPrefix(url, "file://") || strings.Contains(url, "://") {
		return url
	}
	// scp 风格 git@host:path 不是本地路径
	if strings.Contains(url, "@") && strings.Contains(url, ":") {
		return url
	}
	if strings.HasPrefix(url, "/") || strings.HasPrefix(url, "./") || strings.HasPrefix(url, "../") {
		return "file://" + url
	}
	return url
}

// Ensure 保证本地存在可用的仓库目录并完成一次 fetch。
//
// 凭据通过 GIT_CONFIG_* 环境变量注入，**不进 argv**——否则 token 会出现在
// `ps`/`/proc/<pid>/cmdline` 里对同机所有用户可见。
func (c *RepoCache) Ensure(ctx context.Context, repoURL string, cred Credential, refs ...string) (string, error) {
	dir := c.Dir(repoURL)
	cloneURL := normalizeRepoURL(repoURL)
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		if err := os.MkdirAll(c.Root, 0o755); err != nil {
			return "", err
		}
		if _, err := runGit(ctx, "", cred, nil, "clone", "--filter=blob:none", "--no-checkout", "--quiet", cloneURL, dir); err != nil {
			return "", fmt.Errorf("clone %s: %w", repoURL, err)
		}
	} else {
		if _, err := runGit(ctx, dir, cred, nil, "remote", "set-url", "origin", cloneURL); err != nil {
			return "", err
		}
	}
	if len(refs) > 0 {
		args := append([]string{"fetch", "--no-tags", "--quiet", "origin"}, refs...)
		if _, err := runGit(ctx, dir, cred, nil, args...); err != nil {
			return "", fmt.Errorf("fetch %v: %w", refs, err)
		}
	}
	return dir, nil
}

// ListRemoteBranches 列出远端分支名（不含 refs/heads/ 前缀）。
//
// 用 ls-remote 而不是读本地仓库：面板里选分支时可能还没 clone 过，
// 也可能远端刚多了新分支。走 ls-remote 不产生本地副作用。
func ListRemoteBranches(ctx context.Context, repoURL string, cred Credential) ([]string, error) {
	out, err := runGit(ctx, "", cred, nil, "ls-remote", "--heads", "--refs", normalizeRepoURL(repoURL))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		names = append(names, strings.TrimPrefix(fields[1], "refs/heads/"))
	}
	sort.Strings(names)
	return names, nil
}

// Resolve 把 ref 解析成完整 SHA。
func Resolve(ctx context.Context, dir, ref string) (string, error) {
	out, err := runGit(ctx, dir, Credential{}, nil, "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("rev-parse %s: %w", ref, err)
	}
	return strings.TrimSpace(out), nil
}

// MergeBase 计算两个提交的公共祖先。
//
// **这是 PR 审查最容易搞错的一步。** `ocr review --from X --to Y` 传分支名时会走
// merge-base 模式，但传裸 SHA 就是两点 diff。如果直接把 PR 的 base_sha 传进去，
// base 分支上别人的提交会被当成「本 PR 引入的改动」一起审——既烧 token 又报假问题。
// 所以范围必须我们自己在网关侧显式算成 merge-base(base, head)..head。
func MergeBase(ctx context.Context, dir, base, head string) (string, error) {
	out, err := runGit(ctx, dir, Credential{}, nil, "merge-base", base, head)
	if err != nil {
		return "", fmt.Errorf("merge-base %s %s: %w", base, head, err)
	}
	return strings.TrimSpace(out), nil
}

// DiffStat 快速判断一个范围里有没有可审的改动，用于在起 ocr 之前短路。
func DiffStat(ctx context.Context, dir, from, to string) (files int, err error) {
	out, err := runGit(ctx, dir, Credential{}, nil, "diff", "--name-only", from, to)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n, nil
}

func runGit(ctx context.Context, dir string, cred Credential, extraEnv []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"GIT_TERMINAL_PROMPT=0",
		"HOME=" + os.Getenv("HOME"),
	}

	// 通过 GIT_CONFIG_* 环境变量注入 git 配置：**不进 argv**，
	// 否则 token 会出现在 `ps` / `/proc/<pid>/cmdline` 里对同机所有用户可见。
	var cfgKeys, cfgVals []string

	// safe.directory：内网裸仓库常以 bind mount 挂进容器，属主是宿主的 uid，
	// 而进程跑在 10001 —— git 会直接拒绝操作（detected dubious ownership）。
	// 容器是一次性的、只读仓库，放行整个目录树是这里最实际的做法。
	cfgKeys = append(cfgKeys, "safe.directory")
	cfgVals = append(cfgVals, "*")

	if cred.Token != "" {
		user := cred.Username
		if user == "" {
			user = "x-access-token"
		}
		basic := base64.StdEncoding.EncodeToString([]byte(user + ":" + cred.Token))
		cfgKeys = append(cfgKeys, "http.extraheader")
		cfgVals = append(cfgVals, "Authorization: Basic "+basic)
	}

	env = append(env, "GIT_CONFIG_COUNT="+strconv.Itoa(len(cfgKeys)))
	for i := range cfgKeys {
		env = append(env,
			"GIT_CONFIG_KEY_"+strconv.Itoa(i)+"="+cfgKeys[i],
			"GIT_CONFIG_VALUE_"+strconv.Itoa(i)+"="+cfgVals[i],
		)
	}
	env = append(env, extraEnv...)
	cmd.Env = env

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), redact(msg, cred.Token))
	}
	return stdout.String(), nil
}

// redact 从错误文本里抹掉凭据，避免 token 落进日志或数据库。
func redact(s, token string) string {
	if token == "" {
		return s
	}
	return strings.ReplaceAll(s, token, "***")
}
