// Package executor 在 serve 进程内执行审查任务。
//
// 它取代了原来的独立 worker 进程。一次审查仍然是一个独立的 ocr 子进程
// （一个任务一个），区别只在于「谁来 wait 它」：现在由 serve 里的这个循环来等。
//
// 代价与前提写清楚：
//   - ocr 的 stdout/stderr 必须落文件、并放进独立进程组，否则 serve 一重启
//     子进程就会卡在没人读的管道上（见 ocr.Runner.Run）。
//   - 每个任务的 pid、启动时刻、结果落点都在任务表里，serve 重启后靠这三条
//     线索把「已经启动但没人 wait」的任务认回来（见 reconcile）。
package executor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/yunqilee69/omnireview/internal/dispatch"
	"github.com/yunqilee69/omnireview/internal/review"
	"github.com/yunqilee69/omnireview/internal/store"
)

// heartBeatInterval 与 workerOfflineAfter（api 侧 30 秒）配套。
const heartBeatInterval = 5 * time.Second

type Executor struct {
	InstanceID   string
	Store        *store.Store
	Engine       *review.Engine
	Dispatcher   *dispatch.Dispatcher
	Log          *slog.Logger
	Concurrency  int
	PollInterval time.Duration
	StaleAfter   time.Duration
}

// Run 启动执行器，直到 ctx 取消。
func (e *Executor) Run(ctx context.Context) error {
	if e.PollInterval <= 0 {
		e.PollInterval = 2 * time.Second
	}
	if e.Concurrency <= 0 {
		// 默认串行：和原来的单 worker 行为一致，不会因为一堆 webhook 同时
		// 涌进来就 fork 出一堆 ocr 把机器打满。
		e.Concurrency = 1
	}
	if e.InstanceID == "" {
		host, _ := os.Hostname()
		e.InstanceID = fmt.Sprintf("%s-%d", host, os.Getpid())
	}
	e.Log.Info("执行器启动", "concurrency", e.Concurrency,
		"poll", e.PollInterval.String(), "instance", e.InstanceID)
	e.checkOCRBin()

	// 清掉上几轮留下的死实例：只有一个执行器了，旧记录全是再也不会回来的 pid
	if n, err := e.Store.DeleteStaleHeartbeats(ctx,
		store.FormatTime(time.Now().Add(-10*time.Minute))); err == nil && n > 0 {
		e.Log.Info("清理过期的执行器心跳", "count", n)
	}

	hbCtx, hbCancel := context.WithCancel(ctx)
	defer hbCancel()
	go e.heartbeatLoop(hbCtx)

	// 先认领上次留下的现场，再开始取新任务：
	// 否则那些「已经跑完但没人收」的任务会一直躺着，而队列还在往前跑。
	e.reconcile(ctx)

	var wg sync.WaitGroup
	for i := 0; i < e.Concurrency; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			e.loop(ctx, idx)
		}(i)
	}
	wg.Wait()
	return ctx.Err()
}

func (e *Executor) loop(ctx context.Context, idx int) {
	ticker := time.NewTicker(e.PollInterval)
	defer ticker.Stop()
	lastRequeue := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		// 兜底：长时间停在 running 的任务（进程被 SIGKILL、机器断电）
		if e.StaleAfter > 0 && time.Since(lastRequeue) > 5*time.Minute {
			e.requeueStale(ctx)
			lastRequeue = time.Now()
		}

		for {
			if ctx.Err() != nil {
				return
			}
			task, err := e.Store.ClaimNext(ctx)
			if errors.Is(err, store.ErrNotFound) {
				break // 队列空，等下一轮
			}
			if err != nil {
				e.Log.Error("取任务失败", "err", err, "loop", idx)
				break
			}
			e.runOne(ctx, task)
		}
	}
}

