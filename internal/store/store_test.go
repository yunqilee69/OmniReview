package store

import (
	"context"
	"path/filepath"
	"strings"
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

func TestScheduleRetryKeepsSessionID(t *testing.T) {
	s := newStore(t)
	seedProject(t, s)
	ctx := context.Background()
	s.CreateTask(ctx, &Task{ID: "t1", ProjectID: "prj_1", Kind: KindPRReview, TriggerSource: "api", Status: TaskQueued})
	if _, err := s.ClaimNext(ctx); err != nil {
		t.Fatal(err)
	}
	s.FinishTask(ctx, "t1", TaskFinish{Status: TaskFailed, SessionID: "sess-1", Error: "provider @http status=503"})

	// 失败排重试：session 必须跟着走，否则 --resume 没有东西可续
	if err := s.ScheduleRetry(ctx, "t1", 1, time.Now().Add(2*time.Minute),
		"provider @http status=503", "sess-1"); err != nil {
		t.Fatal(err)
	}
	tk, _ := s.GetTask(ctx, "t1")
	if tk.Status != TaskQueued || tk.Attempt != 1 || tk.NextRetryAt == "" {
		t.Fatalf("应回到 queued 并带重试时间，实际 %s attempt=%d next=%q", tk.Status, tk.Attempt, tk.NextRetryAt)
	}
	if tk.SessionID != "sess-1" {
		t.Fatalf("重试必须保留 session，否则每次重试都重烧 token: %q", tk.SessionID)
	}
	// 失败原因只放原因本身：拼进「将于几点重试」会在任务重跑后变成过期信息
	if strings.Contains(tk.Error, "自动重试") || strings.Contains(tk.Error, "将于") {
		t.Fatalf("error 不应拼重试时刻: %q", tk.Error)
	}

	// 重试排期时拿不到 session（准备阶段就失败）不应把已有 session 抹掉
	if err := s.ScheduleRetry(ctx, "t1", 2, time.Now().Add(10*time.Minute), "准备仓库失败", ""); err != nil {
		t.Fatal(err)
	}
	tk, _ = s.GetTask(ctx, "t1")
	if tk.SessionID != "sess-1" {
		t.Fatalf("空 session 不该覆盖已有的: %q", tk.SessionID)
	}
}

// TestClaimClearsPreviousAttemptState 钉住面板「数据不同步」的那个 bug：
// 任务被重新取走后，上一轮的 error / ocr 状态 / 退出码不能继续挂在 running 上。
func TestClaimClearsPreviousAttemptState(t *testing.T) {
	s := newStore(t)
	seedProject(t, s)
	ctx := context.Background()
	s.CreateTask(ctx, &Task{ID: "t1", ProjectID: "prj_1", Kind: KindPRReview, TriggerSource: "api", Status: TaskQueued})
	if _, err := s.ClaimNext(ctx); err != nil {
		t.Fatal(err)
	}
	s.FinishTask(ctx, "t1", TaskFinish{
		Status: TaskFailed, SessionID: "sess-1", OCRStatus: "failed", ExitCode: 1,
		Error: "provider @http status=503", Message: "Review failed: 195 of 195 failed",
		// 上一轮把 29 个文件全试了一遍（都失败），统计字段因此是非零值
		FilesReviewed: 29, CommentsCount: 3, TotalTokens: 12345, ElapsedMS: 127302,
		ResultJSON: `{"status":"failed"}`,
	})
	if err := s.ScheduleRetry(ctx, "t1", 1, time.Now().Add(-time.Second), "provider @http status=503", "sess-1"); err != nil {
		t.Fatal(err)
	}

	tk, err := s.ClaimNext(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if tk.Status != TaskRunning || tk.StartedAt == "" {
		t.Fatalf("应进入 running 且记开始时间，实际 %s / %q", tk.Status, tk.StartedAt)
	}
	if tk.Error != "" || tk.Message != "" || tk.OCRStatus != "" || tk.ExitCode != 0 || tk.FinishedAt != "" {
		t.Fatalf("上一轮结论必须清掉，否则面板显示「执行中 + 上次失败」: err=%q msg=%q ocr=%q exit=%d fin=%q",
			tk.Error, tk.Message, tk.OCRStatus, tk.ExitCode, tk.FinishedAt)
	}
	// 统计字段同理：files_reviewed 在上一轮是 29（全都失败也算进去），不清就会让
	// 面板在重跑期间一直显示「文件已审 29」，看起来像已经审完了。
	if tk.FilesReviewed != 0 || tk.CommentsCount != 0 || tk.TotalTokens != 0 || tk.ElapsedMS != 0 {
		t.Fatalf("上一轮的统计必须清零，否则重跑期间显示假进度: files=%d comments=%d tokens=%d elapsed=%d",
			tk.FilesReviewed, tk.CommentsCount, tk.TotalTokens, tk.ElapsedMS)
	}
	// 旧 result_json 里带着上一轮的 coverage，留着会被当成这一轮的进度
	if raw, _ := s.GetTaskResultJSON(ctx, "t1"); raw != "" {
		t.Fatalf("上一轮 result_json 必须清掉，否则面板显示旧 coverage: %q", raw)
	}
	// output_path 也必须清：路径按任务 ID 固定，留着的话重启时 reconcile 会把
	// 上一轮那份结果文件当成本轮结论收掉，任务刚开跑就被判失败。
	if tk.OutputPath != "" {
		t.Fatalf("上一轮 output_path 必须清掉，否则重启会重收旧结果: %q", tk.OutputPath)
	}
	if tk.OCRPID != 0 || tk.OCRStartedAt != "" {
		t.Fatalf("上一轮的进程现场必须清掉: pid=%d started=%q", tk.OCRPID, tk.OCRStartedAt)
	}
	if tk.NextRetryAt != "" {
		t.Fatalf("已到点被取走后不应再显示下次重试时间: %q", tk.NextRetryAt)
	}
	if tk.SessionID != "sess-1" {
		t.Fatalf("新一轮开跑必须带着 session 才能续跑: %q", tk.SessionID)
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

// 这一轮连结果都没产出（ocr 找不到、进程被 OOM 杀掉）时，不能把上一轮
// 可用的 session 抹掉——抹掉之后面板上的「续跑」变灰，只能从零再烧一遍 token。
func TestFinishTaskKeepsSessionWhenNewOneIsEmpty(t *testing.T) {
	s := newStore(t)
	seedProject(t, s)
	ctx := context.Background()
	s.CreateTask(ctx, &Task{ID: "t1", ProjectID: "prj_1", Kind: KindPRReview, TriggerSource: "api", Status: TaskQueued})
	if _, err := s.ClaimNext(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishTask(ctx, "t1", TaskFinish{Status: TaskFailed, SessionID: "sess-1"}); err != nil {
		t.Fatal(err)
	}

	// 第二轮没拿到 session：必须留着旧的
	if err := s.FinishTask(ctx, "t1", TaskFinish{Status: TaskFailed,
		Error: `ocr 执行失败: exec: "ocr": executable file not found in $PATH`}); err != nil {
		t.Fatal(err)
	}
	tk, _ := s.GetTask(ctx, "t1")
	if tk.SessionID != "sess-1" {
		t.Fatalf("空 session 不该覆盖已有的: %q", tk.SessionID)
	}

	// 拿到新 session 时要覆盖
	if err := s.FinishTask(ctx, "t1", TaskFinish{Status: TaskFailed, SessionID: "sess-2"}); err != nil {
		t.Fatal(err)
	}
	tk, _ = s.GetTask(ctx, "t1")
	if tk.SessionID != "sess-2" {
		t.Fatalf("新 session 应覆盖旧的: %q", tk.SessionID)
	}
}

// 只有一个执行器之后，旧的实例记录全是再也不会回来的 pid。
// 不清掉的话面板上的实例列表会越堆越长，看起来像「有很多个都在离线」。
func TestDeleteStaleHeartbeatsKeepsTheLiveOne(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	if err := s.UpsertHeartbeat(ctx, "old", "h", 111); err != nil {
		t.Fatal(err)
	}
	// 把它的 last_seen 挪到很久以前
	if _, err := s.db.Exec(`UPDATE worker_heartbeat SET last_seen=? WHERE id='old'`,
		FormatTime(time.Now().Add(-time.Hour))); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertHeartbeat(ctx, "live", "h", 222); err != nil {
		t.Fatal(err)
	}

	n, err := s.DeleteStaleHeartbeats(ctx, FormatTime(time.Now().Add(-10*time.Minute)))
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("应只删掉过期的那条，删了 %d 条", n)
	}
	hbs, err := s.ListHeartbeats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(hbs) != 1 || hbs[0].ID != "live" {
		t.Fatalf("在线实例不能被删: %+v", hbs)
	}
}
