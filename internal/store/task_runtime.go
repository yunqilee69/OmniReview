package store

import (
	"context"
)

// 这里放「ocr 子进程现场」相关的读写。
//
// 审查在 serve 进程内跑之后，唯一会失去监督的时刻是 serve 自己被重启：
// 子进程还活着、结果文件可能已经写完，但那个等着 cmd.Wait() 的 goroutine
// 已经不在了。重启时只能靠任务表里的这三列把现场认回来。

// SetTaskOCRProcess 记录ocr 子进程的 pid、启动时刻与结果落点。
//
// 必须在 Wait 之前写：万一进程随后就崩了，至少能看出「启动过」。
func (s *Store) SetTaskOCRProcess(ctx context.Context, id string, pid int, startedAt, outputPath string) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE review_task SET ocr_pid=?, ocr_started_at=?, output_path=? WHERE id=?`,
		pid, startedAt, outputPath, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ClearTaskOCRProcess 在收尾后把现场清掉。
//
// 不清的话，下一轮会拿着上一轮的 pid 去做存活判断，
// 而那个 pid 早被别的进程复用了。
func (s *Store) ClearTaskOCRProcess(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE review_task SET ocr_pid=0, ocr_started_at='' WHERE id=?`, id)
	return err
}

// ListRunningTasks 列出所有停在 running 的任务，供启动时认领现场。
func (s *Store) ListRunningTasks(ctx context.Context) ([]Task, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+taskCols+` FROM review_task WHERE status=? ORDER BY started_at`,
		string(TaskRunning))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

// RequeueRunningTask 把单条 running 放回队列，保留 session_id。
//
// 保留 session_id 是全部意义所在：下次会用 --resume 接着上次的进度跑，
// 而不是把已经烧掉的 token 重新烧一遍。
func (s *Store) RequeueRunningTask(ctx context.Context, id, msg string) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE review_task SET status=?, error=?, started_at='',
			ocr_pid=0, ocr_started_at=''
		WHERE id=? AND status=?`,
		string(TaskQueued), msg, id, string(TaskRunning))
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
