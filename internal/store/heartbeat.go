package store

import (
	"context"
	"database/sql"
	"time"
)

// Heartbeat 是一个 worker 实例的存活记录。
type Heartbeat struct {
	ID        string `json:"id"`
	Host      string `json:"host"`
	PID       int    `json:"pid"`
	StartedAt string `json:"started_at"`
	LastSeen  string `json:"last_seen"`
}

// UpsertHeartbeat 由 worker 周期调用。
func (s *Store) UpsertHeartbeat(ctx context.Context, id, host string, pid int) error {
	now := Now()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO worker_heartbeat(id,host,pid,started_at,last_seen) VALUES(?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET host=excluded.host, pid=excluded.pid,
			last_seen=excluded.last_seen`,
		id, host, pid, now, now)
	return err
}

func (s *Store) ListHeartbeats(ctx context.Context) ([]Heartbeat, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id,host,pid,started_at,last_seen FROM worker_heartbeat ORDER BY last_seen DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Heartbeat
	for rows.Next() {
		var h Heartbeat
		if err := rows.Scan(&h.ID, &h.Host, &h.PID, &h.StartedAt, &h.LastSeen); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// ClearHeartbeat 在 worker 优雅退出时删掉自己那一行，面板能立刻反映离线。
func (s *Store) ClearHeartbeat(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM worker_heartbeat WHERE id=?`, id)
	return err
}

// QueueSnapshot 是队列的即时构成。
type QueueSnapshot struct {
	// Queued 排队中且到点了、可以被取走的
	Queued int `json:"queued"`
	// WaitingRetry 排队中但还在自动重试的退避等待里
	WaitingRetry int `json:"waiting_retry"`
	// Running 正在执行
	Running int `json:"running"`
	// NextWakeAt 最早一个待重试任务的到点时间，没有则为空
	NextWakeAt string `json:"next_wake_at"`
}

func (s *Store) QueueSnapshot(ctx context.Context) (QueueSnapshot, error) {
	var q QueueSnapshot
	now := Now()
	if err := s.db.QueryRowContext(ctx, `
		SELECT
		  COALESCE(SUM(CASE WHEN status='queued' AND (next_retry_at='' OR next_retry_at<=?) THEN 1 ELSE 0 END),0),
		  COALESCE(SUM(CASE WHEN status='queued' AND next_retry_at>? THEN 1 ELSE 0 END),0),
		  COALESCE(SUM(CASE WHEN status='running' THEN 1 ELSE 0 END),0)
		FROM review_task`, now, now).Scan(&q.Queued, &q.WaitingRetry, &q.Running); err != nil {
		return q, err
	}
	if q.WaitingRetry > 0 {
		var next sql.NullString
		if err := s.db.QueryRowContext(ctx, `
			SELECT MIN(next_retry_at) FROM review_task
			WHERE status='queued' AND next_retry_at>?`, now).Scan(&next); err == nil && next.Valid {
			q.NextWakeAt = next.String
		}
	}
	return q, nil
}

// RequeueOrphanedRunning 把「worker 已经不在、任务却还挂着 running」的任务放回队列。
//
// 为什么必须做：worker 被 SIGKILL（OOM、docker kill、kill -9）时没有机会收尾，
// 任务会永远停在 running。只靠固定时长的 stale 判定（默认 2h）意味着
// 用户要盯着一个永远“执行中”的任务等两小时——这正是「卡住」。
func (s *Store) RequeueOrphanedRunning(ctx context.Context, olderThan time.Time, msg string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE review_task SET status=?, started_at='', next_retry_at='', error=?
		WHERE status=? AND (started_at='' OR started_at<?)`,
		string(TaskQueued), msg, string(TaskRunning), FormatTime(olderThan))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
