// Command omnireview 是一个自托管的 AI 代码审查管理器。
//
// 单一镜像、两个进程：
//
//	omnireview serve    webhook 入口 + 面板 API + 面板页面
//	omnireview worker   取队列、跑 ocr、回写 PR 与通知
//
// 审查引擎是 Alibaba OpenCodeReview（ocr），本项目提供的是它缺的流程层：
// PR 语义、幂等、覆盖率暴露、严重度门禁、中断续跑、评论回写。
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/yunqilee69/omnireview/internal/api"
	"github.com/yunqilee69/omnireview/internal/config"
	"github.com/yunqilee69/omnireview/internal/dispatch"
	"github.com/yunqilee69/omnireview/internal/ocr"
	"github.com/yunqilee69/omnireview/internal/review"
	"github.com/yunqilee69/omnireview/internal/secret"
	"github.com/yunqilee69/omnireview/internal/store"
	"github.com/yunqilee69/omnireview/internal/webui"
	"github.com/yunqilee69/omnireview/internal/worker"
)

const version = "0.1.0"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	cmd := os.Args[1]
	args := os.Args[2:]

	switch cmd {
	case "serve":
		must(runServe(args))
	case "worker":
		must(runWorker(args))
	case "doctor":
		must(runDoctor(args))
	case "version", "-v", "--version":
		fmt.Println("omnireview", version)
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "未知子命令 %q\n\n", cmd)
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Print(`omnireview — 自托管 AI 代码审查管理器

用法:
  omnireview serve    [--config config.yaml]     启动 webhook 入口与管理面板
  omnireview worker   [--config config.yaml]     启动审查 worker
  omnireview doctor   [--config config.yaml]     环境自检（ocr / git / 凭据 / 端点）
  omnireview version

环境变量（覆盖配置文件）:
  OMNIREVIEW_ADDR                 监听地址，默认 127.0.0.1:7788
  OMNIREVIEW_DATA_DIR             数据目录，默认 data
  OMNIREVIEW_OCR_BIN              ocr 可执行文件，默认 ocr
  OMNIREVIEW_OCR_HOME             OCR_HOME，默认 data/ocr-home
  OMNIREVIEW_WEBHOOK_SECRET       GitHub webhook 验签密钥
  OMNIREVIEW_ADMIN_TOKEN          面板/API 访问令牌
  OMNIREVIEW_GITHUB_API_BASE      GitHub API 基址，GHE 时改这里
  OMNIREVIEW_MASTER_KEY           凭据加密主密钥（缺省自动生成到 data/master.key）
`)
}

func must(err error) {
	if err == nil {
		return
	}
	if err == context.Canceled {
		return
	}
	fmt.Fprintln(os.Stderr, "错误:", err)
	os.Exit(1)
}

func parseCommon(args []string) (config.Config, *slog.Logger, error) {
	fs := flag.NewFlagSet("omnireview", flag.ContinueOnError)
	cfgPath := fs.String("config", "config.yaml", "配置文件路径")
	logLevel := fs.String("log-level", "", "日志级别 debug|info|warn|error")
	if err := fs.Parse(args); err != nil {
		return config.Config{}, nil, err
	}
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return cfg, nil, err
	}
	if *logLevel != "" {
		cfg.Log.Level = *logLevel
	}
	if err := cfg.EnsureDirs(); err != nil {
		return cfg, nil, err
	}
	return cfg, newLogger(cfg.Log.Level), nil
}

func newLogger(level string) *slog.Logger {
	var lv slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lv = slog.LevelDebug
	case "warn":
		lv = slog.LevelWarn
	case "error":
		lv = slog.LevelError
	default:
		lv = slog.LevelInfo
	}
	return slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: lv}))
}

// build 组装各层依赖，serve 与 worker 共用。
func build(cfg config.Config, log *slog.Logger) (*store.Store, *secret.Box, error) {
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		return nil, nil, fmt.Errorf("打开数据库 %s: %w", cfg.DBPath, err)
	}
	key, err := secret.LoadOrCreateKey("", cfg.MasterKeyPath())
	if err != nil {
		st.Close()
		return nil, nil, fmt.Errorf("加载主密钥: %w", err)
	}
	box, err := secret.New(key)
	if err != nil {
		st.Close()
		return nil, nil, err
	}
	return st, box, nil
}

