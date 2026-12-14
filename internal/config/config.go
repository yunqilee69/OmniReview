// Package config 管理启动层配置。
//
// 分两层：启动层（这里，从文件/环境变量读，决定进程怎么起来）与
// 运行层（数据库里的 project / llm_profile，面板可改且热生效）。
// 密钥类配置只进运行层并加密，不进 yaml——配置文件经常被提交进 git。
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Server  ServerConfig `yaml:"server"`
	OCR     OCRConfig    `yaml:"ocr"`
	GitHub  GitHubConfig `yaml:"github"`
	Worker  WorkerConfig `yaml:"worker"`
	Log     LogConfig    `yaml:"log"`
	DataDir string       `yaml:"data_dir"`
	// WebhookSecret 校验入站 GitHub webhook；为空则不校验（仅建议本机调试用）
	WebhookSecret string `yaml:"webhook_secret"`
	// AdminToken 保护面板与管理 API；为空则仅允许本机访问
	AdminToken string `yaml:"admin_token"`
	DBPath     string `yaml:"db_path"`
}

type ServerConfig struct {
	Addr string `yaml:"addr"`
	// PublicBaseURL 用于在通知里拼任务详情链接
	PublicBaseURL string `yaml:"public_base_url"`
}

type OCRConfig struct {
	Bin  string `yaml:"bin"`
	Home string `yaml:"home"`
}

type GitHubConfig struct {
	APIBase string `yaml:"api_base"`
}

type WorkerConfig struct {
	PollInterval time.Duration `yaml:"poll_interval"`
	// StaleAfter 超过这个时长仍停在 running 的任务会被重新排队（进程崩溃恢复）
	StaleAfter time.Duration `yaml:"stale_after"`
	// Concurrency 同时跑几个审查。
	// 默认 1：一次审查就是一个 ocr 子进程，放开之前先想想机器和 token 预算。
	Concurrency int `yaml:"concurrency"`
}

type LogConfig struct {
	Level string `yaml:"level"`
}

// Default 返回一套可直接跑起来的默认值。
func Default() Config {
	return Config{
		Server:  ServerConfig{Addr: "127.0.0.1:7788", PublicBaseURL: "http://127.0.0.1:7788"},
		OCR:     OCRConfig{Bin: "ocr"},
		GitHub:  GitHubConfig{APIBase: "https://api.github.com"},
		Worker:  WorkerConfig{PollInterval: 2 * time.Second, StaleAfter: 2 * time.Hour, Concurrency: 1},
		Log:     LogConfig{Level: "info"},
		DataDir: "data",
		// DBPath / OCR.Home 留空，由 normalize 从 DataDir 派生：
		// 否则用 OMNIREVIEW_DATA_DIR 改目录时，数据库还会落在 ./data。
		DBPath: "",
	}
}

// Load 读配置文件（可不存在），再用环境变量覆盖。
//
// 环境变量优先，是为了容器化：镜像里不该烘焙一份带路径的 yaml，
// 部署时用 OMNIREVIEW_* 注入即可。
func Load(path string) (Config, error) {
	cfg := Default()
	if path != "" {
		if b, err := os.ReadFile(path); err == nil {
			if err := yaml.Unmarshal(b, &cfg); err != nil {
				return cfg, fmt.Errorf("解析 %s: %w", path, err)
			}
		} else if !os.IsNotExist(err) {
			return cfg, err
		}
	}
	applyEnv(&cfg)
	cfg.normalize()
	return cfg, nil
}

func (c *Config) normalize() {
	if c.DataDir == "" {
		c.DataDir = "data"
	}
	if c.DBPath == "" {
		c.DBPath = filepath.Join(c.DataDir, "omnireview.db")
	}
	if c.OCR.Home == "" {
		c.OCR.Home = filepath.Join(c.DataDir, "ocr-home")
	}
	if c.Worker.PollInterval <= 0 {
		c.Worker.PollInterval = 2 * time.Second
	}
	if c.Worker.StaleAfter <= 0 {
		c.Worker.StaleAfter = 2 * time.Hour
	}
	if c.GitHub.APIBase == "" {
		c.GitHub.APIBase = "https://api.github.com"
	}

	// 一律转成绝对路径。oci 的 ocr 会直接拒绝相对路径的 OCR_HOME
	// （"cannot determine OCR home: OCR_HOME must be an absolute path"），
	// 而 worker 里 git 与 ocr 的 cwd 会切到仓库目录，相对路径本来就是错的。
	c.DataDir = abs(c.DataDir)
	c.DBPath = abs(c.DBPath)
	c.OCR.Home = abs(c.OCR.Home)
	if c.Server.Addr == "" {
		c.Server.Addr = "127.0.0.1:7788"
	}
}

func applyEnv(c *Config) {
	setStr(&c.Server.Addr, "OMNIREVIEW_ADDR")
	setStr(&c.Server.PublicBaseURL, "OMNIREVIEW_PUBLIC_BASE_URL")
	setStr(&c.DataDir, "OMNIREVIEW_DATA_DIR")
	setStr(&c.DBPath, "OMNIREVIEW_DB_PATH")
	setStr(&c.OCR.Bin, "OMNIREVIEW_OCR_BIN")
	setStr(&c.OCR.Home, "OMNIREVIEW_OCR_HOME")
	setStr(&c.GitHub.APIBase, "OMNIREVIEW_GITHUB_API_BASE")
	setStr(&c.WebhookSecret, "OMNIREVIEW_WEBHOOK_SECRET")
	setStr(&c.AdminToken, "OMNIREVIEW_ADMIN_TOKEN")
	setStr(&c.Log.Level, "OMNIREVIEW_LOG_LEVEL")
	if v := os.Getenv("OMNIREVIEW_WORKER_POLL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			c.Worker.PollInterval = d
		}
	}
	if v := os.Getenv("OMNIREVIEW_WORKER_STALE_AFTER"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			c.Worker.StaleAfter = d
		}
	}
	if v := os.Getenv("OMNIREVIEW_WORKER_CONCURRENCY"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			c.Worker.Concurrency = n
		}
	}
}

func setStr(dst *string, env string) {
	if v := strings.TrimSpace(os.Getenv(env)); v != "" {
		*dst = v
	}
}

// EnsureDirs 创建运行所需目录。
func (c *Config) EnsureDirs() error {
	for _, d := range []string{c.DataDir, c.OCR.Home,
		filepath.Join(c.DataDir, "repos")} {
		if d == "" {
			continue
		}
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	// ocr 的 home 需要可写（sessions 落这里）
	return nil
}

// MasterKeyPath 返回主密钥文件位置。
func (c *Config) MasterKeyPath() string {
	return filepath.Join(c.DataDir, "master.key")
}

// abs 把路径转成绝对路径；转不了就原样返回。
func abs(p string) string {
	if p == "" {
		return p
	}
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return p
}

func parseInt(s string, def int) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}
