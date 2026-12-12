package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func seedProject(t *testing.T, s *Store) *Project {
	t.Helper()
	p := &Project{ID: "prj_1", Name: "p1", RepoFullName: "o/r", RepoURL: "u",
		DefaultBranch: "main", Enabled: true, Effort: "medium", Concurrency: 2,
		TimeoutMin: 15, ReportSeverity: "high", NotifySeverity: "high",
		DispatchJSON: "[]", MaxFixRounds: 2}
	if err := s.UpsertProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCreateTaskIsIdempotentOnDedupeKey(t *testing.T) {
	s := newStore(t)
	seedProject(t, s)
	ctx := context.Background()

	mk := func(id string) *Task {
		return &Task{ID: id, ProjectID: "prj_1", Kind: KindPRReview,
			TriggerSource: "webhook", DedupeKey: "pr:7:abc123", HeadSHA: "abc123",
			PRNumber: 7, Status: TaskQueued}
	}
	first, created, err := s.CreateTask(ctx, mk("t1"))
	if err != nil || !created {
		t.Fatalf("首次创建应成功: created=%v err=%v", created, err)
	}

	// webhook 重投 / 轮询同时发现同一次 push：第二次必须返回已有任务
	second, created2, err := s.CreateTask(ctx, mk("t2"))
	if err != nil {
		t.Fatal(err)
	}
	if created2 {
		t.Fatal("重复的 dedupe_key 不应创建新任务")
	}
	if second.ID != first.ID {
		t.Fatalf("应返回已有任务 %s，实际 %s", first.ID, second.ID)
	}

	// 空 dedupe_key 的手动重跑不受约束
	a, ca, _ := s.CreateTask(ctx, &Task{ID: "t3", ProjectID: "prj_1", Kind: KindCodeReview, TriggerSource: "manual", Status: TaskQueued})
	b, cb, _ := s.CreateTask(ctx, &Task{ID: "t4", ProjectID: "prj_1", Kind: KindCodeReview, TriggerSource: "manual", Status: TaskQueued})
	if !ca || !cb || a.ID == b.ID {
		t.Fatal("dedupe_key 为空时应允许重复创建")
	}
}

func TestClaimNextIsExclusive(t *testing.T) {
	s := newStore(t)
	seedProject(t, s)
	ctx := context.Background()
	if _, _, err := s.CreateTask(ctx, &Task{ID: "t1", ProjectID: "prj_1",
		Kind: KindPRReview, TriggerSource: "api", Status: TaskQueued}); err != nil {
		t.Fatal(err)
	}

	got, err := s.ClaimNext(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != TaskRunning {
		t.Fatalf("claim 后应为 running，实际 %s", got.Status)
	}
	// 第二次 claim 必须拿不到（否则两个 worker 会跑同一个任务）
	if _, err := s.ClaimNext(ctx); err != ErrNotFound {
		t.Fatalf("队列空时应返回 ErrNotFound，实际 %v", err)
	}
}

func TestCancelQueuedVsRunning(t *testing.T) {
	s := newStore(t)
	seedProject(t, s)
	ctx := context.Background()
	s.CreateTask(ctx, &Task{ID: "q1", ProjectID: "prj_1", Kind: KindPRReview, TriggerSource: "api", Status: TaskQueued})
	s.CreateTask(ctx, &Task{ID: "r1", ProjectID: "prj_1", Kind: KindPRReview, TriggerSource: "api", Status: TaskQueued})

	// 排队的直接终止
	ok, err := s.CancelQueued(ctx, "q1")
	if err != nil || !ok {
		t.Fatalf("排队任务应可立即取消: ok=%v err=%v", ok, err)
	}
	tk, _ := s.GetTask(ctx, "q1")
	if tk.Status != TaskCanceled {
		t.Fatalf("状态应为 canceled，实际 %s", tk.Status)
	}

	// 执行中的只能置标记，交给 worker 收尾
	if _, err := s.ClaimNext(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.RequestCancel(ctx, "r1"); err != nil {
		t.Fatal(err)
	}
	tk, _ = s.GetTask(ctx, "r1")
	if tk.Status != TaskRunning {
		t.Fatal("置标记不应直接改状态——worker 还要落结果")
	}
	if !tk.CancelRequested {
		t.Fatal("cancel_requested 应被置位")
	}
}

func TestCancelRejectsTerminalTask(t *testing.T) {
	s := newStore(t)
	seedProject(t, s)
	ctx := context.Background()
	s.CreateTask(ctx, &Task{ID: "t1", ProjectID: "prj_1", Kind: KindPRReview, TriggerSource: "api", Status: TaskQueued})
	s.FinishTask(ctx, "t1", TaskFinish{Status: TaskCompleted})
	if err := s.RequestCancel(ctx, "t1"); err != ErrNotFound {
		t.Fatalf("终态任务不应可取消，实际 %v", err)
	}
}

func TestResumeKeepsSessionID(t *testing.T) {
	s := newStore(t)
	seedProject(t, s)
	ctx := context.Background()
	s.CreateTask(ctx, &Task{ID: "t1", ProjectID: "prj_1", Kind: KindPRReview, TriggerSource: "api", Status: TaskQueued})
	s.FinishTask(ctx, "t1", TaskFinish{Status: TaskCanceled, SessionID: "sess-1"})

	if err := s.MarkResume(ctx, "t1"); err != nil {
		t.Fatal(err)
	}
	tk, _ := s.GetTask(ctx, "t1")
	if tk.Status != TaskQueued {
		t.Fatalf("续跑应回到 queued，实际 %s", tk.Status)
	}
	if tk.SessionID != "sess-1" {
		t.Fatalf("session 必须保留，否则续跑变成重跑: %q", tk.SessionID)
	}
	if tk.CancelRequested {
		t.Fatal("续跑时应清掉取消标记")
	}
}

func TestRequeueStale(t *testing.T) {
	s := newStore(t)
	seedProject(t, s)
	ctx := context.Background()
	s.CreateTask(ctx, &Task{ID: "t1", ProjectID: "prj_1", Kind: KindPRReview, TriggerSource: "api", Status: TaskQueued})
	if _, err := s.ClaimNext(ctx); err != nil {
		t.Fatal(err)
	}
	// 未来时间点之前的都算 stale
	n, err := s.RequeueStale(ctx, FormatTime(nowPlus1h()))
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("应重新排队 1 条，实际 %d", n)
	}
	tk, _ := s.GetTask(ctx, "t1")
	if tk.Status != TaskQueued || tk.Error == "" {
		t.Fatalf("应回到 queued 并留下原因，实际 %s / %q", tk.Status, tk.Error)
	}
}

func TestFindingsOrderedBySeverityThenPath(t *testing.T) {
	s := newStore(t)
	seedProject(t, s)
	ctx := context.Background()
	s.CreateTask(ctx, &Task{ID: "t1", ProjectID: "prj_1", Kind: KindPRReview, TriggerSource: "api", Status: TaskQueued})

	fs := []Finding{
		{ID: "f1", TaskID: "t1", Path: "b.go", StartLine: 1, Severity: "low", Category: "style"},
		{ID: "f2", TaskID: "t1", Path: "z.go", StartLine: 9, Severity: "critical", Category: "bug"},
		{ID: "f3", TaskID: "t1", Path: "a.go", StartLine: 5, Severity: "high", Category: "security"},
		{ID: "f4", TaskID: "t1", Path: "a.go", StartLine: 2, Severity: "high", Category: "bug"},
	}
	if err := s.ReplaceFindings(ctx, "t1", fs); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListFindings(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	order := []string{}
	for _, f := range got {
		order = append(order, f.ID)
	}
	want := []string{"f2", "f4", "f3", "f1"} // critical → high(a.go:2) → high(a.go:5) → low
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("顺序错误: got %v want %v", order, want)
		}
	}

	// 替换语义：再写一次应整体覆盖，不是追加
	if err := s.ReplaceFindings(ctx, "t1", fs[:1]); err != nil {
		t.Fatal(err)
	}
	got, _ = s.ListFindings(ctx, "t1")
	if len(got) != 1 {
		t.Fatalf("ReplaceFindings 应整体替换，实际剩 %d 条", len(got))
	}
}

func TestProjectTokenKeptWhenBlank(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	p := &Project{ID: "prj_1", Name: "p", RepoURL: "u", RepoFullName: "o/r",
		DefaultBranch: "main", Enabled: true, AccessTokenEnc: "v1:secret",
		Effort: "medium", Concurrency: 2, TimeoutMin: 15,
		ReportSeverity: "high", NotifySeverity: "high", DispatchJSON: "[]"}
	if err := s.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	// 面板编辑时留空 = 不修改令牌，不能被空串冲掉
	p2 := *p
	p2.AccessTokenEnc = ""
	p2.Name = "p-renamed"
	if err := s.UpsertProject(ctx, &p2); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetProject(ctx, "prj_1")
	if got.AccessTokenEnc != "v1:secret" {
		t.Fatalf("留空不应清掉令牌，实际 %q", got.AccessTokenEnc)
	}
	if got.Name != "p-renamed" {
		t.Fatalf("其他字段应更新，实际 %q", got.Name)
	}
}

func TestPRStateUpsertAndSummaryCommentID(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	if _, err := s.GetPRState(ctx, "prj_1", 3); err != ErrNotFound {
		t.Fatalf("不存在时应返回 ErrNotFound，实际 %v", err)
	}
	st := &PRState{ProjectID: "prj_1", PRNumber: 3, HeadSHA: "a", LastFingerprints: "[]"}
	if err := s.UpsertPRState(ctx, st); err != nil {
		t.Fatal(err)
	}
	st.SummaryCommentID = 999
	if err := s.UpsertPRState(ctx, st); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetPRState(ctx, "prj_1", 3)
	if err != nil {
		t.Fatal(err)
	}
	if got.SummaryCommentID != 999 {
		t.Fatalf("摘要评论 id 必须能持久化，否则每次重跑都会新增评论: %d", got.SummaryCommentID)
	}
}

func nowPlus1h() time.Time { return time.Now().Add(time.Hour) }