// reconcile 处理上次进程留下的 running 任务。
//
// 三条线索按可靠性排序，缺一条就会漏场景：
//  1. 结果文件在 → 说明 ocr 已经跑完并落盘，直接收，不重跑
//  2. 进程还在   → 说明 serve 死了但子进程活着，接着等它（不能重排，否则同一个审查跑两份）
//  3. 都没有     → 带 session_id 重排，下次 --resume 续跑
func (e *Executor) reconcile(ctx context.Context) {
	tasks, err := e.Store.ListRunningTasks(ctx)
	if err != nil {
		e.Log.Error("读取未完成任务失败", "err", err)
		return
	}
	if len(tasks) == 0 {
		return
	}
	e.Log.Info("认领上次遗留的执行中任务", "count", len(tasks))
	for i := range tasks {
		t := tasks[i]
		log := e.Log.With("task", t.ID, "pid", t.OCRPID)

		if t.OutputPath != "" {
			if _, statErr := os.Stat(t.OutputPath); statErr == nil {
				if res, ingErr := e.Engine.IngestResultFile(ctx, &t); ingErr == nil {
					log.Info("结果文件已存在，直接收尾", "status", res.Status)
					e.dispatch(ctx, res)
					continue
				} else {
					log.Warn("结果文件读不出来", "err", ingErr)
				}
			}
		}

		if t.OCRPID > 0 && e.processAlive(t.OCRPID) {
			log.Info("ocr 子进程仍在运行，接着等它")
			go e.watchDetached(ctx, &t)
			continue
		}

		if rerr := e.Store.RequeueRunningTask(ctx, t.ID, "服务重启，任务已重新排队"); rerr != nil {
			log.Error("重新排队失败", "err", rerr)
			continue
		}
		log.Info("没有可用的现场，已带着 session 重新排队", "session", t.SessionID != "")
	}
}

// watchDetached 盯着一个「父进程没了但还活着的」子进程。
//
// 父进程重启后无法再 wait 它（waitpid 只对子进程有效），只能轮询 pid 存活。
// 它一消失就去读结果文件；读不到再重排。
func (e *Executor) watchDetached(ctx context.Context, t *store.Task) {
	log := e.Log.With("task", t.ID, "pid", t.OCRPID)
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	deadline := time.Now().Add(e.StaleAfter)
	if e.StaleAfter <= 0 {
		deadline = time.Now().Add(2 * time.Hour)
	}
	for {
		select {
		case <-ctx.Done():
			// serve 又要退出了：留着 running，下次启动继续认领
			return
		case <-tick.C:
		}
		if e.processAlive(t.OCRPID) {
			if time.Now().After(deadline) {
				// 活得太久了，按卡死处理；带 session 重排比一直等更有用
				log.Warn("子进程存活过久，按卡死处理")
				_ = e.Store.RequeueRunningTask(context.WithoutCancel(ctx), t.ID, "ocr 进程存活超过预期，已重新排队")
				return
			}
			continue
		}

		bg := context.WithoutCancel(ctx)
		if res, err := e.Engine.IngestResultFile(bg, t); err == nil {
			log.Info("子进程已退出，结果已收尾", "status", res.Status)
			e.dispatch(bg, res)
		} else if rerr := e.Store.RequeueRunningTask(bg, t.ID, "ocr 进程已退出但没有留下结果，已重新排队"); rerr != nil {
			log.Error("重新排队失败", "err", rerr)
		} else {
			log.Info("子进程退出但无结果，已重新排队", "err", err)
		}
		return
	}
}

// processAlive 判断 pid 还是不是我们那个 ocr。
//
// 只看 pid 存活会误判：pid 会被复用，上一个 ocr 的号可能已经落到别的进程头上。
// 所以要求进程命令行里还带着 ocr 可执行文件名。
func (e *Executor) processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	if err := proc.Signal(syscall.Signal(0)); err != nil {
		return false
	}
	cmdline, err := processCmdline(pid)
	if err != nil {
		// 查不到命令行（权限/平台差异）时保守当成还活着：
		// 误判为「还活着」最多多等一会儿，误判为「死了」会导致同一个审查跑两份。
		return true
	}
	base := filepath.Base(e.Engine.OCRBin)
	if base == "" {
		return true
	}
	return strings.Contains(cmdline, base)
}

// processCmdline 取进程命令行，用来确认「这个 pid 还是不是我们那个 ocr」。
// 用 ps 而不是 /proc：macOS 没有 /proc，而这里恰好主要跑在两种系统上。
func processCmdline(pid int) (string, error) {
	out, err := exec.Command("ps", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func (e *Executor) heartbeatLoop(ctx context.Context) {
	host, _ := os.Hostname()
	t := time.NewTicker(heartBeatInterval)
	defer t.Stop()
	beat := func() {
		if err := e.Store.UpsertHeartbeat(ctx, e.InstanceID, host, os.Getpid()); err != nil {
			e.Log.Warn("心跳写入失败", "err", err)
		}
	}
	beat()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			beat()
		}
	}
}

