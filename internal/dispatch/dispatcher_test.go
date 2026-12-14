package dispatch

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yunqilee69/omnireview/internal/store"
)

func newTestStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func newTestDispatcher(t *testing.T, s *store.Store) *Dispatcher {
	t.Helper()
	return &Dispatcher{Store: s, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		GitHubAPIBase: "http://127.0.0.1:1"}
}

func seedProject(t *testing.T, s *store.Store, dispatchJSON string) {
	t.Helper()
	if err := s.UpsertProject(context.Background(), &store.Project{
		ID: "prj_1", Name: "p1", RepoFullName: "o/r", RepoURL: "u",
		DefaultBranch: "main", Enabled: true, Effort: "medium", Concurrency: 2,
		TimeoutMin: 15, ReportSeverity: "high", NotifySeverity: "high",
		DispatchJSON: dispatchJSON, MaxFixRounds: 2,
	}); err != nil {
		t.Fatal(err)
	}
}

// 分支 / 提交审查没有 PR 可回写，连「跳过」记录都不该留：
// 那条记录会让面板显示成「跑完了却什么都没发生」。
func TestDispatchLeavesNoPRRecordForNonPRTask(t *testing.T) {
	s := newTestStore(t)
	seedProject(t, s, "")
	ctx := context.Background()

	task, _, err := s.CreateTask(ctx, &store.Task{ID: "t1", ProjectID: "prj_1",
		Kind: store.KindCodeReview, TriggerSource: "api", Status: store.TaskRunning})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishTask(ctx, task.ID, store.TaskFinish{Status: store.TaskCompleted}); err != nil {
		t.Fatal(err)
	}

	if err := newTestDispatcher(t, s).Dispatch(ctx, task.ID); err != nil {
		t.Fatalf("非 PR 任务分发不应报错: %v", err)
	}
	ds, err := s.ListDispatches(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 0 {
		t.Fatalf("非 PR 任务不应产生分发记录，实际 %d 条: %+v", len(ds), ds)
	}
}

// PR 任务缺令牌时仍然要留一条说明，否则面板上看不出「为什么没回写」。
func TestDispatchRecordsMissingTokenForPRTask(t *testing.T) {
	s := newTestStore(t)
	seedProject(t, s, "")
	ctx := context.Background()

	task, _, err := s.CreateTask(ctx, &store.Task{ID: "t1", ProjectID: "prj_1",
		Kind: store.KindPRReview, TriggerSource: "api", PRNumber: 7, Status: store.TaskRunning})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishTask(ctx, task.ID, store.TaskFinish{Status: store.TaskFailed}); err != nil {
		t.Fatal(err)
	}

	if err := newTestDispatcher(t, s).Dispatch(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	ds, err := s.ListDispatches(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 1 || ds[0].Status != "skipped" {
		t.Fatalf("应留一条 skipped 记录，实际 %+v", ds)
	}
	if !strings.Contains(ds[0].LastError, "令牌") {
		t.Fatalf("原因必须说清是缺令牌: %q", ds[0].LastError)
	}
}
