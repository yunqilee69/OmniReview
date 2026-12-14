package store

import (
	"context"
	"database/sql"
)

// Heartbeat 是一个执行器实例的存活记录（现在只有 serve 自己）。
type Heartbeat struct {
	ID        string `json:"id"`
	Host      string `json:"host"`
	PID       int    `json:"pid"`
	StartedAt string `json:"started_at"`
	LastSeen  string `json:"last_seen"`
}

// UpsertHeartbeat 由执行器周期调用，用来证明「执行循环还活着」。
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

// DeleteStaleHeartbeats 清掉早已过期的实例记录。
//
// 执行器现在只有 serve 自己一个，重启就会留下一条新的、旧的永远是死的。
// 不清理的话面板上的「实例列表」会越堆越长，全是再也不会回来的 pid。
func (s *Store) DeleteStaleHeartbeats(ctx context.Context, olderThan string) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM worker_heartbeat WHERE last_seen < ?`, olderThan)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
