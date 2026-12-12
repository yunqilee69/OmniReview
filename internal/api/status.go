package api

import (
	"net/http"
	"time"

	"github.com/yunqilee69/omnireview/internal/store"
)

// workerOfflineAfter 是判定 worker 离线的阈值。心跳每 5 秒一次，
// 30 秒没动静基本可以确定它挂了（或被 kill 了）。
const workerOfflineAfter = 30 * time.Second

// handleStatus 回答「现在系统是什么状态、任务为什么没在跑」。
//
// 这个端点存在的唯一理由：一个镜像两个进程，用户在面板上看到「排队中」
// 时无法判断是「马上要跑」还是「根本没人执行」。必须能一眼看出来。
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
		alive := !seen.IsZero() && now.Sub(seen) < workerOfflineAfter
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
		hint = "worker 进程从未启动过：请运行 docker compose up（会同时起 serve 与 worker），或本地执行 omnireview worker"
	case online == 0:
		hint = "worker 已离线（心跳超过 30 秒没更新）：任务不会被取走，请检查 worker 容器是否在运行"
	case q.Running > 0:
		hint = "worker 正在执行任务；同一 worker 串行处理，其余任务会排队"
	case q.Queued > 0:
		hint = "worker 在线，任务将在下一次轮询（数秒内）被取走"
	case q.WaitingRetry > 0:
		hint = "任务在自动重试的退避等待中，到点后自动重跑"
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"time":                  store.Now(),
		"worker":                map[string]any{"online": online > 0, "online_count": online, "instances": instances},
		"queue":                 q,
		"hint":                  hint,
		"offline_after_seconds": int(workerOfflineAfter.Seconds()),
	})
}
