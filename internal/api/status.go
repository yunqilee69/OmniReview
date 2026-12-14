package api

import (
	"fmt"
	"net/http"
	"time"

	"github.com/yunqilee69/omnireview/internal/store"
)

// executorStaleAfter 判定审查执行器心跳过期的阈值。心跳每 5 秒一次，
// 30 秒没动静就说明执行循环没在跑了。
const executorStaleAfter = 30 * time.Second

// handleStatus 回答「现在系统是什么状态、任务为什么没在跑」。
//
// 审查执行器现在跑在 serve 自己的进程里，所以「执行器失联」只有一种含义：
// 执行循环停了（panic 逃逸、被误关、卡死在某个系统调用）。此时面板还活着、
// 任务照样能建、状态照样显示「排队中」，但永远没人取——必须一眼看出来。
func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	hbs, err := s.Store.ListHeartbeats(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	q, qerr := s.Store.QueueSnapshot(ctx)
	if qerr != nil {
		writeErr(w, http.StatusInternalServerError, qerr.Error())
		return
	}

	type instance struct {
		ID       string `json:"id"`
		Host     string `json:"host"`
		PID      int    `json:"pid"`
		LastSeen string `json:"last_seen"`
		AgeSec   int    `json:"age_seconds"`
		Online   bool   `json:"online"`
	}
	now := time.Now()
	instances := make([]instance, 0, len(hbs))
	online := 0
	for _, h := range hbs {
		seen := store.ParseTime(h.LastSeen)
		age := int(now.Sub(seen).Seconds())
		alive := !seen.IsZero() && now.Sub(seen) < executorStaleAfter
		if alive {
			online++
		}
		instances = append(instances, instance{
			ID: h.ID, Host: h.Host, PID: h.PID,
			LastSeen: h.LastSeen, AgeSec: age, Online: alive,
		})
	}

	// 给出「为什么没在跑」的一句话结论，前端直接展示
	hint := ""
	switch {
	case online == 0 && len(instances) == 0:
		hint = "审查执行器还没开始心跳：serve 可能刚启动，或启动时就退出了，请查看日志"
	case online == 0:
		hint = "审查执行器心跳中断超过 30 秒：任务不会被取走，请重启 serve 并查看日志"
	case q.Running > 0:
		hint = fmt.Sprintf("正在执行 %d 个任务；并发上限 %d，其余排队", q.Running, s.Cfg.Worker.Concurrency)
	case q.Queued > 0:
		hint = "执行器在线，任务将在下一次轮询（数秒内）被取走"
	case q.WaitingRetry > 0:
		hint = "任务在自动重试的退避等待中，到点后自动重跑"
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"time": store.Now(),
		"executor": map[string]any{
			"online": online > 0, "online_count": online, "instances": instances,
			"concurrency": s.Cfg.Worker.Concurrency,
		},
		"queue":                 q,
		"hint":                  hint,
		"offline_after_seconds": int(executorStaleAfter.Seconds()),
	})
}