func (e *Executor) requeueStale(ctx context.Context) {
	cutoff := store.FormatTime(time.Now().Add(-e.StaleAfter))
	n, err := e.Store.RequeueStale(ctx, cutoff)
	if err != nil {
		e.Log.Warn("恢复卡住任务失败", "err", err)
		return
	}
	if n > 0 {
		e.Log.Warn("有任务长时间停在 running，已重新排队", "count", n)
	}
}

// runOne 跑完一条任务。panic 必须在这里被挡住：
// 现在和 HTTP 处理共用一个进程，一个坏结果把进程带走就等于面板一起挂。
func (e *Executor) runOne(ctx context.Context, task *store.Task) {
	defer func() {
		if r := recover(); r != nil {
			e.Log.Error("执行任务时 panic，已隔离", "task", task.ID, "panic", r)
			if _, ferr := e.Store.GetTask(ctx, task.ID); ferr == nil {
				_ = e.Store.RequeueRunningTask(context.WithoutCancel(ctx), task.ID,
					fmt.Sprintf("执行器内部错误，已重新排队: %v", r))
			}
		}
	}()

	log := e.Log.With("task", task.ID, "project", task.ProjectID)
	log.Info("开始审查", "kind", task.Kind, "pr", task.PRNumber)

	start := time.Now()
	result, err := e.Engine.Execute(ctx, task)
	if err != nil {
		log.Error("执行失败", "err", err)
		return
	}
	log.Info("审查结束", "status", result.Status, "findings", result.CommentsCount,
		"ms", time.Since(start).Milliseconds())

	// 服务关闭导致的中断不等于用户取消：放回队列，别让任务停在 canceled 里
	// 等人工处理（更糟的是停在 running 里等 stale 判定）。
	if result.Status == store.TaskCanceled && !result.CancelRequested && ctx.Err() != nil {
		if rerr := e.Store.ScheduleRetry(context.WithoutCancel(ctx), result.ID,
			result.Attempt, time.Now(), "服务关闭导致中断，已重新排队", result.SessionID); rerr != nil {
			log.Error("重新排队失败", "err", rerr)
		} else {
			log.Info("服务关闭，任务已放回队列", "task", result.ID)
		}
		return
	}

	if !shouldDispatch(result.Status) {
		log.Info("任务已回到队列，本轮不分发", "status", result.Status, "attempt", result.Attempt)
		return
	}
	e.dispatch(ctx, result)
}

func (e *Executor) dispatch(ctx context.Context, task *store.Task) {
	// 防御性判空：分发在 reconcile 里是同步调的，不在 runOne 的 recover 范围内，
	// 这里一旦 panic 就是整个 serve 一起挂。
	if e.Dispatcher == nil {
		e.Log.Debug("没有分发器，跳过回写", "task", task.ID)
		return
	}
	if err := e.Dispatcher.Dispatch(context.WithoutCancel(ctx), task.ID); err != nil {
		e.Log.Error("分发失败", "task", task.ID, "err", err)
	}
}

// checkOCRBin 在启动时确认 ocr 可执行文件找得到。
//
// 为什么要在启动时就查：bin 配错时任务会在 100ms 内「成功启动又立刻失败」，
// 错误只出现在某个任务的详情里（ocr 执行失败: exec: "ocr": executable file not
// found in $PATH），面板上看就是「审查失败」。启动时喊一声，代价最低。
func (e *Executor) checkOCRBin() {
	bin := e.Engine.OCRBin
	if bin == "" {
		e.Log.Error("未配置 ocr 可执行文件，所有任务都会立即失败",
			"hint", "设置 OMNIREVIEW_OCR_BIN，或用 omnireview doctor 自检")
		return
	}
	path, err := exec.LookPath(bin)
	if err != nil {
		e.Log.Error("找不到 ocr 可执行文件，所有任务都会立即失败",
			"bin", bin, "err", err, "hint", "设置 OMNIREVIEW_OCR_BIN，或用 omnireview doctor 自检")
		return
	}
	e.Log.Info("ocr 可执行文件就绪", "path", path)
}

// shouldDispatch 判断这一轮结束之后要不要真的回写外部系统。
func shouldDispatch(status store.TaskStatus) bool {
	switch status {
	case store.TaskCompleted, store.TaskFailed, store.TaskCanceled:
		return true
	}
	return false
}
