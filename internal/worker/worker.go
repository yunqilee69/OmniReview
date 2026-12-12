// Package worker 是唯一真正执行审查的进程。
//
// 它和 serve 分属两个进程（同一镜像、不同 command）。理由不是微服务洁癖，
// 而是：一次审查最长 45 分钟、可能吃掉数 GB 内存，而 webhook 入口必须在
// 10 秒内回 200。合在一起时，OCR 的一次 OOM 会把面板和入口一起带走。
package worker

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/yunqilee69/omnireview/internal/dispatch"
	"github.com/yunqilee69/omnireview/internal/review"
	"github.com/yunqilee69/omnireview/internal/store"
)

type Worker struct {
	Store        *store.Store
	Engine       *review.Engine
	Dispatcher   *dispatch.Dispatcher
	Log          *slog.Logger
	PollInterval time.Duration
	StaleAfter   time.Duration
}

// Run 主循环，直到 ctx 取消。
func (w *Worker) Run(ctx context.Context) error {
	if w.PollInterval <= 0 {
		w.PollInterval = 2 * time.Second
	}
	w.Log.Info("worker 启动", "poll", w.PollInterval.String())

	// 启动时先做一次崩溃恢复
	w.requeueStale(ctx)

	ticker := time.NewTicker(w.PollInterval)
	defer ticker.Stop()
	lastRequeue := time.Now()

	for {
		select {
		case <-ctx.Done():
			w.Log.Info("worker 退出")
			return ctx.Err()
		case <-ticker.C:
		}

		// 每 5 分钟检查一次卡住的任务
		if time.Since(lastRequeue) > 5*time.Minute {
			w.requeueStale(ctx)
			lastRequeue = time.Now()
		}

		for {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			task, err := w.Store.ClaimNext(ctx)
			if errors.Is(err, store.ErrNotFound) {
				break // 队列空，等下一轮
			}
			if err != nil {
				w.Log.Error("取任务失败", "err", err)
				break
			}
			w.runOne(ctx, task)
		}
	}
}

func (w *Worker) requeueStale(ctx context.Context) {
	if w.StaleAfter <= 0 {
		return
	}
	cutoff := store.FormatTime(time.Now().Add(-w.StaleAfter))
	n, err := w.Store.RequeueStale(ctx, cutoff)
	if err != nil {
		w.Log.Warn("恢复卡住任务失败", "err", err)
		return
	}
	if n > 0 {
		w.Log.Warn("有任务长时间停在 running，已重新排队", "count", n)
	}
}

func (w *Worker) runOne(ctx context.Context, task *store.Task) {
	log := w.Log.With("task", task.ID, "project", task.ProjectID)
	log.Info("开始审查", "kind", task.Kind, "pr", task.PRNumber)

	start := time.Now()
	// 关键：这里不能把 ctx 直接传进去当超时——
	// 超时由 ocr 自己的 --timeout 控制，我们只在中断/退出时取消。
	result, err := w.Engine.Execute(ctx, task)
	if err != nil {
		log.Error("执行失败", "err", err)
		return
	}
	log.Info("审查结束", "status", result.Status, "findings", result.CommentsCount,
		"ms", time.Since(start).Milliseconds())

	// 失败也要分发：用户需要知道「审查挂了」，而不是安静地什么都不发生。
	if err := w.Dispatcher.Dispatch(ctx, result.ID); err != nil {
		log.Error("分发失败", "err", err)
	}
}
