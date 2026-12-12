package api

import (
	"context"
	"log/slog"
	"time"

	"github.com/yunqilee69/omnireview/internal/store"
)

// Janitor 是常驻在 serve 里的看门狗。
//
// 放在 serve 而不是 worker，是因为它要处理的场景恰恰是「worker 不在了」——
// 让已经死掉的进程自己收拾残局是不可能的。
//
// 判定规则：
//   - 有 worker 在线：只有超过 staleAfter（默认 2h）的 running 才动，避免误杀
//     正常的长任务（单次审查最长可能 45 分钟以上）。
//   - 没有 worker 在线：running 且超过 offlineGrace（默认 3 分钟）就重排。
//     此时进程已经不存在，任务不可能还在推进。
type Janitor struct {
	Store        *store.Store
	Log          *slog.Logger
	Interval     time.Duration
	StaleAfter   time.Duration
	OfflineGrace time.Duration
}

func (j *Janitor) Run(ctx context.Context) {
	if j.Interval <= 0 {
		j.Interval = time.Minute
	}
	if j.StaleAfter <= 0 {
		j.StaleAfter = 2 * time.Hour
	}
	if j.OfflineGrace <= 0 {
		j.OfflineGrace = 3 * time.Minute
	}
	t := time.NewTicker(j.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			j.tick(ctx)
		}
	}
}

func (j *Janitor) tick(ctx context.Context) {
	online := 0
	if hbs, err := j.Store.ListHeartbeats(ctx); err == nil {
		now := time.Now()
		for _, h := range hbs {
			seen := store.ParseTime(h.LastSeen)
			if !seen.IsZero() && now.Sub(seen) < workerOfflineAfter {
				online++
			}
		}
	}

	if online > 0 {
		cut := time.Now().Add(-j.StaleAfter)
		if n, err := j.Store.RequeueOrphanedRunning(ctx, cut,
			"超过预期时长仍停在执行中，已重新排队"); err != nil {
			j.Log.Warn("清理超时任务失败", "err", err)
		} else if n > 0 {
			j.Log.Warn("发现超时任务，已重新排队", "count", n)
		}
		return
	}

	cut := time.Now().Add(-j.OfflineGrace)
	n, err := j.Store.RequeueOrphanedRunning(ctx, cut,
		"worker 不在线导致任务中断，已重新排队")
	if err != nil {
		j.Log.Warn("回收孤儿任务失败", "err", err)
	} else if n > 0 {
		j.Log.Warn("worker 不在线，回收了卡在执行中的任务", "count", n)
	}
}