func runServe(args []string) error {
	cfg, log, err := parseCommon(args)
	if err != nil {
		return err
	}
	st, box, err := build(cfg, log)
	if err != nil {
		return err
	}
	defer st.Close()

	dsp := &dispatch.Dispatcher{Store: st, Box: box, Log: log,
		GitHubAPIBase: cfg.GitHub.APIBase}

	srv := &api.Server{
		Cfg: cfg, Store: st, Box: box, Log: log, Dsp: dsp,
		Svc: &review.Service{Store: st, Log: log},
		UI:  webui.Handler(),
	}

	httpSrv := &http.Server{
		Addr:              cfg.Server.Addr,
		Handler:           srv.Router(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// 看门狗：worker 被 SIGKILL 时任务会停在 running，只有常驻的 serve 能收拾
	jan := &api.Janitor{Store: st, Log: log,
		StaleAfter: cfg.Worker.StaleAfter, OfflineGrace: 3 * time.Minute}
	go jan.Run(ctx)

	go func() {
		log.Info("serve 启动", "addr", cfg.Server.Addr, "db", cfg.DBPath)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Error("监听失败", "err", err)
			stop()
		}
	}()

	<-ctx.Done()
	log.Info("正在关闭……")
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return httpSrv.Shutdown(shutCtx)
}

func runWorker(args []string) error {
	cfg, log, err := parseCommon(args)
	if err != nil {
		return err
	}
	st, box, err := build(cfg, log)
	if err != nil {
		return err
	}
	defer st.Close()

	engine := &review.Engine{
		Store:   st,
		Box:     box,
		Repos:   &ocr.RepoCache{Root: filepath.Join(cfg.DataDir, "repos")},
		OCRBin:  cfg.OCR.Bin,
		OCRHome: cfg.OCR.Home,
		Log:     log,
	}
	dsp := &dispatch.Dispatcher{Store: st, Box: box, Log: log,
		GitHubAPIBase: cfg.GitHub.APIBase}

	host, _ := os.Hostname()
	w := &worker.Worker{
		InstanceID: fmt.Sprintf("%s-%d", host, os.Getpid()),
		Store:      st, Engine: engine, Dispatcher: dsp, Log: log,
		PollInterval: cfg.Worker.PollInterval,
		StaleAfter:   cfg.Worker.StaleAfter,
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return w.Run(ctx)
}

// runDoctor 做环境自检。
//
// 这个子命令存在的理由：ocr 的失败信息（比如协议不对导致的 404）
// 表面上说「API key 无效」，实际原因常常是 OCR_LLM_PROTOCOL 没设。
// 先在部署时把这条链路验通，比在 PR 里看到「审查失败」再排查便宜得多。
func runDoctor(args []string) error {
	cfg, log, err := parseCommon(args)
	if err != nil {
		return err
	}
	fmt.Println("OmniReview doctor", version)
	fmt.Println("----------------------------------------")

	for _, bin := range []string{cfg.OCR.Bin, "git"} {
		path, err := lookPath(bin)
		if err != nil {
			fmt.Printf("✗ %-20s 未找到: %v\n", bin, err)
		} else {
			fmt.Printf("✓ %-20s %s\n", bin, path)
		}
	}
	fmt.Printf("✓ %-20s %s\n", "数据目录", cfg.DataDir)
	fmt.Printf("✓ %-20s %s\n", "OCR_HOME", cfg.OCR.Home)
	fmt.Printf("✓ %-20s %s\n", "数据库", cfg.DBPath)

	st, box, err := build(cfg, log)
	if err != nil {
		fmt.Printf("✗ 数据库不可用: %v\n", err)
		return nil
	}
	defer st.Close()
	fmt.Println("✓ 数据库已就绪（schema 已应用）")

	projs, _ := st.ListProjects(context.Background())
	profs, _ := st.ListLLMProfiles(context.Background())
	fmt.Printf("· 已登记项目 %d 个，LLM 配置 %d 份\n", len(projs), len(profs))

	if len(projs) == 0 || len(profs) == 0 {
		fmt.Println()
		fmt.Println("提示：先在面板里登记至少一个项目与一份 LLM 配置，worker 才有活可干。")
	}
	// 验证能解开已存凭据（主密钥错位会导致运行期全部失败）
	for _, p := range projs {
		if p.AccessTokenEnc == "" {
			continue
		}
		if _, err := box.Open(p.AccessTokenEnc); err != nil {
			fmt.Printf("✗ 项目 %s 的令牌无法解密：主密钥可能已更换\n", p.Name)
		}
	}
	fmt.Println()
	fmt.Println("如果审查报 404/provider 错误，优先检查 LLM profile 的 protocol 是否为 openai，")
	fmt.Println("以及 base_url 是否已包含 /v1（OCR 会自行拼接 /chat/completions）。")
	return nil
}

func lookPath(bin string) (string, error) {
	if filepath.IsAbs(bin) {
		if _, err := os.Stat(bin); err != nil {
			return "", err
		}
		return bin, nil
	}
	return exec.LookPath(bin)
}
