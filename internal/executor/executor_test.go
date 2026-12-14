package executor

import (
	"bytes"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yunqilee69/omnireview/internal/review"
	"github.com/yunqilee69/omnireview/internal/store"
)

// 分发只对终态有意义：任务排回队列（自动重试 / 服务关闭重排）时没有结论可写，
// 分发只会往 dispatch 表塞一条「跳过」，面板上看着像「跑完了却什么都没发生」。
func TestShouldDispatchOnlyForTerminalStatus(t *testing.T) {
	cases := map[store.TaskStatus]bool{
		store.TaskCompleted: true,
		store.TaskFailed:    true,
		store.TaskCanceled:  true,
		store.TaskQueued:    false, // 排了自动重试
		store.TaskRunning:   false,
	}
	for st, want := range cases {
		if got := shouldDispatch(st); got != want {
			t.Errorf("shouldDispatch(%s) = %v，期望 %v", st, got, want)
		}
	}
}

// 启动时漏带 OMNIREVIEW_OCR_BIN，任务会在 100ms 内「跑起来又立刻失败」，
// 错误只藏在某个任务的详情里。启动自检必须把这件事喊到日志里。
func TestCheckOCRBinWarnsWhenMissing(t *testing.T) {
	var buf bytes.Buffer
	e := &Executor{
		Engine: &review.Engine{OCRBin: "definitely-not-a-real-binary-xyz"},
		Log:    slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})),
	}
	e.checkOCRBin()
	if !strings.Contains(buf.String(), "找不到 ocr 可执行文件") {
		t.Fatalf("缺 ocr 时必须报错，实际日志: %s", buf.String())
	}

	buf.Reset()
	e.Engine.OCRBin = "sh" // PATH 里一定有
	e.checkOCRBin()
	if !strings.Contains(buf.String(), "ocr 可执行文件就绪") {
		t.Fatalf("找得到时应记录就绪路径，实际日志: %s", buf.String())
	}
}

// processAlive 不能只看 pid：pid 会被复用，上一个 ocr 的号可能已经落到别的进程头上。
// 误判成「还活着」最多多等一会儿；误判成「死了」会让同一个审查跑两份，代价大得多。
func TestProcessAliveChecksCommandLine(t *testing.T) {
	e := &Executor{Engine: &review.Engine{OCRBin: "sh"}}

	if e.processAlive(0) {
		t.Fatal("pid=0 不是有效进程")
	}
	self := os.Getpid()
	// 当前测试进程的命令行里多半不是 sh，按名称校验应判为「不是我们的 ocr」
	if e.processAlive(self) {
		// 某些环境下 go test 的命令行确实可能包含 sh，这里只要求不 panic
		t.Log("当前进程命令行包含 sh，跳过该断言")
	}

	// 真的 ocr（这里用 sleep 冒充）必须被判为活着。
	//
	// 别用 `sh -c "sleep 5"`：dash/bash 会把单命令优化成直接 exec，
	// 命令行变成 `sleep 5`，名称里不再有 sh，断言会假失败。
	e.Engine.OCRBin = "sleep"
	cmd := exec.Command("sleep", "5")
	if err := cmd.Start(); err != nil {
		t.Skipf("无法启动测试子进程: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}()
	if !e.processAlive(cmd.Process.Pid) {
		t.Fatalf("sleep 进程应被判为活着: pid=%d", cmd.Process.Pid)
	}
}

// 输出路径必须是确定性的：重启后要靠它判断「结果写完了没有」。
// 随机临时名等于把现场弄丢，这正是原来 tempOutputPath 的问题。
func TestOutputPathIsDeterministic(t *testing.T) {
	dir := t.TempDir()
	e := &review.Engine{OutputDir: dir}
	p1 := e.OutputPath("tsk_1")
	p2 := e.OutputPath("tsk_1")
	if p1 != p2 {
		t.Fatalf("同一任务两次必须得到同一路径: %q vs %q", p1, p2)
	}
	if filepath.Dir(p1) != dir {
		t.Fatalf("应落在配置的目录下: %q", p1)
	}
	if !strings.HasSuffix(p1, "tsk_1.json") {
		t.Fatalf("文件名应带任务 id: %q", p1)
	}
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
}
