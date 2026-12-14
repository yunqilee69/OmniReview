package ocr

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

// Mode 对应 ocr review 的三种范围形态。
type Mode string

const (
	// ModeWorkspace 审工作区未提交改动（无 git 历史要求）
	ModeWorkspace Mode = "workspace"
	// ModeCommit 审单个提交相对其父提交
	ModeCommit Mode = "commit"
	// ModeRange 审 from..to（PR 场景必须传算好的 merge-base）
	ModeRange Mode = "range"
)

// LLM 是 ocr 需要的端点参数。
//
// 走环境变量而不是 ~/.opencodereview/config.json：
// 一次 `ocr config set` 是全局的，多个项目想用不同模型就串味了；
// 而 OCR_LLM_* 是每次调用独立的。
type LLM struct {
	BaseURL  string
	Token    string
	Model    string
	Protocol string // openai | anthropic
}

// Spec 描述一次 ocr 调用。
type Spec struct {
	RepoDir string
	Mode    Mode
	From    string // ModeRange
	To      string // ModeRange
	Commit  string // ModeCommit
	Resume  string // 上次中断的 session id

	Effort          string // low | medium | high
	Concurrency     int
	TimeoutMin      int
	MaxTokensBudget int
	RulePath        string
	Exclude         string
	// Background 是需求/业务背景，作为额外的审查依据传给模型。
	// 比让模型自己从 diff 猜「这个改动想干什么」准得多。
	Background string

	// OutputPath 是 --output 的落点，由调用方指定且必须确定性。
	// 留空才退回临时文件：serve 重启后要靠这个路径把「已经跑完但没人收」的结果读回来，
	// 随机文件名等于把现场弄丢。
	OutputPath string
	// OnStart 在子进程起来、还没 Wait 时回调，用来把 pid 落库。
	// 必须在 Wait 之前写：进程随后就崩了，至少还看得出「启动过」。
	OnStart func(pid int)
}

// Runner 执行 ocr 二进制。
type Runner struct {
	Bin  string
	Home string // OCR_HOME：配置与会话落这里
	LLM  LLM
}

// Outcome 是一次执行的全部可观测量。
type Outcome struct {
	Result   *Result
	ExitCode int
	Stderr   string
	// Canceled 表示是**我们**主动终止的（用户点了中断或超了上下文）。
	// 这个位必须自己记：ocr 会把中断报成 status=failed，无从分辨。
	Canceled bool
	Duration time.Duration
}

// ErrNoOutput 表示 ocr 没有产出结果文件。
var ErrNoOutput = errors.New("ocr 未产出结果文件")

// maxStderr 限制保留的 stderr 长度，避免刷爆数据库。
const maxStderr = 16 << 10

// BuildArgs 是纯函数，方便单测覆盖参数拼装。
func BuildArgs(s Spec, outputPath string) []string {
	args := []string{"review"}
	switch s.Mode {
	case ModeCommit:
		args = append(args, "--commit", s.Commit)
	case ModeRange:
		// 分支名会走 merge-base 模式，裸 SHA 就是两点 diff。
		// 调用方必须自己算好 merge-base 再传进来。
		args = append(args, "--from", s.From, "--to", s.To)
	default:
		// workspace 模式不加范围参数
	}
	args = append(args,
		"--format", "json",
		"--audience", "agent", // 不往 stdout 混进度行
		"--output", outputPath,
	)
	if s.Effort != "" {
		args = append(args, "--effort", s.Effort)
	}
	if s.Concurrency > 0 {
		args = append(args, "--concurrency", strconv.Itoa(s.Concurrency))
	}
	if s.TimeoutMin > 0 {
		args = append(args, "--timeout", strconv.Itoa(s.TimeoutMin))
	}
	if s.MaxTokensBudget > 0 {
		args = append(args, "--max-tokens-budget", strconv.Itoa(s.MaxTokensBudget))
	}
	if s.RulePath != "" {
		args = append(args, "--rule", s.RulePath)
	}
	if s.Exclude != "" {
		args = append(args, "--exclude", s.Exclude)
	}
	if s.Background != "" {
		args = append(args, "--background", s.Background)
	}
	if s.Resume != "" {
		args = append(args, "--resume", s.Resume)
	}
	return args
}

// Run 执行一次审查。
//
// 返回的 error 只表示「基础设施层面出问题了」（找不到二进制、结果文件不存在）；
// 审查本身的成功失败看 Outcome.Result.Status。
func (r *Runner) Run(ctx context.Context, s Spec) (*Outcome, error) {
	if r.Bin == "" {
		return nil, errors.New("未配置 ocr 可执行文件路径")
	}
	outPath := s.OutputPath
	if outPath == "" {
		// 只有手工调试会走到这里：生产路径必须由调用方给定。
		outPath = tempOutputPath()
		defer os.Remove(outPath)
	}

	args := BuildArgs(s, outPath)
	cmd := exec.CommandContext(ctx, r.Bin, args...)
	cmd.Dir = s.RepoDir
	cmd.Env = r.env()

	// 独立进程组：终端 Ctrl-C、容器给整个进程组发 SIGTERM 时不能连带打死 ocr。
	// 「面板重启、子进程继续跑」这条前提就靠它成立。
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	// 中断语义的关键：Go 的 exec.CommandContext 默认用 SIGKILL 杀子进程，
	// 而我们恰恰需要 ocr 走它自己的收尾流程——把已得结果落盘、把 session 写进
	// ~/.opencodereview/sessions/，这样才能 --resume 续跑。
	// 所以先发 SIGTERM 给它 15 秒收尾；WaitDelay 到期后 Go 才会补 SIGKILL，
	// 同时保证我们不会因为还持有管道而挂死。
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		return cmd.Process.Signal(syscall.SIGTERM)
	}
	cmd.WaitDelay = 15 * time.Second

	// 目录得自己建：调用方给的是 data/ocr-out/<task>.json 这种路径，
	// 首次运行时目录并不存在，不建就直接 os.Create 失败。
	if dir := filepath.Dir(outPath); dir != "" && dir != "." {
		if merr := os.MkdirAll(dir, 0o755); merr != nil {
			return nil, merr
		}
	}

	// stdout/stderr 必须落文件，不能是 bytes.Buffer / 自定义 writer：
	// 非 *os.File 的 writer 会让 os/exec 建一对 OS 管道并起拷贝 goroutine，
	// 父进程一退出读端就没了——管道缓冲（64KB）一满，子进程就卡死或死在 EPIPE 上。
	// 这正是「重启面板不能打断正在跑的审查」要挡掉的第一件事。
	stdoutPath, stderrPath := outPath+".stdout", outPath+".stderr"
	stdoutF, ferr := os.Create(stdoutPath)
	if ferr != nil {
		return nil, ferr
	}
	defer stdoutF.Close()
	stderrF, ferr := os.Create(stderrPath)
	if ferr != nil {
		return nil, ferr
	}
	defer stderrF.Close()
	cmd.Stdout = stdoutF
	cmd.Stderr = stderrF

	start := time.Now()
	if serr := cmd.Start(); serr != nil {
		return nil, serr
	}
	if s.OnStart != nil {
		s.OnStart(cmd.Process.Pid)
	}
	runErr := cmd.Wait()
	dur := time.Since(start)

	out := &Outcome{
		Duration: dur,
		Stderr:   readCapped(stderrPath, maxStderr),
		Canceled: ctx.Err() != nil,
	}
	if cmd.ProcessState != nil {
		out.ExitCode = cmd.ProcessState.ExitCode()
	}

	// 中断时 ocr 仍会把已得结果落盘（实测），所以先尝试读文件。
	raw, readErr := os.ReadFile(outPath)
	if readErr == nil {
		if res, perr := ParseResult(raw); perr == nil {
			out.Result = res
		} else {
			out.Stderr += "\n解析结果失败: " + perr.Error()
		}
	}

	if out.Result == nil {
		if runErr != nil {
			return out, fmt.Errorf("ocr 执行失败: %w; stderr=%s", runErr, clip(out.Stderr, 2000))
		}
		return out, ErrNoOutput
	}
	if runErr != nil && !out.Canceled {
		// 有结果但退出码非 0：交给上层按 Result.Status 判定，这里只补一条日志
		out.Stderr += "\n退出码非 0: " + runErr.Error()
	}
	return out, nil
}

// env 构造子进程环境。
//
// **白名单，不是黑名单**：worker 进程持有 GitHub token 与主密钥，绝不能因为
// `cmd.Env = os.Environ()` 而把它们透给一个即将把代码发给 LLM 的子进程。
func (r *Runner) env() []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"TZ=" + envOr("TZ", "Asia/Shanghai"),
		// 禁止任何交互式提示
		"CI=true",
	}
	if r.Home != "" {
		env = append(env, "OCR_HOME="+r.Home)
	}
	if r.LLM.BaseURL != "" {
		env = append(env, "OCR_LLM_URL="+r.LLM.BaseURL)
	}
	if r.LLM.Token != "" {
		env = append(env, "OCR_LLM_TOKEN="+r.LLM.Token)
	}
	if r.LLM.Model != "" {
		env = append(env, "OCR_LLM_MODEL="+r.LLM.Model)
	}
	// 默认协议不是 openai —— 实测不设 OCR_LLM_PROTOCOL 会打 /v1/messages 拿到 404。
	if r.LLM.Protocol != "" {
		env = append(env, "OCR_LLM_PROTOCOL="+r.LLM.Protocol)
	}
	return env
}

func tempOutputPath() string {
	return fmt.Sprintf("%s/omnireview-ocr-%d.json", os.TempDir(), time.Now().UnixNano())
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// readCapped 只读前 max 字节：stderr 里噪声极多，
// 全量塞进数据库没有排障价值，只会把库撑大。
func readCapped(path string, max int) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	if len(b) > max {
		b = b[:max]
	}
	return string(b)
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "...(截断)"
}
